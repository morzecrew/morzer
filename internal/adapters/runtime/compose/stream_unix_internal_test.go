//go:build unix

package compose

import (
	"bufio"
	"context"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// Context cancellation is the ctx-driven half of the same promise: the group
// TERM from cmd.Cancel must bring the tree down without anyone calling Close
// first. The witness is the *grandchild's* PID, not the group: the unreaped
// leader stays a zombie until someone Waits, which keeps the group ID alive
// even though every member is dead -- while a leader-only kill (the bug this
// pins) would leave the reparented sleep genuinely running.
func TestCancellationTerminatesTheWholeProcessGroup(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	sc := startShellStream(t, ctx, "sleep 60 & echo $!; wait")

	line, err := bufio.NewReader(sc).ReadString('\n')
	if err != nil {
		t.Fatalf("stream delivered nothing: %v", err)
	}
	child, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil {
		t.Fatalf("the script printed %q, want its child's pid", line)
	}

	cancel()
	waitFor(t, "the group's child to die", func() bool {
		return syscall.Kill(child, 0) == syscall.ESRCH
	})

	if err := sc.Close(); err != nil {
		t.Fatalf("closing after cancellation: %v", err)
	}
}
