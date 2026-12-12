// Package coldlog keeps state that only grows small once it has gone cold:
// records appended, zstd-compressed, to segments named by month, which a
// writer appends to and never rewrites (#720). The operation journal's trim
// moves the records it drops into them.
//
// A segment is a run of entries. Each is a zstd skippable frame holding the
// length of the zstd frame after it, then that frame, whose content is lines,
// each ending with a newline. `zstd -d` reads a segment as it reads any zstd
// file, skipping the skippable frames. This package reads it entry by entry,
// so an entry that is torn or damaged costs only its own lines, and an append
// first cuts a segment back to its last whole entry: appended after a torn
// one, a frame would be unreadable to every zstd reader.
package coldlog

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/klauspost/compress/zstd"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// Ext ends every segment's name.
const Ext = ".jsonl.zst"

// monthLayout is the month a segment's name carries.
const monthLayout = "2006-01"

// headerSize is an entry's skippable frame: its magic, its size, and the
// length of the zstd frame after it.
const headerSize = 16

// skippableMagic is the first of zstd's skippable frame magic numbers.
const skippableMagic = 0x184D2A50

// maxLine bounds a line a reader is given: the operation journal's records
// are cut at 1 MiB (state's maxJournalLine).
const maxLine = 2 << 20

// maxWindow bounds what decoding an entry may ask for. Entries are written
// with a 1 MiB window; a damaged header asking for more is refused.
const maxWindow = 8 << 20

// Name is the segment of base for the month t falls in, in UTC:
// <base>-<YYYY-MM>.jsonl.zst.
func Name(base string, t time.Time) string {
	return base + "-" + t.UTC().Format(monthLayout) + Ext
}

// Segments lists base's segments, oldest month first. None is not an error.
func Segments(base string) ([]string, error) {
	paths, err := filepath.Glob(globEscape(base) + "-[0-9][0-9][0-9][0-9]-[0-9][0-9]" + Ext)
	if err != nil {
		return nil, err
	}
	slices.Sort(paths)
	return paths, nil
}

// Month is the month a segment's name carries, and whether it is a segment's.
func Month(path string) (time.Time, bool) {
	name := filepath.Base(path)
	stem, ok := strings.CutSuffix(name, Ext)
	if !ok || len(stem) < len(monthLayout)+1 || stem[len(stem)-len(monthLayout)-1] != '-' {
		return time.Time{}, false
	}
	t, err := time.Parse(monthLayout, stem[len(stem)-len(monthLayout):])
	return t, err == nil
}

// IsSegment reports whether name is a segment's, of any base: what `installation
// remove` keeps with the journal, and what a support bundle leaves out.
func IsSegment(name string) bool {
	_, ok := Month(name)
	return ok
}

// Move renames from's segments to the same months of to, and returns where
// they are now. One that cannot be renamed stops it.
func Move(from, to string) ([]string, error) {
	paths, err := Segments(from)
	if err != nil {
		return nil, err
	}
	var moved []string
	for _, p := range paths {
		month, _ := Month(p)
		dst := Name(to, month)
		if err := os.Rename(p, dst); err != nil {
			return moved, err
		}
		moved = append(moved, dst)
	}
	if len(moved) > 0 {
		atomicfs.SyncDir(filepath.Dir(to))
	}
	return moved, nil
}

