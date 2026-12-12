package ops

import (
	"context"
	"os"
	"path"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

// A resumed operation files its statement again under its first id and start,
// so a remote prune may have chosen that statement's keys from a listing made
// before the new ones were pushed. These pin that a target never keeps a
// statement's signature without the statement however the writer and the
// prune interleave (#710, #727): the writer that gave up waiting for the lock,
// in either of #727's two cases, and the one that held it.

// raceRole tells the writer's calls to the store and the lock from the
// prune's.
type raceRole struct{}

func as(ctx context.Context, role string) context.Context {
	return context.WithValue(ctx, raceRole{}, role)
}

func roleOf(ctx context.Context) string {
	role, _ := ctx.Value(raceRole{}).(string)
	return role
}

// racingStore is a target's store with the test's hands in it: before a
// writer's put, after a listing, around a prune's delete request.
type racingStore struct {
	ports.ObjectStore
	beforePut     func(ctx context.Context, key string)
	afterPut      func(ctx context.Context, key string)
	afterListing  func(ctx context.Context)
	beforeRequest func(ctx context.Context, n int)
	afterRequest  func(ctx context.Context, n int)
	requests      *atomic.Int32
}

func (s racingStore) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	if s.beforePut != nil {
		s.beforePut(ctx, key)
	}
	err := s.ObjectStore.PutObject(ctx, ref, key, data)
	if s.afterPut != nil {
		s.afterPut(ctx, key)
	}
	return err
}

func (s racingStore) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	keys, err := s.ObjectStore.ObjectKeys(ctx, ref, prefix)
	if s.afterListing != nil {
		s.afterListing(ctx)
	}
	return keys, err
}

func (s racingStore) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	n := int(s.requests.Add(1))
	if s.beforeRequest != nil {
		s.beforeRequest(ctx, n)
	}
	removed, err := s.ObjectStore.DeleteObjects(ctx, ref, keys)
	if s.afterRequest != nil {
		s.afterRequest(ctx, n)
	}
	return removed, err
}

// impatientLocker gives up the writer's first wait for the attestations lock
// at once, as one that waited past attestationLockWait does, and says when
// the writer asks for it again.
type impatientLocker struct {
	ports.Locker
	gaveUp      *atomic.Bool
	askedAgain  chan struct{}
	askedAgain1 *sync.Once
}

func (l impatientLocker) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	if name == "attestations" && roleOf(ctx) == "writer" {
		if !l.gaveUp.Swap(true) {
			return nil, domain.Interrupted("gave up waiting for the %s lock", name)
		}
		l.askedAgain1.Do(func() { close(l.askedAgain) })
	}
	return l.Locker.Acquire(ctx, name, opts)
}

type writerRace struct {
	d      *Deps
	inst   domain.Installation
	store  *racingStore
	locker *impatientLocker
	// target is where the installation's statements are on the target.
	target string
	// oldest is the statement the writer files again.
	oldest domain.OperationRecord
	// pruning is closed when the writer's own prune lists the target, which
	// waits for asserted: what the prune under test left is looked at
	// before the writer's prune tidies anything up.
	pruning, asserted chan struct{}
}

