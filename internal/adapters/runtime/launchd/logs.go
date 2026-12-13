package launchd

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"slices"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// bufSize is how much of a log frame reads at once.
const bufSize = 16 << 10

// Logs streams each service's log file, every line framed with the service's
// name where the port puts a container, padded to the longest (§5.5). launchd
// writes a line with no instant, so a request for one, by Timestamps or by
// Since, is refused (decision 24, and its entry for Since). Closing the
// reader ends a followed stream.
func (r *Runtime) Logs(ctx context.Context, cfg ports.RuntimeConfig, opts ports.LogOptions) (io.ReadCloser, error) {
	if opts.Timestamps || !opts.Since.IsZero() {
		return nil, domain.RuntimeError(domain.ErrUnsupported,
			"launchd writes a service's output with no times, so its log lines carry no instant")
	}
	m := r.manager(cfg)
	names, _, err := r.services(ctx, m, opts.Services)
	if err != nil {
		return nil, err
	}
	if len(opts.Services) == 0 {
		slices.Reverse(names)
	}
	width := 0
	for _, name := range names {
		width = max(width, len(name))
	}
	stream, stop := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	go func() {
		defer stop()
		_ = pw.CloseWithError(r.stream(stream, m, names, width, opts, pw))
	}()
	return stoppingReader{PipeReader: pr, stop: stop}, nil
}

type stoppingReader struct {
	*io.PipeReader
	stop context.CancelFunc
}

func (s stoppingReader) Close() error {
	s.stop()
	return s.PipeReader.Close()
}

// stream writes each service's lines, its last Tail when Tail is above zero,
// then, when following, what each file gains until ctx ends. A file shorter
// than what was read or searched was truncated, and one that is not the file
// read before was replaced; either is read again from its start. A long line still being
// written is searched for its end once per growth, from where the last
// search stopped.
func (r *Runtime) stream(ctx context.Context, m *manager, names []string, width int,
	opts ports.LogOptions, w io.Writer) error {
	read, scanned := map[string]int64{}, map[string]int64{}
	seen := map[string]os.FileInfo{}
	for _, name := range names {
		if info, err := os.Stat(m.logPath(name)); err == nil {
			seen[name] = info
		}
		from, err := tailFrom(m.logPath(name), opts.Tail)
		if err != nil {
			return err
		}
		if read[name], scanned[name], err = frame(w, m.logPath(name), from, 0, name, width, !opts.Follow); err != nil {
			return err
		}
	}
	for opts.Follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(r.poll):
		}
		for _, name := range names {
			info, err := os.Stat(m.logPath(name))
			if err != nil {
				continue
			}
			if prev, ok := seen[name]; info.Size() < max(read[name], scanned[name]) || ok && !os.SameFile(prev, info) {
				read[name], scanned[name] = 0, 0
			}
			seen[name] = info
			if info.Size() > max(read[name], scanned[name]) {
				if read[name], scanned[name], err = frame(w, m.logPath(name), read[name], scanned[name], name, width,
					false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// tailFrom is the offset of the start of path's last n lines, or 0 for all of
// it, read backwards from its end in blocks.
func tailFrom(path string, n int) (int64, error) {
	if n <= 0 {
		return 0, nil
	}
	f, err := os.Open(path) //nolint:gosec // a service's log file, under the installation's log directory
	if errors.Is(err, fs.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, domain.Internal(err, "cannot read %s", path)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, domain.Internal(err, "cannot read %s", path)
	}
	size, pos, count := info.Size(), info.Size(), 0
	buf := make([]byte, 64<<10)
	for pos > 0 {
		k := min(int64(len(buf)), pos)
		pos -= k
		if _, err := f.ReadAt(buf[:k], pos); err != nil && !errors.Is(err, io.EOF) {
			return 0, domain.Internal(err, "cannot read %s", path)
		}
		for i := k - 1; i >= 0; i-- {
			// A newline that ends the file ends the last line.
			if buf[i] != '\n' || pos+i == size-1 {
				continue
			}
			if count++; count == n {
				return pos + i + 1, nil
			}
		}
	}
	return 0, nil
}

// frame writes path's lines from offset from, each framed whole however long,
// and returns the offset after the last it wrote. A last line with no newline
// yet is left for the next read unless flush; scanned is then how far it was
// searched, which the next call passes as scan to search on from there. A line is never framed in
// pieces: the stream filter matches whole lines, and a frame inside a line
// would split a secret it holds into halves neither of which matches; one
// longer than the filter's bound it drops whole (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the log
// framing entry from the review of #641).
func frame(w io.Writer, path string, from, scan int64, name string, width int, flush bool) (int64, int64, error) {
	f, err := os.Open(path) //nolint:gosec // a service's log file, under the installation's log directory
	if errors.Is(err, fs.ErrNotExist) {
		return from, 0, nil
	}
	if err != nil {
		return from, 0, domain.Internal(err, "cannot read %s", path)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return from, 0, domain.Internal(err, "cannot read %s", path)
	}
	// What the file held when opened: a line written meanwhile is the next
	// read's.
	size := info.Size()
	rd := bufio.NewReaderSize(io.NewSectionReader(f, from, size-from), bufSize)
	for from < size {
		piece, err := rd.ReadSlice('\n')
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			// A line longer than the buffer: framed once its end is here.
			end, found, lerr := lineEnd(f, max(from+int64(len(piece)), scan), size)
			if lerr != nil {
				return from, 0, domain.Internal(lerr, "cannot read %s", path)
			}
			if !found && !flush {
				return from, size, nil
			}
			if _, err := fmt.Fprintf(w, "%-*s | ", width, name); err != nil {
				return from, 0, err
			}
			text := end - from
			if found {
				text-- // the newline, written below
			}
			if _, err := io.Copy(w, io.NewSectionReader(f, from, text)); err != nil {
				return from, 0, err
			}
			if _, err := io.WriteString(w, "\n"); err != nil {
				return from, 0, err
			}
			from = end
			rd.Reset(io.NewSectionReader(f, from, size-from))
		case err == nil || errors.Is(err, io.EOF) && len(piece) > 0 && flush:
			if _, werr := fmt.Fprintf(w, "%-*s | %s\n", width, name, bytes.TrimSuffix(piece, []byte("\n"))); werr != nil {
				return from, 0, werr
			}
			from += int64(len(piece))
		case errors.Is(err, io.EOF):
			return from, 0, nil
		default:
			return from, 0, domain.Internal(err, "cannot read %s", path)
		}
	}
	return from, 0, nil
}

// lineEnd is the offset after the newline that ends the line at or after
// from, and whether one is there before size; size when none is.
func lineEnd(f *os.File, from, size int64) (int64, bool, error) {
	buf := make([]byte, bufSize)
	for from < size {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-from)], from)
		if i := bytes.IndexByte(buf[:n], '\n'); i >= 0 {
			return from + int64(i) + 1, true, nil
		}
		from += int64(n)
		if errors.Is(err, io.EOF) {
			break // shorter than it was: truncated while read
		}
		if err != nil {
			return from, false, err
		}
	}
	return size, false, nil
}
