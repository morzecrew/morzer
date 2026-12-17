package cli

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ui"
)

// A scheduled task's run writes its output to the log the task names, each
// line stamped, and nothing to the streams it was given (RFC 0079 p4#2).
func TestATaskLogTakesTheRunsOutputStamped(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(t.TempDir(), "doctor.log")
	require.NoError(t, os.WriteFile(path, []byte("an earlier run\n"), 0o600))
	var out, errOut bytes.Buffer
	code := ExecuteWith(context.Background(), BuildInfo{Version: "1.2.3"},
		[]string{"--root", root, "ls", "--task-log", path}, ui.Streams{Out: &out, Err: &errOut})
	assert.Empty(t, out.String())
	assert.Empty(t, errOut.String())

	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Regexp(t, regexp.MustCompile(`(?s)^an earlier run\n\d{4}-\d\d-\d\dT\S+ \S`), string(data),
		"appended, and stamped; exit %d", code)
}

// The log is in the machine's tree, written only once the tree's guard has
// passed: a run that never reaches it writes nothing there (RFC 0079 row 69).
func TestATaskLogIsWrittenOnlyPastTheGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boot.log")
	var out, errOut bytes.Buffer
	code := ExecuteWith(context.Background(), BuildInfo{Version: "1.2.3"},
		[]string{"ls", "--no-such-flag", "--task-log", path}, ui.Streams{Out: &out, Err: &errOut})
	require.Equal(t, 2, code)
	assert.NoFileExists(t, path)
	assert.Empty(t, out.String()+errOut.String())
}

// The value is read as cobra would read it, and only before a bare "--".
func TestTheTaskLogIsReadFromTheArguments(t *testing.T) {
	assert.Equal(t, `C:\l\a.log`, taskLogPath([]string{"backup", "--task-log", `C:\l\a.log`}))
	assert.Equal(t, `C:\l\a.log`, taskLogPath([]string{"backup", `--task-log=C:\l\a.log`}))
	assert.Empty(t, taskLogPath([]string{"backup"}))
	assert.Empty(t, taskLogPath([]string{"backup", "--task-log"}))
	assert.Empty(t, taskLogPath([]string{"exec", "--", "--task-log", "x"}))
	assert.Equal(t, "b", taskLogPath([]string{"--task-log", "a", "backup", "--task-log=b", "--", "--task-log", "c"}))
	assert.Equal(t, "--task-log=b", taskLogPath([]string{"--task-log", "--task-log=b"}))
}

// A log past its limit moves to .1, each older one up, and the oldest goes.
func TestATaskLogPastItsLimitIsMovedAside(t *testing.T) {
	path := filepath.Join(t.TempDir(), "backup.log")
	for n := 1; n <= taskLogKept; n++ {
		require.NoError(t, os.WriteFile(fmt.Sprintf("%s.%d", path, n), []byte(fmt.Sprint(n)), 0o600))
	}
	require.NoError(t, os.WriteFile(path, bytes.Repeat([]byte("x"), taskLogLimit+1), 0o600))

	f, err := openTaskLog(path)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Zero(t, info.Size(), "a new log")
	big, err := os.Stat(path + ".1")
	require.NoError(t, err)
	assert.Equal(t, int64(taskLogLimit+1), big.Size())
	for n := 2; n <= taskLogKept; n++ {
		data, err := os.ReadFile(fmt.Sprintf("%s.%d", path, n))
		require.NoError(t, err)
		assert.Equal(t, fmt.Sprint(n-1), string(data))
	}
	assert.NoFileExists(t, fmt.Sprintf("%s.%d", path, taskLogKept+1))

	// One under the limit is appended to.
	require.NoError(t, os.WriteFile(path, []byte("small"), 0o600))
	f, err = openTaskLog(path)
	require.NoError(t, err)
	require.NoError(t, f.Close())
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "small", string(data))
}

// What a run writes before the guard passes is held, and reaches the log, in
// order, once it is opened.
func TestATaskLogKeepsWhatCameBeforeTheGuard(t *testing.T) {
	path := filepath.Join(t.TempDir(), "boot.log")
	l := &taskLog{path: path}
	_, _ = l.Write([]byte("before\n"))
	assert.NoFileExists(t, path)
	l.open()
	_, _ = l.Write([]byte("after\n"))
	l.close()
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "before\nafter\n", string(data))
}
