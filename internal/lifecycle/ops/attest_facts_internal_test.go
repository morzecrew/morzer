package ops

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/test/fakes"
)

func factsTargets(urls ...string) domain.Installation {
	var inst domain.Installation
	for _, url := range urls {
		inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: url})
	}
	return inst
}

func names(from, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = fmt.Sprintf("op_%04d.json", from+i)
	}
	return out
}

// A target is asked once it owes a tenth of the bound, or a day after the
// oldest it owes was removed here (#721).
func TestATargetIsAskedOnceATenthOrADayIsOwed(t *testing.T) {
	inst := factsTargets("file:///a")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var f factsStatements

	f.owe(inst, names(0, 99), now)
	assert.Empty(t, f.due(inst, 1000, now), "99 of a tenth of 1000")
	assert.Empty(t, f.due(inst, 1000, now.Add(23*time.Hour)))
	assert.Equal(t, names(0, 99), f.due(inst, 1000, now.Add(24*time.Hour))["file:///a"], "a day")

	f.owe(inst, names(99, 1), now)
	assert.Equal(t, names(0, 100), f.due(inst, 1000, now)["file:///a"], "a tenth")
}

// A pass sends at most a thousand, and what it deleted leaves the record.
func TestAPassSendsAThousandAndForgetsWhatWentThrough(t *testing.T) {
	inst := factsTargets("file:///a")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var f factsStatements
	f.owe(inst, names(0, 2500), now)

	due := f.due(inst, 1000, now)["file:///a"]
	assert.Equal(t, names(0, 1000), due)
	f.sent("file:///a", due, false, now)
	assert.Equal(t, names(1000, 1000), f.due(inst, 1000, now)["file:///a"])

	f.sent("file:///a", names(1000, 1500), false, now)
	assert.Empty(t, f.Targets, "a target that owes nothing is forgotten")
}

// A target that failed keeps what it owes and is not asked again for a day.
func TestATargetThatFailedIsAskedAgainADayLater(t *testing.T) {
	inst := factsTargets("file:///a", "file:///b")
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var f factsStatements
	f.owe(inst, names(0, 200), now)

	f.sent("file:///a", names(0, 50), true, now)
	due := f.due(inst, 1000, now.Add(time.Hour))
	assert.NotContains(t, due, "file:///a")
	assert.Equal(t, names(0, 200), due["file:///b"])
	assert.Equal(t, names(50, 150), f.due(inst, 1000, now.Add(24*time.Hour))["file:///a"])
}

// A target no longer configured is forgotten, and one owing more than ten
// thousand forgets the oldest.
func TestWhatATargetOwesIsBounded(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	var f factsStatements
	f.owe(factsTargets("file:///a", "file:///b"), names(0, maxFactsDeletes), now)
	f.owe(factsTargets("file:///a"), names(maxFactsDeletes, 5), now)

	assert.NotContains(t, f.Targets, "file:///b")
	owed := f.Targets["file:///a"].Names
	assert.Len(t, owed, maxFactsDeletes)
	assert.Equal(t, names(5, 1), owed[:1], "the oldest five forgotten")
}

func factsRun(id string, status domain.OperationStatus) domain.OperationRecord {
	return domain.OperationRecord{ID: id, Status: status}
}

// A statement is recorded once, however often its run reports it filed.
func TestAFactsStatementIsRecordedOnce(t *testing.T) {
	var f factsStatements
	f.add(factsRun("op_1", domain.StatusSucceeded))
	f.add(factsRun("op_2", domain.StatusSucceeded))
	f.add(factsRun("op_1", domain.StatusSucceeded))
	assert.Equal(t, []string{"op_1.json", "op_2.json"}, f.Statements)
}

// The statements past the bound go oldest first, a thousand a pass, and the
// newest that succeeded stays whatever its age.
func TestTheNewestSucceededFactsStatementStays(t *testing.T) {
	var f factsStatements
	f.add(factsRun("op_1", domain.StatusSucceeded))
	f.add(factsRun("op_2", domain.StatusSucceeded))
	f.add(factsRun("op_3", domain.StatusFailed))
	f.add(factsRun("op_4", domain.StatusInterrupted))
	assert.Equal(t, []string{"op_1.json", "op_3.json"}, f.past(1))
	assert.Empty(t, f.past(4))

	var many factsStatements
	for i := range maxFactsRemovals + 10 {
		many.add(factsRun(fmt.Sprintf("op_%04d", i), domain.StatusFailed))
	}
	assert.Equal(t, names(0, maxFactsRemovals), many.past(1))
}

