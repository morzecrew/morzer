package suite

import (
	"context"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/test/fakes"
)

// A machine keeps the statements of its newest retention.operations finished
// facts runs, here and on its targets, and every other statement as before
// (#721).
func TestOnlyTheNewestFactsRunsStatementsAreKept(t *testing.T) {
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "2"}))
	for range 5 {
		_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
		require.NoError(t, err)
	}

	facts, others := statementsByKind(t, f)
	require.Greater(t, len(facts), 2)
	require.NotEmpty(t, others)
	here := filedNames(t, f.h)
	there := pushedStatements(t, f.offsite)
	for i, name := range facts {
		kept := i < 2
		assert.Equal(t, kept, slices.Contains(here, name), "%s here", name)
		assert.Equal(t, kept, slices.Contains(there, name), "%s on the target", name)
		for _, companion := range []string{".minisig", ".sigs"} {
			assert.False(t, !kept && slices.Contains(there, name+companion), "%s%s left on the target", name, companion)
		}
	}
	for _, name := range others {
		assert.Contains(t, here, name, "an operation's statement that is not a facts run's")
	}
}

// A machine that filed facts runs' statements before it kept a record of them
// bounds them all at once the record is derived, from the journal (#721).
func TestTheFactsRunsStatementsFiledBeforeTheRecordAreBoundToo(t *testing.T) {
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	for range 4 {
		_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
		require.NoError(t, err)
	}
	before, _ := statementsByKind(t, f)
	require.Greater(t, len(before), 2)

	require.NoError(t, os.Remove(f.h.Paths.FactsStatementsFile()))
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "1"}))
	_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)

	facts, _ := statementsByKind(t, f)
	here := filedNames(t, f.h)
	for i, name := range facts {
		assert.Equal(t, i < 1, slices.Contains(here, name), "%s here", name)
	}
}

// A target that refuses the deletes keeps what it holds, warns once, and is
// not asked again that day; the other targets delete theirs (#721).
func TestATargetRefusingTheFactsRunsDeletesWarnsOnceADay(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	refusing := fakes.NewBackupTarget()
	refusing.FailDeleteWith = domain.BackupError(fs.ErrPermission, "AccessDenied: deletes are not allowed here")
	registry, err := target.NewRegistry(localdir.New(), refusing)
	require.NoError(t, err)
	f.h.Deps.Targets, f.h.Deps.Objects = registry, registry
	inst := installation(t, f.h)
	inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "memory:///offsite"})
	require.NoError(t, f.h.Deps.State.SaveInstallation(ctx, inst))

	// Setting it applies, which runs the facts task too.
	warned := messages(f.h, events.LevelWarn)
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "1"}))
	for range 4 {
		_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
		require.NoError(t, err, "a refused delete failed the operation")
	}

	about := containing(*warned, "retention.operations")
	require.Len(t, about, 1, "warned about other than once: %q", *warned)
	assert.Contains(t, about[0], "memory:///offsite")
	assert.Contains(t, about[0], "let its credential delete under attestations/")
	assert.Len(t, refusing.Deletes(), 1, "the refusing target was asked again within the day")
	facts, _ := statementsByKind(t, f)
	assert.Equal(t, facts[:1], intersect(facts, pushedStatements(t, f.offsite)), "the other target kept more")
}

// A record that cannot be written removes nothing, so no delete a target is
// owed is lost; once it can be, the statements past the bound go (#721).
func TestARecordNotWrittenRemovesNoFactsRunsStatement(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	for range 3 {
		_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
		require.NoError(t, err)
	}
	before, _ := statementsByKind(t, f)
	require.Greater(t, len(before), 2)
	ring := f.h.Paths.FactsStatementsFile()
	require.NoError(t, os.Remove(ring))
	require.NoError(t, os.Mkdir(ring, 0o755))

	warned := messages(f.h, events.LevelWarn)
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "1"}))
	assert.NotEmpty(t, containing(*warned, "cannot record the facts runs' attestations"), "%q", *warned)
	facts, _ := statementsByKind(t, f)
	here := filedNames(t, f.h)
	for _, name := range facts {
		assert.Contains(t, here, name, "removed without a record")
	}

	require.NoError(t, os.Remove(ring))
	_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
	require.NoError(t, err)
	facts, _ = statementsByKind(t, f)
	here = filedNames(t, f.h)
	for i, name := range facts {
		assert.Equal(t, i < 1, slices.Contains(here, name), "%s here", name)
	}
}

// A run whose record was not written, so an older one stands, is caught up
// from the journal, and its statement goes in its turn (#721).
func TestAFactsRunTheRecordMissedIsCaughtUp(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	require.NoError(t, setSettings(t, f.h, map[string]string{"retention.operations": "2"}))
	_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
	require.NoError(t, err)
	stale, err := os.ReadFile(f.h.Paths.FactsStatementsFile())
	require.NoError(t, err)
	_, err = ops.Apply(ctx, f.h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(f.h.Paths.FactsStatementsFile(), stale, 0o640))

	for run := range 4 {
		_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
		require.NoError(t, err)
		facts, _ := statementsByKind(t, f)
		here := filedNames(t, f.h)
		for i, name := range facts {
			assert.Equal(t, i < 2, slices.Contains(here, name), "run %d: %s here", run, name)
		}
	}
}

func intersect(a, b []string) []string {
	var out []string
	for _, s := range a {
		if slices.Contains(b, s) {
			out = append(out, s)
		}
	}
	return out
}

// statementsByKind names the statements the machine's operations file: the
// finished facts runs', newest first, and the others'. Read from the history
// with its archive, so a run the journal's trim dropped is named too.
func statementsByKind(t *testing.T, f *factsRig) (facts, others []string) {
	t.Helper()
	all, err := ops.ListHistory(context.Background(), f.h.Deps, 0)
	require.NoError(t, err)
	filed := filedNames(t, f.h)
	for _, rec := range all.Operations {
		name := rec.ID + ".json"
		switch {
		case rec.FinishedFactsRun():
			facts = append(facts, name)
		case slices.Contains(filed, name) && !strings.HasPrefix(name, "."):
			others = append(others, name)
		}
	}
	return facts, others
}
