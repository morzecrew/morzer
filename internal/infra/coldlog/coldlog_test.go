package coldlog_test

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

func commit(t *testing.T, path string, lines ...string) {
	t.Helper()
	e, err := coldlog.NewEntry()
	require.NoError(t, err)
	for _, l := range lines {
		require.NoError(t, e.Add([]byte(l)))
	}
	require.NoError(t, e.Commit(path, 0o640))
}

func read(t *testing.T, paths ...string) []string {
	t.Helper()
	var out []string
	require.NoError(t, coldlog.Each(paths, func(line []byte) bool {
		out = append(out, string(line))
		return true
	}))
	return out
}

func TestASegmentReadsBackEveryEntryInOrder(t *testing.T) {
	path := coldlog.Name(filepath.Join(t.TempDir(), "operations"), time.Date(2026, 12, 31, 23, 0, 0, 0, time.UTC))
	assert.True(t, strings.HasSuffix(path, "operations-2026-12.jsonl.zst"))
	commit(t, path, "a", "b")
	commit(t, path, "c")
	assert.Equal(t, []string{"a", "b", "c"}, read(t, path))

	// What `zstd -d` reads: the skippable frames are skipped.
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	dec, err := zstd.NewReader(bytes.NewReader(raw))
	require.NoError(t, err)
	defer dec.Close()
	plain, err := io.ReadAll(dec)
	require.NoError(t, err)
	assert.Equal(t, "a\nb\nc\n", string(plain))
}

func TestATornEntryIsCutBackBeforeTheNextAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	commit(t, path, "kept")
	info, err := os.Stat(path)
	require.NoError(t, err)
	commit(t, path, "torn")
	// An append the power cut short.
	require.NoError(t, os.Truncate(path, info.Size()+20))
	assert.Equal(t, []string{"kept"}, read(t, path))

	commit(t, path, "after")
	assert.Equal(t, []string{"kept", "after"}, read(t, path))
}

func TestADamagedEntryCostsOnlyItsOwnLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	commit(t, path, "first")
	info, err := os.Stat(path)
	require.NoError(t, err)
	commit(t, path, "damaged", "too")
	commit(t, path, "last")

	f, err := os.OpenFile(path, os.O_RDWR, 0)
	require.NoError(t, err)
	// Inside the second entry's frame, past its header.
	_, err = f.WriteAt(bytes.Repeat([]byte{0xff}, 8), info.Size()+16+4)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	assert.Equal(t, []string{"first", "last"}, read(t, path))
}

func TestSegmentsAreReadInMonthOrder(t *testing.T) {
	base := filepath.Join(t.TempDir(), "operations")
	nov := coldlog.Name(base, time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC))
	dec := coldlog.Name(base, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	commit(t, dec, "c")
	commit(t, nov, "a")
	commit(t, nov, "b")

	paths, err := coldlog.Segments(base)
	require.NoError(t, err)
	assert.Equal(t, []string{nov, dec}, paths)
	assert.Equal(t, []string{"a", "b", "c"}, read(t, paths...))
}

// A header damaged in the middle costs its own entry only: the entries after
// it are read, and an append keeps them rather than cutting the segment back
// to the damage.
func TestADamagedHeaderInTheMiddleKeepsWhatFollows(t *testing.T) {
	for name, damage := range map[string]func(off int64) (int64, []byte){
		"magic":  func(off int64) (int64, []byte) { return off, []byte{0, 0, 0, 0} },
		"length": func(off int64) (int64, []byte) { return off + 8, bytes.Repeat([]byte{0xff}, 8) },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
			commit(t, path, "first")
			info, err := os.Stat(path)
			require.NoError(t, err)
			commit(t, path, "damaged")
			commit(t, path, "last")

			at, with := damage(info.Size())
			f, err := os.OpenFile(path, os.O_RDWR, 0)
			require.NoError(t, err)
			_, err = f.WriteAt(with, at)
			require.NoError(t, err)
			require.NoError(t, f.Close())
			assert.Equal(t, []string{"first", "last"}, read(t, path))

			commit(t, path, "after")
			assert.Equal(t, []string{"first", "last", "after"}, read(t, path))
		})
	}
}