// A name filed here again since it was removed is left on the target, and a
// pass that went through forgets every name it was given, that one included.
func TestAPassThatWentThroughForgetsEveryName(t *testing.T) {
	fake := fakes.NewBackupTarget()
	registry, err := target.NewRegistry(fake)
	require.NoError(t, err)
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo"), Targets: registry, Objects: registry}
	require.NoError(t, os.MkdirAll(d.Paths.AttestationsDir(), 0o755))
	require.NoError(t, os.MkdirAll(d.Paths.ManagerDir(), 0o755))
	const url, prefix = "memory:///offsite", "attestations/demo/inst_1"
	owed := names(0, 3)
	require.NoError(t, d.writeFactsStatements(factsStatements{Prefix: prefix, Targets: map[string]*factsDeletes{
		url: {Names: owed, Since: time.Now()},
	}}))
	require.NoError(t, os.WriteFile(filepath.Join(d.Paths.AttestationsDir(), owed[0]), []byte("{}"), 0o640))

	d.deleteFactsStatements(context.Background(), domain.BackupTargetConfig{URL: url}, prefix, owed, 1000)

	f, ok := d.readFactsStatements(prefix)
	require.True(t, ok)
	assert.Empty(t, f.Targets, "a name the pass deleted is still owed")
	for _, key := range fake.Deletes() {
		assert.NotContains(t, key, owed[0], "a statement filed again was deleted from the target")
	}
	assert.NotEmpty(t, fake.Deletes())
}

// factsRuns journals the facts runs, a minute apart, each with its statement
// on this machine, and returns a Deps over them and the installation.
func factsRuns(t *testing.T, statuses ...domain.OperationStatus) (*Deps, domain.Installation) {
	t.Helper()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Paths: paths, State: state.New(paths)}
	require.NoError(t, os.MkdirAll(paths.AttestationsDir(), 0o755))
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	for i, status := range statuses {
		id := fmt.Sprintf("op_%c", 'a'+i)
		require.NoError(t, d.State.AppendOperation(context.Background(), domain.OperationRecord{
			SchemaVersion: 1, ID: id, Type: domain.OpTypeTask, Status: status,
			StartedAt: domain.NewTime(start.Add(time.Duration(i) * time.Minute)),
			Flags:     map[string]string{"facts": "true"},
		}))
		require.NoError(t, os.WriteFile(filepath.Join(paths.AttestationsDir(), id+".json"), []byte("{}"), 0o640))
	}
	return d, domain.Installation{Product: "demo", ID: "inst_01TESTINSTALLATION"}
}

// staleRecord stands in for a record the runs after it could not write.
func staleRecord(t *testing.T, d *Deps, inst domain.Installation, f factsStatements) {
	t.Helper()
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	require.NoError(t, err)
	f.Prefix = prefix
	require.NoError(t, d.writeFactsStatements(f))
}

// statementsLeft are the statements on this machine.
func statementsLeft(t *testing.T, d *Deps) []string {
	t.Helper()
	entries, err := os.ReadDir(d.Paths.AttestationsDir())
	require.NoError(t, err)
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// A record the journal has to catch up keeps the journal's order, so the
// oldest go, and the newest that succeeded among the runs it missed stays.
func TestACaughtUpRecordRemovesTheOldestAndKeepsTheNewestSuccess(t *testing.T) {
	d, inst := factsRuns(t, domain.StatusSucceeded, domain.StatusSucceeded, domain.StatusFailed, domain.StatusFailed)
	inst.Policy.RetainOperations = 2
	// op_b's run could not write the record, so it names op_a's success.
	staleRecord(t, d, inst, factsStatements{Statements: []string{"op_a.json", "op_c.json"}, Succeeded: "op_a.json"})

	boundFactsStatements(context.Background(), d, inst, domain.OperationRecord{
		ID: "op_d", Type: domain.OpTypeTask, Status: domain.StatusFailed, Flags: map[string]string{"facts": "true"},
	})
	assert.Equal(t, []string{"op_b.json", "op_c.json", "op_d.json"}, statementsLeft(t, d))
}

// A record that stood stale while the journal's trim archived the runs it
// missed catches them up from the archive, and they go in their turn.
func TestARecordStaleAcrossATrimCatchesUpFromTheArchive(t *testing.T) {
	ctx := context.Background()
	d, inst := factsRuns(t, domain.StatusFailed, domain.StatusFailed, domain.StatusFailed, domain.StatusFailed)
	inst.Policy.RetainOperations = 1
	dropped, err := state.New(d.Paths).TrimJournal(ctx, 1)
	require.NoError(t, err)
	require.Equal(t, 3, dropped, "op_a to op_c archived")
	staleRecord(t, d, inst, factsStatements{Statements: []string{"op_a.json"}})

	boundFactsStatements(ctx, d, inst, domain.OperationRecord{
		ID: "op_d", Type: domain.OpTypeTask, Status: domain.StatusFailed, Flags: map[string]string{"facts": "true"},
	})
	assert.Equal(t, []string{"op_d.json"}, statementsLeft(t, d))
}
