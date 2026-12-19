package nativehost

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

// bufSize is how much of a log frame reads at once.
const bufSize = 16 << 10

// stampLen is the longest instant a stamped line begins with: UTC RFC 3339,
// with no fraction, and the space after it.
const stampLen = len("2006-01-02T15:04:05Z ")

// Logs is the log file each service writes to.
type Logs struct {
	// Path is a service's log file.
	Path func(service string) string
	// Poll is how often a followed stream reads the files again.
	Poll time.Duration
	// Stamped says each line begins with the instant it was written, in UTC
	// RFC 3339, and a space, as the scm runner writes it: the frame keeps it
	// only for Timestamps, and Since drops the lines before it.
	Stamped bool
}

// Open streams each of names' log file, every line framed with the service's
// name where the port puts a container, padded to the longest (§5.5). Closing
// the reader ends a followed stream. A line kept by Tail may be one Since
// then drops.
func (l Logs) Open(ctx context.Context, names []string, opts ports.LogOptions) io.ReadCloser {
	width := 0
	for _, name := range names {
		width = max(width, len(name))
	}
	stream, stop := context.WithCancel(ctx)
	pr, pw := io.Pipe()
	go func() {
		defer stop()
		_ = pw.CloseWithError(l.stream(stream, names, width, opts, pw))
	}()
	return stoppingReader{PipeReader: pr, stop: stop}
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
// read before was replaced; either is read again from its start. A long line
// still being written is searched for its end once per growth, from where the
// last search stopped.
func (l Logs) stream(ctx context.Context, names []string, width int, opts ports.LogOptions, w io.Writer) error {
	read, scanned := map[string]int64{}, map[string]int64{}
	seen := map[string]os.FileInfo{}
	f := framer{w: w, width: width, cut: l.cutter(opts)}
	for _, name := range names {
		if info, err := os.Stat(l.Path(name)); err == nil {
			seen[name] = info
		}
		from, err := tailFrom(l.Path(name), opts.Tail)
		if err != nil {
			return err
		}
		if read[name], scanned[name], err = f.frame(l.Path(name), from, 0, name, !opts.Follow); err != nil {
			return err
		}
	}
	for opts.Follow {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(l.Poll):
		}
		for _, name := range names {
			info, err := os.Stat(l.Path(name))
			if err != nil {
				continue
			}
			if prev, ok := seen[name]; info.Size() < max(read[name], scanned[name]) || ok && !os.SameFile(prev, info) {
				read[name], scanned[name] = 0, 0
			}
			seen[name] = info
			if info.Size() > max(read[name], scanned[name]) {
				if read[name], scanned[name], err = f.frame(l.Path(name), read[name], scanned[name], name,
					false); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// cutter is what a line's head says of it: how many bytes of it the frame
// leaves out, and whether it is written at all.
func (l Logs) cutter(opts ports.LogOptions) func(head []byte) (int, bool) {
	if !l.Stamped {
		return func([]byte) (int, bool) { return 0, true }
	}
	return func(head []byte) (int, bool) {
		stamp, _, ok := bytes.Cut(head[:min(len(head), stampLen)], []byte(" "))
		if !ok {
			return 0, true // a line with no instant, kept as it is
		}
		at, err := time.Parse(time.RFC3339, string(stamp))
		if err != nil {
			return 0, true
		}
		if !opts.Since.IsZero() && at.Before(opts.Since) {
			return 0, false
		}
		if opts.Timestamps {
			return 0, true
		}
		return len(stamp) + 1, true
	}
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
		return 0, cannotRead(err, path)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return 0, cannotRead(err, path)
	}
	size, pos, count := info.Size(), info.Size(), 0
	buf := make([]byte, 64<<10)
	for pos > 0 {
		k := min(int64(len(buf)), pos)
		pos -= k
		if _, err := f.ReadAt(buf[:k], pos); err != nil && !errors.Is(err, io.EOF) {
			return 0, cannotRead(err, path)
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

// framer frames lines to w, each after its service's name padded to width,
// with what cut leaves of it.
type framer struct {
	w     io.Writer
	width int
	cut   func(head []byte) (int, bool)
}

// frame writes path's lines from offset from, each framed whole however long,
// and returns the offset after the last it wrote. A last line with no newline
// yet is left for the next read unless flush; scanned is then how far it was
// searched, which the next call passes as scan to search on from there. A line
// is never framed in pieces: the stream filter matches whole lines, and a frame
// inside a line would split a secret it holds into halves neither of which
// matches; one longer than the filter's bound it drops whole
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the log
// framing entry from the review of #641).
func (fr framer) frame(path string, from, scan int64, name string, flush bool) (int64, int64, error) {
	f, err := os.Open(path) //nolint:gosec // a service's log file, under the installation's log directory
	if errors.Is(err, fs.ErrNotExist) {
		return from, 0, nil
	}
	if err != nil {
		return from, 0, cannotRead(err, path)
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return from, 0, cannotRead(err, path)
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
				return from, 0, cannotRead(lerr, path)
			}
			if !found && !flush {
				return from, size, nil
			}
			skip, keep := fr.cut(piece)
			text := end - from
			if found {
				text-- // the newline, written below
			}
			if keep {
				if _, err := fmt.Fprintf(fr.w, "%-*s | ", fr.width, name); err != nil {
					return from, 0, err
				}
				if _, err := io.Copy(fr.w, io.NewSectionReader(f, from+int64(skip), text-int64(skip))); err != nil {
					return from, 0, err
				}
				if _, err := io.WriteString(fr.w, "\n"); err != nil {
					return from, 0, err
				}
			}
			from = end
			rd.Reset(io.NewSectionReader(f, from, size-from))
		case err == nil || errors.Is(err, io.EOF) && len(piece) > 0 && flush:
			if skip, keep := fr.cut(piece); keep {
				line := bytes.TrimSuffix(piece[skip:], []byte("\n"))
				if _, werr := fmt.Fprintf(fr.w, "%-*s | %s\n", fr.width, name, line); werr != nil {
					return from, 0, werr
				}
			}
			from += int64(len(piece))
		case errors.Is(err, io.EOF):
			return from, 0, nil
		default:
			return from, 0, cannotRead(err, path)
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