// A length damaged longer, still within the segment, runs over the next
// header: that entry is found again, and an append keeps it, wherever the
// damaged length ends, up to just short of the end.
func TestALengthDamagedLongerKeepsTheEntryItRunsOver(t *testing.T) {
	for name, longer := range map[string]func(n, left uint64) uint64{
		"by four":                        func(n, _ uint64) uint64 { return n + 4 },
		"to four bytes before the end":   func(_, left uint64) uint64 { return left - 4 },
		"to one byte before the end":     func(_, left uint64) uint64 { return left - 1 },
		"to eight bytes before the end":  func(_, left uint64) uint64 { return left - 8 },
		"to twelve bytes before the end": func(_, left uint64) uint64 { return left - 12 },
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
			commit(t, path, "first")
			info, err := os.Stat(path)
			require.NoError(t, err)
			commit(t, path, "damaged")
			commit(t, path, "last")
			whole, err := os.Stat(path)
			require.NoError(t, err)

			f, err := os.OpenFile(path, os.O_RDWR, 0)
			require.NoError(t, err)
			var length [8]byte
			_, err = f.ReadAt(length[:], info.Size()+8)
			require.NoError(t, err)
			left := uint64(whole.Size() - info.Size() - 16) //nolint:gosec // a few hundred bytes
			binary.LittleEndian.PutUint64(length[:], longer(binary.LittleEndian.Uint64(length[:]), left))
			_, err = f.WriteAt(length[:], info.Size()+8)
			require.NoError(t, err)
			require.NoError(t, f.Close())
			assert.Equal(t, []string{"first", "last"}, read(t, path))

			commit(t, path, "after")
			assert.Equal(t, []string{"first", "last", "after"}, read(t, path))
		})
	}
}

// A line holding the byte every header holds is refused, so no line this
// package writes, stored as it is, holds a header, nor a header and a frame
// that would pass for an entry when the walk looks for one past damage.
func TestALineHoldingAHeaderByteIsRefused(t *testing.T) {
	forged := []byte{
		0x50, 0x2a, 0x4d, 0x18, 0x08, 0, 0, 0,
		0x26, 0, 0, 0, 0, 0, 0, 0,
		0x28, 0xb5, 0x2f, 0xfd, 0x20, 0x1d,
		0xe9, 0, 0, 'X',
	}
	e, err := coldlog.NewEntry()
	require.NoError(t, err)
	require.Error(t, e.Add(forged))
	require.Error(t, e.Add([]byte{'a', 0x18, 'b'}))
	require.NoError(t, e.Add([]byte(`{"id":"op_a","note":"\u0018"}`)), "JSON escapes the byte")
	assert.Equal(t, 1, e.Lines())
}

// A line that holds a header's first bytes, stored as it is, is not a header
// inside the frame: the entry before a torn tail is whole, and kept. This
// package writes no such line; the walk does not rely on that.
func TestALineLikeAHeaderIsNotOne(t *testing.T) {
	like := string(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 0x184D2A50), 8))
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	require.NoError(t, os.WriteFile(path, append(rawEntry([]byte(like)), 0), 0o640))
	assert.Equal(t, []string{like}, read(t, path))

	commit(t, path, "after")
	assert.Equal(t, []string{like, "after"}, read(t, path))
}

// rawEntry is an entry whose frame, single segment, holds one raw block: the
// line as it is.
func rawEntry(line []byte) []byte {
	content := append(slices.Clone(line), '\n')
	frame := append([]byte{0x28, 0xb5, 0x2f, 0xfd, 0x20, byte(len(content))}, byte(len(content)<<3|1), 0, 0)
	frame = append(frame, content...)
	entry := binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 0x184D2A50), 8)
	entry = binary.LittleEndian.AppendUint64(entry, uint64(len(frame)))
	return append(entry, frame...)
}

