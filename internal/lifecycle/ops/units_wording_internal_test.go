package ops

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/test/fakes"
)

// On Windows a doctor that cannot read the tasks says why: the machine's are
// read only by an administrator, and a tree under --root has none (RFC 0079
// §5.8).
func TestWindowsDoctorSaysWhyItReadsNoTasks(t *testing.T) {
	ctx := context.Background()
	sup := fakes.NewSupervisor()
	sup.Present = false
	inst := domain.Installation{Product: "demo"}

	machine := (&Deps{Platform: "windows", Paths: domain.DefaultPaths("demo"), Supervisor: sup}).checkUnits(inst).Run(ctx)
	assert.Equal(t, events.CheckWarn, machine.Status)
	assert.Contains(t, machine.Message, "scheduled tasks that run as SYSTEM can be read only by an administrator; ")
	assert.Equal(t, "run `morzer doctor` as administrator", machine.Remedy)

	under := (&Deps{Platform: "windows", Paths: domain.PathsUnder(t.TempDir(), "demo"), Supervisor: sup}).checkUnits(inst).Run(ctx)
	assert.Equal(t, events.CheckOK, under.Status)
	assert.Equal(t, "a tree under --root gets no scheduled tasks: Task Scheduler runs every task as SYSTEM, "+
		"and only the machine's tree is protected for that", under.Message)
	assert.True(t, under.Stated, "doctor's folded view hides why the tree has no tasks")
}

// On Linux and a Mac a tree under --root gets no units either, and doctor says
// why (#821); the machine's tree, and on Linux the user's, say what they said.
func TestDoctorSaysATreeUnderRootGetsNoUnits(t *testing.T) {
	ctx := context.Background()
	sup := fakes.NewSupervisor()
	sup.Present = false
	inst := domain.Installation{Product: "demo"}
	check := func(platform string, paths domain.Paths) events.CheckResult {
		return (&Deps{Platform: platform, Paths: paths, Supervisor: sup}).checkUnits(inst).Run(ctx)
	}
	under := domain.PathsUnder(t.TempDir(), "demo")

	linux := check("linux", under)
	assert.Equal(t, events.CheckOK, linux.Status)
	assert.Equal(t, "a tree under --root gets no systemd units: systemd would run them as root, "+
		"and only the machine's tree is protected for that", linux.Message)
	assert.True(t, linux.Stated, "doctor's folded view hides why the tree has no units")
	mac := check("darwin", under)
	assert.Equal(t, events.CheckOK, mac.Status)
	assert.Equal(t, "a tree under --root gets no launchd jobs: launchd runs every job as root, "+
		"and only the machine's tree is protected for that", mac.Message)
	assert.True(t, mac.Stated, "doctor's folded view hides why the tree has no jobs")

	assert.Equal(t, "systemd is not in use on this host", check("linux", domain.DefaultPaths("demo")).Message)
	assert.Equal(t, "systemd is not in use on this host",
		check("linux", domain.UserPaths(t.TempDir(), t.TempDir(), "demo")).Message)
	machine := check("darwin", domain.DefaultPaths("demo"))
	assert.Equal(t, events.CheckWarn, machine.Status)
	assert.Contains(t, machine.Message, "launchd's jobs can be read only as root; ")
	assert.Equal(t, "run `sudo morzer doctor`", machine.Remedy)
}
