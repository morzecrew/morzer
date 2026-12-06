package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Two operations' prunes can overlap, so one finds a statement the other has
// removed, which is not an error (RFC 0049 decision 5).
func TestRemovingAStatementAlreadyGoneIsNotAnError(t *testing.T) {
	require.NoError(t, removeStatement(filepath.Join(t.TempDir(), "op_1.json")))
}

func statementsIn(t *testing.T, d *Deps, n int) {
	t.Helper()
	require.NoError(t, os.MkdirAll(d.Paths.AttestationsDir(), 0o755))
	for i := range n {
		require.NoError(t, os.WriteFile(
			filepath.Join(d.Paths.AttestationsDir(), fmt.Sprintf("op_%d.json", i)), []byte("{}"), 0o644))
	}
}

// A count that reached here negative removes nothing rather than panic after
// the operation has run.
func TestANegativeCountPrunesNothing(t *testing.T) {
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	statementsIn(t, d, 3)
	inst := domain.Installation{Policy: domain.Policy{RetainAttestations: -5}}
	assert.NotPanics(t, func() { pruneStatements(context.Background(), d, inst) })
	left, err := localStatements(d.Paths.AttestationsDir())
	require.NoError(t, err)
	assert.Len(t, left, 3)
}

// A build with targets and no object store cannot tell what a target holds,
// so it keeps everything, as `attestationTargets` already pushes nothing.
func TestNoObjectStoreKeepsEveryStatement(t *testing.T) {
	registry, err := target.NewRegistry(localdir.New())
	require.NoError(t, err)
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo"), Targets: registry}
	statementsIn(t, d, 3)
	inst := domain.Installation{
		Policy: domain.Policy{RetainAttestations: 1},
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "file://" + t.TempDir()}}},
	}
	assert.NotPanics(t, func() { pruneStatements(context.Background(), d, inst) })
	left, err := localStatements(d.Paths.AttestationsDir())
	require.NoError(t, err)
	assert.Len(t, left, 3)
}

// neverFreeLocker is held by somebody else for as long as anyone waits.
type neverFreeLocker struct{ ports.Locker }

func (neverFreeLocker) Acquire(ctx context.Context, name string, _ ports.LockOptions) (func() error, error) {
	<-ctx.Done()
	return nil, domain.Interrupted("gave up waiting for the %s lock", name)
}

// The wait for the attestation lock is bounded, so a holder stuck on a target
// that does not answer cannot hold an operation's end open.
func TestTheAttestationLockWaitIsBounded(t *testing.T) {
	defer func(was time.Duration) { attestationLockWait = was }(attestationLockWait)
	attestationLockWait = 10 * time.Millisecond

	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo"), Locker: neverFreeLocker{}}
	statementsIn(t, d, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		pruneStatements(context.Background(), d, domain.Installation{Policy: domain.Policy{RetainAttestations: 1}})
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the prune waited for the attestation lock without bound")
	}
	left, err := localStatements(d.Paths.AttestationsDir())
	require.NoError(t, err)
	assert.Len(t, left, 3, "the prune ran without the lock")
}

// sizedStatement is a statement the size an update files, about 4 KB: two
// images and eighteen steps.
func sizedStatement(tb testing.TB, id string, started time.Time, outcome string) []byte {
	tb.Helper()
	stmt := domain.Statement{
		Type:          domain.StatementType,
		Subject:       []domain.Subject{{Name: "demo 1.3.1", Digest: map[string]string{"sha256": strings.Repeat("4", 64)}}},
		PredicateType: domain.PredicateType,
	}
	p := &stmt.Predicate
	p.Bound = domain.AttestationBound
	p.Operation = domain.AttestedOperation{
		ID: id, Kind: "update", Started: domain.NewTime(started), Ended: domain.NewTime(started.Add(time.Second)), Outcome: outcome,
	}
	p.Installation = domain.AttestedInstallation{ID: "inst_01M942QNPMS0CDX1NHXW1BFXB3", Product: "demo", ManagerVersion: "0.22.0"}
	p.Release = domain.AttestedRelease{FromVersion: "1.3.0", ToVersion: "1.3.1", ContentDigest: "sha256:" + strings.Repeat("4", 64)}
	for _, name := range []string{"app", "db"} {
		p.Images = append(p.Images, domain.AttestedImage{Ref: "registry.example/demo/" + name, Digest: "sha256:" + strings.Repeat("f", 64), Origin: "registry"})
	}
	p.Config = domain.AttestedConfig{ParameterNames: []string{"log_level"}, RenderedDigest: "sha256:" + strings.Repeat("d", 64)}
	for i := range 18 {
		p.Steps = append(p.Steps, domain.AttestedStep{ID: fmt.Sprintf("step-%02d", i), Status: "succeeded", DurationMS: int64(i)})
	}
	body, err := json.MarshalIndent(stmt, "", "  ")
	require.NoError(tb, err)
	return body
}