// A line holding a whole header, with a length that fits, is still not a
// header inside the frame: the frame says where it ends by its blocks.
func TestALineLikeAHeaderWithAFittingLengthIsNotOne(t *testing.T) {
	like := append(binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(nil, 0x184D2A50), 8), make([]byte, 8)...)
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	require.NoError(t, os.WriteFile(path, append(rawEntry(like), 0), 0o640))
	assert.Equal(t, []string{string(like)}, read(t, path))

	commit(t, path, "after")
	assert.Equal(t, []string{string(like), "after"}, read(t, path))
}

// A frame and the length before it that disagree are damage, whichever is:
// a length damaged past what an int64 holds, or a block's size damaged so
// the frame says it ends past the entry after it. The entry after is read,
// and kept by the next append.
func TestALengthAndFrameThatDisagreeKeepWhatFollows(t *testing.T) {
	for name, damage := range map[string]func(segment []byte){
		"length past an int64": func(segment []byte) {
			binary.LittleEndian.PutUint64(segment[8:], 0xffffffffffffffef)
		},
		"block size one longer": func(segment []byte) { segment[headerAndFrameHead] = 0x19 },
	} {
		t.Run(name, func(t *testing.T) {
			segment := append(rawEntry([]byte("a")), rawEntry([]byte("b"))...)
			damage(segment)
			path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
			require.NoError(t, os.WriteFile(path, segment, 0o640))
			assert.Equal(t, []string{"b"}, read(t, path))

			commit(t, path, "c")
			assert.Equal(t, []string{"b", "c"}, read(t, path))
		})
	}
}

// headerAndFrameHead is where a raw entry's block header starts: after the
// entry's header and the frame's magic, descriptor and content size.
const headerAndFrameHead = 16 + 4 + 1 + 1

// A segment shorter than its reader was told, as an append cutting a torn
// tail meanwhile leaves it, ends the walk rather than looping on it.
func TestASegmentShorterThanToldEndsTheWalk(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	commit(t, path, "kept")
	info, err := os.Stat(path)
	require.NoError(t, err)
	torn, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	_, err = torn.Write(bytes.Repeat([]byte{0x5a}, 20))
	require.NoError(t, err)
	require.NoError(t, torn.Close())
	f, err := os.Open(path)
	require.NoError(t, err)
	defer func() { _ = f.Close() }()

	done := make(chan string)
	go func() {
		end, err := coldlog.WholeEntriesForTest(f, info.Size()+20+64, func(int64, int64) bool { return true })
		assert.NoError(t, err)
		done <- fmt.Sprint(end)
	}()
	select {
	case got := <-done:
		assert.Equal(t, fmt.Sprint(info.Size()), got)
	case <-time.After(5 * time.Second):
		t.Fatal("the walk did not end")
	}
}

func TestSegmentsMoveToAnotherBase(t *testing.T) {
	dir := t.TempDir()
	base := filepath.Join(dir, "operations")
	commit(t, coldlog.Name(base, time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC)), "x")
	commit(t, coldlog.Name(base, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC)), "y")

	moved, err := coldlog.Move(base, filepath.Join(dir, "operations-removed-op_1"))
	require.NoError(t, err)
	assert.Equal(t, []string{
		filepath.Join(dir, "operations-removed-op_1-2026-11.jsonl.zst"),
		filepath.Join(dir, "operations-removed-op_1-2026-12.jsonl.zst"),
	}, moved)
	left, err := coldlog.Segments(base)
	require.NoError(t, err)
	assert.Empty(t, left)
	assert.True(t, coldlog.IsSegment("operations-removed-op_1-2026-11.jsonl.zst"))
	assert.False(t, coldlog.IsSegment("operations.jsonl"))
	assert.False(t, coldlog.IsSegment("operations-removed-op_1.jsonl"))
}

func TestAnEntryWithNoLinesAppendsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations-2026-12.jsonl.zst")
	e, err := coldlog.NewEntry()
	require.NoError(t, err)
	require.NoError(t, e.Commit(path, 0o640))
	_, err = os.Stat(path)
	assert.True(t, os.IsNotExist(err))
}
