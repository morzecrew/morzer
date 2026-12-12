package coldlog_test

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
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
