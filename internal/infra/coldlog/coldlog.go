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

// Add adds one line, which holds no newline, and not the byte 0x18, which
// every header holds: a line, stored as it is, then holds no header, nor a
// header and a frame that would pass for an entry where the walk looks for
// one past damage. JSON text holds neither byte.
func (e *Entry) Add(line []byte) error {
	if bytes.IndexByte(line, '\n') >= 0 {
		return errors.New("a line holds a newline")
	}
	if bytes.IndexByte(line, marker[3]) >= 0 {
		return errors.New("a line holds the byte 0x18")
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
// ends. A header that is not one, or whose length is not that of the frame
// after it, which says where it ends by its blocks, is damage: the walk goes
// on from the next header, so damage in the middle costs only its own entry,
// and what follows the last whole entry is a torn append, which an append
// cuts. A file shorter than size, cut meanwhile, ends where it ends.
func wholeEntries(f io.ReaderAt, size int64, each func(off, n int64) bool) (int64, error) {
	var header [headerSize]byte
	var at, end int64
	for at+headerSize <= size {
		if _, err := f.ReadAt(header[:], at); err != nil {
			return end, eof(err)
		}
		// Not negative, by the loop's condition.
		left := size - at - headerSize
		u := binary.LittleEndian.Uint64(header[8:])
		var stop int64 = -1
		if bytes.Equal(header[:len(marker)], marker) && u <= uint64(left) { //nolint:gosec // left is not negative
			var err error
			if stop, err = frameEnd(f, at+headerSize, size); err != nil {
				return end, err
			}
		}
		// A length or a frame damaged, they disagree, and either may be the
		// one damaged: the next header is looked for from here, each one
		// found checked the same way, so a line's bytes that look like one
		// do not pass for it.
		if stop < 0 || stop-at-headerSize != int64(u) { //nolint:gosec // stop is not negative only when u is at most left, an int64
			next, err := nextHeader(f, at+1, size)
			if err != nil || next < 0 {
				return end, err
			}
			at = next
			continue
		}
		if each != nil && !each(at+headerSize, stop-at-headerSize) {
			return end, nil
		}
		at = stop
		end = at
	}
	return end, nil
}

// frameEnd is where the zstd frame at start ends, by its header and its
// blocks' headers, or -1: not a frame, or one running past size.
func frameEnd(f io.ReaderAt, start, size int64) (int64, error) {
	buf := make([]byte, min(zstd.HeaderMaxSize, size-start))
	if _, err := f.ReadAt(buf, start); err != nil {
		return -1, eof(err)
	}
	var h zstd.Header
	if err := h.Decode(buf); err != nil || h.Skippable {
		return -1, nil
	}
	at := start + int64(h.HeaderSize)
	var block [3]byte
	for last := false; !last; {
		if at+int64(len(block)) > size {
			return -1, nil
		}
		if _, err := f.ReadAt(block[:], at); err != nil {
			return -1, eof(err)
		}
		bh := uint32(block[0]) | uint32(block[1])<<8 | uint32(block[2])<<16
		last = bh&1 != 0
		switch bh >> 1 & 3 {
		case 0, 2: // raw, compressed: the block's size follows
			at += int64(len(block)) + int64(bh>>3)
		case 1: // run length: one byte follows
			at += int64(len(block)) + 1
		default:
			return -1, nil
		}
	}
	if h.HasCheckSum {
		at += 4
	}
	if at > size {
		return -1, nil
	}
	return at, nil
}

// eof is err, unless it is the end of the file, which a reader of a segment
// cut meanwhile meets before the size it was told.
func eof(err error) error {
	if errors.Is(err, io.EOF) {
		return nil
	}
	return err
}

// marker is how every entry's header starts: the skippable frame's magic and
// its size.
var marker = binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, skippableMagic), 8)

// nextHeader is where the first header at or after from, and ending by size,
// starts, or -1.
func nextHeader(f io.ReaderAt, from, size int64) (int64, error) {
	buf := make([]byte, 64<<10)
	for from+int64(len(marker)) <= size {
		n, err := f.ReadAt(buf[:min(int64(len(buf)), size-from)], from)
		if i := bytes.Index(buf[:n], marker); i >= 0 {
			return from + int64(i), nil
		}
		if err != nil {
			// A read short of what was asked is the end.
			return -1, eof(err)
		}
		// Overlapping, so a header across two reads is found.
		from += int64(n - len(marker) + 1)
	}
	return -1, nil
}

// Each calls fn with every line of the segments at paths, in order, entry by
// entry, until it returns false. An entry that does not decode is skipped from
// where it stops, and a segment that is not there holds nothing. A record a
// writer appended twice, having stopped between the append and what came
// after, is given twice: the caller, which can tell a line it reads from one
// it cannot, keeps the first it reads.
//
// The line given is valid only until fn returns.
func Each(paths []string, fn func(line []byte) bool) error {
	dec, err := zstd.NewReader(nil,
		zstd.WithDecoderConcurrency(1),
		zstd.WithDecoderLowmem(true),
		zstd.WithDecoderMaxWindow(maxWindow))
	if err != nil {
		return err
	}
	defer dec.Close()
	for _, path := range paths {
		more, err := eachIn(path, dec, fn)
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