// globEscape quotes what filepath.Match reads in s.
func globEscape(s string) string {
	var b strings.Builder
	for _, r := range s {
		if strings.ContainsRune(`*?[\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// Entry is one entry being written: lines added are compressed as they come,
// and Commit appends them to a segment.
type Entry struct {
	buf   bytes.Buffer
	enc   *zstd.Encoder
	lines int
}

// NewEntry starts an entry.
func NewEntry() (*Entry, error) {
	e := &Entry{}
	enc, err := zstd.NewWriter(&e.buf,
		zstd.WithEncoderLevel(zstd.SpeedBetterCompression),
		zstd.WithEncoderConcurrency(1),
		zstd.WithWindowSize(1<<20))
	if err != nil {
		return nil, err
	}
	e.enc = enc
	return e, nil
}

// Add adds one line, which holds no newline.
func (e *Entry) Add(line []byte) error {
	if bytes.IndexByte(line, '\n') >= 0 {
		return errors.New("a line holds a newline")
	}
	if _, err := e.enc.Write(line); err != nil {
		return err
	}
	e.lines++
	_, err := e.enc.Write([]byte{'\n'})
	return err
}

// Lines is how many lines were added.
func (e *Entry) Lines() int { return e.lines }

// Commit appends the entry to the segment at path, creating it at perm, and
// flushes the file, and its directory when it was created. A segment whose
// last entry is not whole is cut back to the end of the one before it first.
// An entry with no lines appends nothing.
func (e *Entry) Commit(path string, perm fs.FileMode) error {
	if err := e.enc.Close(); err != nil {
		return err
	}
	if e.lines == 0 {
		return nil
	}
	frame := e.buf.Bytes()
	out := make([]byte, headerSize, headerSize+len(frame))
	binary.LittleEndian.PutUint32(out[0:], skippableMagic)
	binary.LittleEndian.PutUint32(out[4:], 8)
	binary.LittleEndian.PutUint64(out[8:], uint64(len(frame)))
	out = append(out, frame...)

	_, statErr := os.Stat(path)
	created := errors.Is(statErr, fs.ErrNotExist)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, perm)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	end, err := wholeEntries(f, info.Size(), nil)
	if err != nil {
		return err
	}
	if end < info.Size() {
		if err := f.Truncate(end); err != nil {
			return err
		}
	}
	if _, err := f.WriteAt(out, end); err != nil {
		return err
	}
	if err := f.Sync(); err != nil {
		return err
	}
	if created {
		atomicfs.SyncDir(filepath.Dir(path))
	}
	return nil
}

// wholeEntries walks the entries of f, size bytes long, from its start, calls
// each with every whole one's frame, and returns where the last whole entry
// ends. An entry whose header is not one, or whose frame runs past the end, is
// not whole, and neither is anything after it.
func wholeEntries(f io.ReaderAt, size int64, each func(off, n int64) bool) (int64, error) {
	var header [headerSize]byte
	var at int64
	for at+headerSize <= size {
		if _, err := f.ReadAt(header[:], at); err != nil {
			return 0, err
		}
		if binary.LittleEndian.Uint32(header[0:]) != skippableMagic || binary.LittleEndian.Uint32(header[4:]) != 8 {
			break
		}
		// Not negative, by the loop's condition.
		left := size - at - headerSize
		u := binary.LittleEndian.Uint64(header[8:])
		if u > uint64(left) { //nolint:gosec // left is not negative
			break
		}
		n := int64(u) //nolint:gosec // at most left, an int64
		if each != nil && !each(at+headerSize, n) {
			return at, nil
		}
		at += headerSize + n
	}
	return at, nil
}

// Each calls fn with every line of the segments at paths, in order, entry by
// entry, until it returns false. With key, a line whose key was given before
// is skipped, and so is a line it gives no key: segments appended to twice
// with one record, by a writer that stopped between the append and what came
// after, give it once. An entry that does not decode is skipped from where it
// stops, and a segment that is not there holds nothing.
//
// The line given is valid only until fn returns.
func Each(paths []string, key func(line []byte) (string, bool), fn func(line []byte) bool) error {
	dec, err := zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(maxWindow))
	if err != nil {
		return err
	}
	defer dec.Close()
	var seen map[string]bool
	if key != nil {
		seen = map[string]bool{}
	}
	give := func(line []byte) bool {
		if key != nil {
			k, ok := key(line)
			if !ok || seen[k] {
				return true
			}
			seen[k] = true
		}
		return fn(line)
	}
	for _, path := range paths {
		more, err := eachIn(path, dec, give)
		if err != nil {
			return err
		}
		if !more {
			return nil
		}
	}
	return nil
}

// eachIn is Each over one segment, and reports whether to go on.
func eachIn(path string, dec *zstd.Decoder, give func([]byte) bool) (bool, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = f.Close() }()
	info, err := f.Stat()
	if err != nil {
		return false, err
	}
	more := true
	r := bufio.NewReaderSize(nil, 64<<10)
	_, err = wholeEntries(f, info.Size(), func(off, n int64) bool {
		if err := dec.Reset(io.NewSectionReader(f, off, n)); err != nil {
			return true
		}
		r.Reset(dec)
		more = eachLine(r, give)
		return more
	})
	return more, err
}

// eachLine gives each whole line r reads, and reports whether to go on. A
// line past maxLine, or one a damaged frame cut short, ends the entry.
func eachLine(r *bufio.Reader, give func([]byte) bool) bool {
	var long []byte
	for {
		chunk, err := r.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			if long = append(long, chunk...); len(long) > maxLine {
				return true
			}
			continue
		}
		if err != nil {
			return true
		}
		line := chunk[:len(chunk)-1]
		if long != nil {
			if line, long = append(long, line...), nil; len(line) > maxLine {
				return true
			}
		}
		if !give(line) {
			return false
		}
	}
}
