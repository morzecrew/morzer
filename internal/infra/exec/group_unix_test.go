//go:build unix

package exec_test

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A timed-out command whose grandchild ignores SIGTERM and holds its output
// open is still ended once the grace period is up: the whole group is killed
// then, not only the child Go started.
func TestATimeoutKillsAGroupThatIgnoresTheStopAfterTheGrace(t *testing.T) {
	started := time.Now()
	_, err := exec.New().Run(context.Background(), exec.Command{
		Argv:         []string{"sh", "-c", `trap "" TERM; sleep 60 & wait`},
		Timeout:      time.Second,
		GraceTimeout: time.Second,
	})
	require.Error(t, err)
	assert.Less(t, time.Since(started), 15*time.Second, "the group outlived its grace period")
}