// BenchmarkPruneAmongThousandsOfStatements is the prune an operation runs at
// a retention of 3000, filing one statement and removing one (#576).
func BenchmarkPruneAmongThousandsOfStatements(b *testing.B) {
	const n = 3000
	d := &Deps{Paths: domain.PathsUnder(b.TempDir(), "demo")}
	require.NoError(b, os.MkdirAll(d.Paths.AttestationsDir(), 0o755))
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	file := func(i int) {
		at := start.Add(time.Duration(i) * time.Hour)
		id := NewOperationID(at)
		require.NoError(b, os.WriteFile(filepath.Join(d.Paths.AttestationsDir(), id+".json"),
			sizedStatement(b, id, at, string(domain.StatusSucceeded)), 0o644))
	}
	for i := range n + 1 {
		file(i)
	}
	inst := domain.Installation{Policy: domain.Policy{RetainAttestations: n}}
	pruneStatements(context.Background(), d, inst)

	b.ResetTimer()
	for i := range b.N {
		b.StopTimer()
		file(n + 1 + i)
		b.StartTimer()
		pruneStatements(context.Background(), d, inst)
	}
}

// pruneDir is a machine with a manager directory, as init leaves one, and a
// way to file a statement that started i hours into 2026.
func pruneDir(t *testing.T) (*Deps, func(i int) string) {
	t.Helper()
	d := &Deps{Paths: domain.PathsUnder(t.TempDir(), "demo")}
	require.NoError(t, os.MkdirAll(d.Paths.AttestationsDir(), 0o755))
	require.NoError(t, os.MkdirAll(d.Paths.ManagerDir(), 0o755))
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	return d, func(i int) string {
		at := start.Add(time.Duration(i) * time.Hour)
		id := NewOperationID(at)
		path := filepath.Join(d.Paths.AttestationsDir(), id+".json")
		require.NoError(t, os.WriteFile(path, sizedStatement(t, id, at, string(domain.StatusSucceeded)), 0o644))
		return path
	}
}

// damage replaces a statement's bytes with as many that are not JSON, and
// gives it back the modification time it had unless moved is set.
func damage(t *testing.T, path string, grow bool, moved time.Duration) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	size := info.Size()
	if grow {
		size++
	}
	require.NoError(t, os.WriteFile(path, []byte(strings.Repeat("x", int(size))), 0o644))
	require.NoError(t, os.Chtimes(path, info.ModTime(), info.ModTime().Add(moved)))
}

// An operation's prune reads only the statements it has not read as they are
// now: one it ordered before keeps its place from the index while its size and
// modification time are unchanged (#576). Shown by changing a statement's bytes
// and keeping both, so it is ordered where it was read rather than first, as a
// statement that cannot be read is.
func TestThePruneReadsAStatementOnce(t *testing.T) {
	d, file := pruneDir(t)
	inst := domain.Installation{Policy: domain.Policy{RetainAttestations: 2}}
	file(0)
	second, third := file(1), file(2)
	pruneStatements(context.Background(), d, inst)

	damage(t, third, false, 0)
	file(3)
	pruneStatements(context.Background(), d, inst)
	assert.NoFileExists(t, second, "the oldest statement it had read was kept")
	assert.FileExists(t, third, "a statement it had read was read again")
}

// A statement whose size or modification time is not what the index recorded
// is read again, and an index that cannot be read is rebuilt, so neither can
// place a statement where it no longer belongs.
func TestThePruneReadsAgainWhatTheIndexCannotVouchFor(t *testing.T) {
	for name, change := range map[string]func(t *testing.T, d *Deps, path string){
		"size":          func(t *testing.T, _ *Deps, path string) { damage(t, path, true, 0) },
		"modified time": func(t *testing.T, _ *Deps, path string) { damage(t, path, false, time.Second) },
		"index not JSON": func(t *testing.T, d *Deps, path string) {
			damage(t, path, false, 0)
			require.NoError(t, os.WriteFile(d.Paths.AttestationOrderFile(), []byte("{"), 0o640))
		},
		// The other entries decode around one of the wrong type, and are
		// not trusted either.
		"index entry of the wrong type": func(t *testing.T, d *Deps, path string) {
			damage(t, path, false, 0)
			index, err := os.ReadFile(d.Paths.AttestationOrderFile())
			require.NoError(t, err)
			require.Contains(t, string(index), `"read":true`)
			require.NoError(t, os.WriteFile(d.Paths.AttestationOrderFile(),
				[]byte(strings.Replace(string(index), `"read":true`, `"read":"yes"`, 1)), 0o640))
		},
		"index past its bound": func(t *testing.T, d *Deps, path string) {
			damage(t, path, false, 0)
			index, err := os.ReadFile(d.Paths.AttestationOrderFile())
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(d.Paths.AttestationOrderFile(),
				append(index, strings.Repeat(" ", maxOrderEntry*4)...), 0o640))
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, file := pruneDir(t)
			inst := domain.Installation{Policy: domain.Policy{RetainAttestations: 2}}
			file(0)
			second, third := file(1), file(2)
			pruneStatements(context.Background(), d, inst)
			require.FileExists(t, d.Paths.AttestationOrderFile(), "the prune kept no index")

			change(t, d, third)
			file(3)
			pruneStatements(context.Background(), d, inst)
			assert.NoFileExists(t, third, "a statement that cannot be read now was not removed first")
			assert.FileExists(t, second, "a statement was removed ahead of one that cannot be read")
		})
	}
}

