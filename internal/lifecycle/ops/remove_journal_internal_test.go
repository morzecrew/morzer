package ops

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

// The journal a removal keeps is compressed whole, every line as it was
// (#720), and one that cannot be stays as it is.
func TestARemovedJournalIsCompressedWhole(t *testing.T) {
	dir := t.TempDir()
	lines := []string{`{"id":"op_a","status":"running"}`, `{"id":"op_b"}`, `{"id":"op_a","status":"succeeded"}`, ``}
	path := filepath.Join(dir, "operations-removed-op_x.jsonl")
	var data []byte
	for _, l := range lines {
		data = append(data, l+"\n"...)
	}
	require.NoError(t, os.WriteFile(path, data, 0o640))

	out, err := compressJournal(path)
	require.NoError(t, err)
	assert.Equal(t, path+".zst", out)
	assert.NoFileExists(t, path)
	var got []string
	require.NoError(t, coldlog.Each([]string{out}, func(line []byte) bool {
		got = append(got, string(line))
		return true
	}))
	assert.Equal(t, lines, got)

	// A line the format cannot hold leaves the journal plain.
	odd := filepath.Join(dir, "operations-removed-op_y.jsonl")
	require.NoError(t, os.WriteFile(odd, []byte("{\"id\":\"op_y\"}\n\x18\n"), 0o640))
	_, err = compressJournal(odd)
	require.Error(t, err)
	assert.FileExists(t, odd)
	assert.NoFileExists(t, odd+".zst")

	// So does an empty one, which there is nothing to compress of.
	empty := filepath.Join(dir, "operations-removed-op_z.jsonl")
	require.NoError(t, os.WriteFile(empty, nil, 0o640))
	out, err = compressJournal(empty)
	require.NoError(t, err)
	assert.Equal(t, empty, out)
	assert.FileExists(t, empty)
}

// An append that holds the journal's lock as the removal renames it lands in
// what is compressed, not in the plain file compressing removes: an `exec`
// takes no deployment lock, so its record may come after the removal's
// last (#746).
func TestAnAppendHoldingTheJournalIsCompressedWithIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operations-removed-op_x.jsonl")
	require.NoError(t, os.WriteFile(path, []byte(`{"id":"op_remove"}`+"\n"), 0o640))
	appender, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0)
	require.NoError(t, err)
	require.NoError(t, syscall.Flock(int(appender.Fd()), syscall.LOCK_EX))

	done := make(chan string)
	go func() {
		out, err := compressJournal(path)
		assert.NoError(t, err)
		done <- out
	}()
	time.Sleep(100 * time.Millisecond)
	_, err = appender.WriteString(`{"id":"op_exec"}` + "\n")
	require.NoError(t, err)
	require.NoError(t, appender.Close())

	var got []string
	require.NoError(t, coldlog.Each([]string{<-done}, func(line []byte) bool {
		got = append(got, string(line))
		return true
	}))
	assert.Equal(t, []string{`{"id":"op_remove"}`, `{"id":"op_exec"}`}, got)
}

// A removal keeps the journals earlier removals left, compressed or not.
func TestARemovalKeepsEarlierRemovedJournals(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	keep := d.managerKept(false)
	for _, name := range []string{
		"operations.jsonl",
		"operations-removed-op_x.jsonl",
		"operations-removed-op_x.jsonl.zst",
		"operations-removed-op_x-2026-11.jsonl.zst",
		"operations-2026-12.jsonl.zst",
	} {
		assert.True(t, keep(name), name)
	}
	assert.False(t, keep("operations-removed-op_x.zst"))
	assert.False(t, d.managerKept(true)("operations-removed-op_x.jsonl.zst"))
}
