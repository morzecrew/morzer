package exec

import (
	osexec "os/exec"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// A kill that comes after its job was released ends nothing: Windows hands a
// closed handle's value to the next one opened, so it would end another job.
func TestAKillAfterReleaseEndsNoOtherJob(t *testing.T) {
	first, err := newGroup(osexec.Command("cmd", "/c", "exit 0"))
	require.NoError(t, err)
	stale := first.job
	first.release()

	c := osexec.Command("ping", "-n", "30", "127.0.0.1")
	second, err := newGroup(c)
	require.NoError(t, err)
	defer second.release()
	require.NoError(t, c.Start())
	require.NoError(t, second.attach())
	defer func() { second.kill(); _ = c.Wait() }()
	if second.job != stale {
		t.Skip("Windows did not reuse the released handle's value, so there is nothing to end by mistake")
	}

	first.kill()
	done := make(chan struct{})
	go func() { _, _ = c.Process.Wait(); close(done) }()
	select {
	case <-done:
		t.Fatal("a kill after release ended another job's process")
	case <-time.After(time.Second):
	}
}
