//go:build unix

package ops

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/coldlog"
)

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
