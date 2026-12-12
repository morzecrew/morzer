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

func read(t *testing.T, key func([]byte) (string, bool), paths ...string) []string {
	t.Helper()
	var out []string
	require.NoError(t, coldlog.Each(paths, key, func(line []byte) bool {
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
	assert.Equal(t, []string{"a", "b", "c"}, read(t, nil, path))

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
	assert.Equal(t, []string{"kept"}, read(t, nil, path))

	commit(t, path, "after")
	assert.Equal(t, []string{"kept", "after"}, read(t, nil, path))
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

	assert.Equal(t, []string{"first", "last"}, read(t, nil, path))
}

func TestEachGivesAKeyOnce(t *testing.T) {
	base := filepath.Join(t.TempDir(), "operations")
	nov := coldlog.Name(base, time.Date(2026, 11, 3, 0, 0, 0, 0, time.UTC))
	dec := coldlog.Name(base, time.Date(2026, 12, 3, 0, 0, 0, 0, time.UTC))
	commit(t, nov, "op_1 a", "op_2 a")
	commit(t, nov, "op_2 again")
	commit(t, dec, "op_1 again", "op_3 a", "unkeyed")

	key := func(line []byte) (string, bool) {
		k, _, ok := strings.Cut(string(line), " ")
		return k, ok
	}
	paths, err := coldlog.Segments(base)
	require.NoError(t, err)
	assert.Equal(t, []string{nov, dec}, paths)
	assert.Equal(t, []string{"op_1 a", "op_2 a", "op_3 a"}, read(t, key, paths...))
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