func newWriterRace(t *testing.T) *writerRace {
	t.Helper()
	was := attestationLockWait
	attestationLockWait = 500 * time.Millisecond
	t.Cleanup(func() { attestationLockWait = was })

	root, offsite := t.TempDir(), t.TempDir()
	registry, err := target.NewRegistry(localdir.New())
	require.NoError(t, err)
	paths := domain.PathsUnder(root, "demo")
	r := &writerRace{
		store: &racingStore{ObjectStore: registry, requests: new(atomic.Int32)},
		locker: &impatientLocker{
			Locker: lock.New(filepath.Join(root, "locks")).WithPollInterval(5 * time.Millisecond),
			gaveUp: new(atomic.Bool), askedAgain: make(chan struct{}), askedAgain1: new(sync.Once),
		},
		pruning: make(chan struct{}), asserted: make(chan struct{}),
	}
	r.locker.gaveUp.Store(true)
	r.d = &Deps{
		Paths:   paths,
		Locker:  r.locker,
		Signer:  signer.New(paths.SigningKeyFile(), "demo"),
		Targets: registry,
		Objects: r.store,
	}
	r.inst = domain.Installation{
		Product: "demo", ID: "inst_01M942QNPMS0CDX1NHXW1BFXB3",
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "file://" + offsite, PrefixOnly: true}}},
	}
	r.target = filepath.Join(offsite, filepath.FromSlash(r.prefix(t)))

	// Three statements, pushed with no bound set, so none is pruned yet.
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		at := start.Add(time.Duration(i) * time.Hour)
		rec := domain.OperationRecord{
			ID: NewOperationID(at), Type: domain.OpTypeApply, Status: domain.StatusSucceeded,
			StartedAt: domain.NewTime(at), FinishedAt: domain.NewTime(at.Add(time.Minute)),
		}
		emitAttestation(context.Background(), r.d, rec, domain.AttestationInputs{Installation: r.inst})
		if i == 0 {
			r.oldest = rec
		}
	}
	require.Len(t, r.onTarget(t), 6, "the statements did not reach the target with their signatures")

	r.inst.Policy.RetainAttestationsRemote = 1
	var once sync.Once
	r.store.afterListing = func(ctx context.Context) {
		if roleOf(ctx) == "writer" {
			once.Do(func() { close(r.pruning) })
			<-r.asserted
		}
	}
	return r
}

func (r *writerRace) prefix(t *testing.T) string {
	t.Helper()
	prefix, err := domain.AttestationPrefix(r.inst.Product, r.inst.ID)
	require.NoError(t, err)
	return prefix
}

