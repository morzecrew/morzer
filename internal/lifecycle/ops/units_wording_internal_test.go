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
}
