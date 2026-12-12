package ops

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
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