func (r *writerRace) onTarget(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(r.target)
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

// resume files the oldest statement again, as a resumed operation does, ending
// later, so its bytes differ from the ones on the target. Every statement
// succeeded, so the newest, which the target keeps besides its window, is
// another.
func (r *writerRace) resume(ctx context.Context) <-chan struct{} {
	rec := r.oldest
	rec.FinishedAt = domain.NewTime(rec.FinishedAt.Add(time.Hour))
	done := make(chan struct{})
	go func() {
		defer close(done)
		emitAttestation(as(ctx, "writer"), r.d, rec, domain.AttestationInputs{Installation: r.inst})
	}()
	return done
}

func (r *writerRace) prune() {
	pruneStatements(as(context.Background(), "prune"), r.d, r.inst)
}

// settle waits for the writer to reach its own prune, or to finish, and
// checks what the target holds of the statement it filed again: nothing, or
// the statement with its signature, as this machine holds them. Never a
// signature without its statement, which no reader can check against
// anything.
func (r *writerRace) settle(t *testing.T, writer <-chan struct{}) {
	t.Helper()
	select {
	case <-r.pruning:
	case <-writer:
	case <-time.After(10 * time.Second):
		t.Fatal("the writer never finished")
	}
	defer func() {
		close(r.asserted)
		<-writer
	}()

	name := r.oldest.ID + ".json"
	held := map[string]bool{}
	for _, key := range r.onTarget(t) {
		held[key] = true
	}
	for key := range held {
		if stmt, ok := statementName(key); ok && stmt != key {
			assert.True(t, held[stmt], "the target keeps %s without its statement", key)
		}
	}
	if !held[name] {
		return
	}
	for _, file := range []string{name, name + minisigExt} {
		local, err := os.ReadFile(filepath.Join(r.d.Paths.AttestationsDir(), file))
		require.NoError(t, err)
		remote, err := os.ReadFile(filepath.Join(r.target, file))
		require.NoError(t, err, "the target keeps the statement filed again without %s", file)
		assert.Equal(t, string(local), string(remote), "the target keeps another %s than this machine's", file)
	}
}

// wait is a bounded wait: where the fix makes a step impossible, the test
// moves on rather than hang.
func wait(c <-chan struct{}) {
	select {
	case <-c:
	case <-time.After(time.Second):
	}
}

func isStatementKey(key, name string) bool {
	return path.Base(key) == name
}

// #727's first case: the writer gives up waiting while a delete request holds
// the lock, and files during it.
func TestAWriterThatGaveUpDuringADeleteKeepsItsStatement(t *testing.T) {
	r := newWriterRace(t)
	r.locker.gaveUp.Store(false)
	var writer <-chan struct{}
	r.store.beforeRequest = func(ctx context.Context, n int) {
		// The second request removes statements, after the first removed
		// their signatures.
		if roleOf(ctx) == "prune" && n == 2 {
			writer = r.resume(ctx)
			wait(r.locker.askedAgain)
		}
	}
	r.prune()
	require.NotNil(t, writer, "the prune sent no second request")
	r.settle(t, writer)
}

// #727's second case: the writer gives up waiting on another holder, files
// before the prune takes the lock, and pushes between its requests.
func TestAWriterThatGaveUpOnAnotherHolderKeepsItsStatement(t *testing.T) {
	r := newWriterRace(t)
	r.locker.gaveUp.Store(false)
	release, err := r.locker.Locker.Acquire(context.Background(), "attestations", ports.LockOptions{})
	require.NoError(t, err)

	filed, pushNow, pushed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var filedOnce, pushedOnce sync.Once
	r.store.beforePut = func(ctx context.Context, key string) {
		if roleOf(ctx) == "writer" && isStatementKey(key, r.oldest.ID+".json") {
			filedOnce.Do(func() { close(filed) })
			wait(pushNow)
		}
	}
	r.store.afterPut = func(ctx context.Context, key string) {
		if roleOf(ctx) == "writer" && strings.HasSuffix(key, minisigExt) {
			pushedOnce.Do(func() { close(pushed) })
		}
	}
	r.store.afterRequest = func(ctx context.Context, n int) {
		if roleOf(ctx) == "prune" && n == 1 {
			close(pushNow)
			wait(pushed)
		}
	}

	writer := r.resume(context.Background())
	select {
	case <-filed:
	case <-r.locker.askedAgain:
	}
	require.NoError(t, release())
	r.prune()
	r.settle(t, writer)
}

// A writer that held the lock: it files under it, and the prune that takes the
// lock next reads the target before the writer's push lands.
func TestAWriterThatHeldTheLockKeepsItsStatement(t *testing.T) {
	r := newWriterRace(t)
	filed, pushNow, pushed := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var filedOnce, pushedOnce sync.Once
	r.store.beforePut = func(ctx context.Context, key string) {
		if roleOf(ctx) == "writer" && isStatementKey(key, r.oldest.ID+".json") {
			filedOnce.Do(func() { close(filed) })
			wait(pushNow)
		}
	}
	r.store.afterPut = func(ctx context.Context, key string) {
		if roleOf(ctx) == "writer" && strings.HasSuffix(key, minisigExt) {
			pushedOnce.Do(func() { close(pushed) })
		}
	}
	r.store.afterRequest = func(ctx context.Context, n int) {
		if roleOf(ctx) == "prune" && n == 1 {
			close(pushNow)
			wait(pushed)
		}
	}

	writer := r.resume(context.Background())
	<-filed
	r.prune()
	r.settle(t, writer)
}

// A statement the lock never frees for is on this machine and nowhere else:
// pushed without the lock, a prune could remove its keys mid-push.
func TestAStatementFiledWithoutTheLockIsNotPushedWithoutIt(t *testing.T) {
	r := newWriterRace(t)
	r.d.Locker = neverFreeLocker{}
	at := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	rec := domain.OperationRecord{
		ID: NewOperationID(at), Type: domain.OpTypeApply, Status: domain.StatusSucceeded,
		StartedAt: domain.NewTime(at), FinishedAt: domain.NewTime(at.Add(time.Minute)),
	}
	emitAttestation(context.Background(), r.d, rec, domain.AttestationInputs{Installation: r.inst})
	assert.FileExists(t, filepath.Join(r.d.Paths.AttestationsDir(), rec.ID+".json"), "the record was not written")
	assert.Len(t, r.onTarget(t), 6, "a statement filed without the lock was pushed without it")
}
