//go:build unix

package suite

import (
	"context"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// Every refusal of the request is exit 2 before the lock: nothing journalled,
// nothing run, nothing copied.
func TestWhatATaskCannotBeGivenIsRefusedBeforeTheLock(t *testing.T) {
	h := inputsHarness(t, restoreTask, reindexTask)
	ctx := context.Background()
	fifo := filepath.Join(t.TempDir(), "pipe")
	require.NoError(t, syscall.Mkfifo(fifo, 0o600))
	large := writeInput(t, strings.Repeat("x", 2*1024))
	before := len(taskRecords(t, h))

	for label, tc := range map[string]struct {
		opts ops.TaskOptions
		want string
	}{
		"an undeclared input": {ops.TaskOptions{Name: "restore", Inputs: map[string]string{
			"snapshot": writeInput(t, "x"), "extra": writeInput(t, "y")}}, `declares no input "extra"`},
		"an input to a task with none": {ops.TaskOptions{Name: "reindex",
			Inputs: map[string]string{"snapshot": writeInput(t, "x")}}, "takes no inputs"},
		"a declared input not given": {ops.TaskOptions{Name: "restore"}, "needs --input snapshot=<path>"},
		"a directory": {ops.TaskOptions{Name: "restore",
			Inputs: map[string]string{"snapshot": t.TempDir()}}, "is a directory, not a file"},
		"a named pipe": {ops.TaskOptions{Name: "restore",
			Inputs: map[string]string{"snapshot": fifo}}, "is a named pipe, not a file"},
		"a missing file": {ops.TaskOptions{Name: "restore",
			Inputs: map[string]string{"snapshot": filepath.Join(t.TempDir(), "nope")}}, "cannot open"},
		"a file over max_size": {ops.TaskOptions{Name: "restore",
			Inputs: map[string]string{"snapshot": large}}, "takes at most 1KiB"},
	} {
		_, err := ops.RunTask(ctx, h.Deps, tc.opts)
		require.Error(t, err, label)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "%s: %v", label, err)
		assert.Contains(t, err.Error(), tc.want, label)
	}
	assert.Len(t, taskRecords(t, h), before, "a refused request was journalled")
	assert.Empty(t, stagingLeft(t, h))
}