// The index keeps each statement's start and whether it could be read, so an
// operation's prune orders as one that reads every statement does (RFC 0049
// decision 11): by start, and one that cannot be read first, even when it
// names a start. The statement that waited for the lock is named first and
// started last.
func TestThePruneOrdersFromTheIndexAsFromTheStatements(t *testing.T) {
	d, file := pruneDir(t)
	dir := d.Paths.AttestationsDir()
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	named := func(id string, hours int) string {
		path := filepath.Join(dir, id+".json")
		at := start.Add(time.Duration(hours) * time.Hour)
		require.NoError(t, os.WriteFile(path, sizedStatement(t, id, at, string(domain.StatusSucceeded)), 0o644))
		return path
	}
	waited := named("op_00", 10)
	earliest := named("op_01", 1)
	notAStatement := filepath.Join(dir, "op_09.json")
	require.NoError(t, os.WriteFile(notAStatement,
		[]byte(`{"predicate":{"operation":{"id":"op_09","started":"2026-01-01T15:00:00Z"},"steps":"none"}}`), 0o644))
	file(20)
	file(21)
	inst := domain.Installation{Policy: domain.Policy{RetainAttestations: 4}}

	pruneStatements(context.Background(), d, inst)
	require.NoFileExists(t, notAStatement, "the statement that cannot be read was not removed first")
	require.FileExists(t, earliest)

	file(22)
	pruneStatements(context.Background(), d, inst)
	assert.NoFileExists(t, earliest, "the statement that started first was kept")
	assert.FileExists(t, waited, "a statement that started after one kept was removed")
}

// A statement that cannot be looked at, a link to nothing here, is ordered as
// one that cannot be read: first, and removed before any that can.
func TestThePruneRemovesFirstAStatementItCannotLookAt(t *testing.T) {
	d, file := pruneDir(t)
	oldest := file(0)
	file(1)
	dangling := filepath.Join(d.Paths.AttestationsDir(), "op_99.json")
	require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone.json"), dangling))
	pruneStatements(context.Background(), d, domain.Installation{Policy: domain.Policy{RetainAttestations: 2}})
	_, err := os.Lstat(dangling)
	assert.ErrorIs(t, err, os.ErrNotExist, "a statement it cannot look at was kept")
	assert.FileExists(t, oldest, "a statement that can be read was removed ahead of one that cannot")
}

// A name off a listing belongs to the statement it begins with: up to its first
// ".json" that ends it or is followed by a dot (RFC 0082 decision 22, as
// built). Any other name is neither a statement nor a companion.
func TestAListedNameSplitsAtItsStatement(t *testing.T) {
	for name, want := range map[string]string{
		"op_1.json":            "op_1.json",
		"op_1.json.minisig":    "op_1.json",
		"op_1.json.sigs":       "op_1.json",
		"op_1.jsonl.json":      "op_1.jsonl.json",
		"op_1.jsonl.json.sigs": "op_1.jsonl.json",
		"op_1.jsonl":           "",
		"op_1.minisig":         "",
		"op_1":                 "",
	} {
		got, ok := statementName(name)
		assert.Equal(t, want, got, name)
		assert.Equal(t, want != "", ok, name)
	}
}

// The prune deletes a statement's companions before its document, in both
// layouts, so an interrupted prune leaves an unsigned statement rather than a
// signature over nothing (RFC 0082 decision 10).
func TestAStatementIsRemovedCompanionsFirst(t *testing.T) {
	assert.Equal(t, []string{
		"attestations/d/i/op_1.json.minisig", "attestations/d/i/op_1.json.sigs",
		"attestations/op_1.json.minisig", "attestations/d/i/op_1.json", "attestations/op_1.json",
	}, removalOrder("op_1.json", []string{
		"attestations/op_1.json", "attestations/d/i/op_1.json", "attestations/op_1.json.minisig",
		"attestations/d/i/op_1.json.sigs", "attestations/d/i/op_1.json.minisig",
	}))
}
