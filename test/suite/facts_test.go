package suite

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Facts going back to the authority (RFC 0057 P5): the release's task runs
// after an operation, its output is encrypted to the authority and signed by
// the machine, and `state facts` reads it only once it checks out.

const relayFacts = "public_key=RELAY-PUBLIC-HALF\naddress=relay.example\n"

// factsRig is an authority rig whose machine publishes facts: sync.recipient
// is set, and the release's facts task prints relayFacts.
type factsRig struct {
	*authorityRig
	identity string
}

func newFactsRig(t *testing.T) *factsRig {
	t.Helper()
	a := newAuthorityRig(t)
	identity := filepath.Join(t.TempDir(), "authority.age")
	recipient, err := sopsage.GenerateIdentity(identity)
	require.NoError(t, err)
	a.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: relayFacts}
	require.NoError(t, setSettings(t, a.h, map[string]string{"sync.recipient": recipient}))
	return &factsRig{authorityRig: a, identity: identity}
}

func (f *factsRig) facts(t *testing.T) (ops.StateFactsReport, error) {
	t.Helper()
	return ops.StateFacts(context.Background(), f.h.Deps, ops.StateFactsOptions{
		TargetOptions: ops.TargetOptions{URL: f.target}, Roster: f.roster,
		Product: f.inst.Product, InstallationID: f.inst.ID, Identity: f.identity,
	})
}

func (f *factsRig) publishRow(t *testing.T) domain.FleetRow {
	t.Helper()
	_, err := ops.FleetPublish(context.Background(), f.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	row, _ := publishedRow(t, f.offsite, f.inst)
	return row
}

// The task's output reaches the authority, through a row the roster's key
// verifies, and the facts kept on the machine are only ciphertext.
func TestAMachinesFactsReachTheAuthority(t *testing.T) {
	f := newFactsRig(t)
	state := f.state(t)
	require.NotNil(t, state.Facts, "setting sync.recipient made no facts")
	assert.Empty(t, state.Facts.Problem)
	assert.True(t, strings.HasPrefix(state.Facts.Digest, "sha256:"))

	kept, err := os.ReadFile(f.h.Paths.FactsFile(state.Facts.Digest))
	require.NoError(t, err)
	assert.NotContains(t, string(kept), "RELAY-PUBLIC-HALF", "the facts were kept in the clear")

	row := f.publishRow(t)
	assert.Equal(t, state.Facts.Digest, row.FactsDigest)
	report, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, relayFacts, report.Facts)
	assert.Equal(t, state.Facts.Digest, report.Digest)
	assert.Equal(t, row.PublishedAt, report.RowPublishedAt)
	assert.False(t, report.Stale)

	// A row put back from two days ago passes every check, and its age is
	// how it shows.
	f.h.Deps.Now = func() time.Time { return row.PublishedAt.Add(48 * time.Hour) }
	report, err = f.facts(t)
	require.NoError(t, err)
	assert.True(t, report.Stale, "a two-day-old row was not called stale")
}

// A run that fails keeps the previous facts, and the row says why with a
// class, never the task's output.
func TestAFailedFactsRunKeepsThePreviousFacts(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts.Digest

	for name, tc := range map[string]struct {
		result  ports.ExitResult
		problem string
	}{
		"exits non-zero":  {ports.ExitResult{ExitCode: 3, Stdout: "LEAKED-OUTPUT"}, "the facts task exited 3"},
		"prints too much": {ports.ExitResult{Stdout: strings.Repeat("x", domain.FactsLimit+1)}, "the facts task printed more than 64 KiB"},
	} {
		t.Run(name, func(t *testing.T) {
			f.h.Runtime.OneShotResults["app"] = tc.result
			_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
			require.NoError(t, err, "a failed facts run failed the operation before it")
			facts := f.state(t).Facts
			assert.Equal(t, before, facts.Digest, "the previous facts were replaced")
			assert.Equal(t, tc.problem, facts.Problem)

			row := f.publishRow(t)
			assert.Equal(t, before, row.FactsDigest)
			assert.Equal(t, facts.Problem, row.FactsProblem)
			_, body := publishedRow(t, f.offsite, f.inst)
			assert.NotContains(t, string(body), "LEAKED-OUTPUT")
			report, err := f.facts(t)
			require.NoError(t, err)
			assert.Equal(t, relayFacts, report.Facts)
		})
	}
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEW\n"}
	_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Empty(t, f.state(t).Facts.Problem, "a run that succeeded left the old problem")
	assert.NotEqual(t, before, f.state(t).Facts.Digest)
}

// Without sync.recipient nothing runs and nothing is published, and the facts
// run is not notified as an operation of its own.
func TestFactsNeedARecipientAndAreNotNotified(t *testing.T) {
	a := newAuthorityRig(t)
	a.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: relayFacts}
	_, err := ops.Apply(context.Background(), a.h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Nil(t, a.state(t).Facts)
	matches, err := filepath.Glob(a.h.Paths.FactsFilePattern())
	require.NoError(t, err)
	assert.Empty(t, matches)

	f := newFactsRig(t)
	f.notified.events = nil
	_, err = ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	var finished []domain.OperationType
	for _, ev := range f.notified.events {
		if ev.Kind == events.KindOperationFinished {
			finished = append(finished, ev.OpType)
		}
	}
	assert.Equal(t, []domain.OperationType{domain.OpTypeApply}, finished)
}

// Facts are used only when the machine's key signed them for this installation
// and they are the ones the newest verified row names (decision 28): an older
// pair put back, and facts a third party encrypted to the authority, are
// refused, and nothing is decrypted.
func TestStateFactsRefusesFactsTheRowDoesNotVouchFor(t *testing.T) {
	f := newFactsRig(t)
	f.publishRow(t)
	docKey, sigKey, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	docPath := filepath.Join(f.offsite, filepath.FromSlash(docKey))
	sigPath := filepath.Join(f.offsite, filepath.FromSlash(sigKey))
	oldDoc, err := os.ReadFile(docPath)
	require.NoError(t, err)
	oldSig, err := os.ReadFile(sigPath)
	require.NoError(t, err)

	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
	_, err = ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	f.publishRow(t)

	// An older pair, correctly signed, put back.
	require.NoError(t, os.WriteFile(docPath, oldDoc, 0o644))
	require.NoError(t, os.WriteFile(sigPath, oldSig, 0o644))
	_, err = f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not the ones its row names")

	// Facts anybody could encrypt to the authority, signed with a key
	// that is not the machine's: they are not the ones the row names,
	// which is checked first (#561).
	other := signer.New(filepath.Join(t.TempDir(), "other.key"), "other")
	_, err = other.EnsureKey(context.Background())
	require.NoError(t, err)
	recipient, err := sopsage.PublicKeyFromIdentityFile(f.identity)
	require.NoError(t, err)
	var forged strings.Builder
	require.NoError(t, agecrypt.Encrypt(&forged, strings.NewReader("public_key=ATTACKER\n"), []string{recipient}))
	sig, err := other.Sign(context.Background(), []byte(forged.String()),
		domain.FactsComment(f.inst.Product, f.inst.ID))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(docPath, []byte(forged.String()), 0o644))
	require.NoError(t, os.WriteFile(sigPath, sig.Encoded, 0o644))
	report, err := f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not the ones its row names")
	assert.Empty(t, report.Facts)

	// The row's own facts, signed with a key that is not the machine's:
	// the digest checks out, and the signature does not. Forced, as the
	// row already there names these facts, and within its hour a publish
	// does not send them again (#721).
	_, err = ops.FleetPublish(context.Background(), f.h.Deps, ops.FleetPublishOptions{Force: true})
	require.NoError(t, err)
	genuine, err := os.ReadFile(docPath)
	require.NoError(t, err)
	sig, err = other.Sign(context.Background(), genuine, domain.FactsComment(f.inst.Product, f.inst.ID))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(sigPath, sig.Encoded, 0o644))
	report, err = f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not signed by the key the roster lists")
	assert.Empty(t, report.Facts)

	// The row's own facts, signed by the machine's key with a comment
	// naming another installation: the digest and the key both check out,
	// and only the comment says these are not this installation's.
	elsewhere, err := f.h.Deps.Signer.Sign(context.Background(), genuine,
		domain.FactsComment(f.inst.Product, "inst_01OTHERINSTALLATION"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(sigPath, elsewhere.Encoded, 0o644))
	_, err = f.facts(t)
	require.Error(t, err, "facts signed for another installation were read as this one's")
	assert.Contains(t, err.Error(), "not signed by the key the roster lists")
}

// beforeGet is a target that runs hook before each object is read, so a test
// can land a write between a reader's requests, or fail the read with the
// error hook returns.
type beforeGet struct {
	ports.ObjectStore
	hook func(key string) error
}

func (s beforeGet) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if err := s.hook(key); err != nil {
		return nil, err
	}
	return s.ObjectStore.GetObject(ctx, ref, key)
}

// A machine that publishes while `state facts` reads tears the read: landing
// between the row and the pair, the pair is newer than the row; between the
// pair's two requests, the signature is older than the ciphertext. Neither is
// a forgery, and read again the pair is whole (#561).
func TestStateFactsReadsAPairTornByAPublishAsOne(t *testing.T) {
	for name, tc := range map[string]struct {
		before string // the read the publish lands before
		reads  []string
	}{
		"between the row and the pair": {
			before: "facts.age.minisig",
			reads:  []string{"publish", "facts.age.minisig", "facts.age"},
		},
		"between the pair's two requests": {
			before: "facts.age",
			reads:  []string{"facts.age.minisig", "publish", "facts.age"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFactsRig(t)
			f.publishRow(t)
			// A newer run's facts, kept on the machine and not yet
			// published.
			f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
			_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
			require.NoError(t, err)

			var reads []string
			f.h.Deps.Objects = beforeGet{ObjectStore: f.h.Deps.Objects, hook: func(key string) error {
				name := filepath.Base(key)
				if !strings.HasPrefix(name, "facts.age") {
					return nil
				}
				if name == tc.before && !slices.Contains(reads, "publish") {
					reads = append(reads, "publish")
					_, err := ops.FleetPublish(ctx, f.h.Deps, ops.FleetPublishOptions{})
					require.NoError(t, err)
				}
				reads = append(reads, name)
				return nil
			}}
			report, err := f.facts(t)
			require.GreaterOrEqual(t, len(reads), 3)
			require.Equal(t, tc.reads, reads[:3], "the publish did not land where this case says")
			require.NoError(t, err, "a pair torn by a publish was refused")
			assert.Equal(t, "public_key=NEWER\n", report.Facts)
		})
	}
}

// heldPuts is a target that keeps what is written to it, for a test to land
// each write where it chooses.
type heldPuts struct {
	ports.ObjectStore
	held *[]ports.ObjectChange
}

func (s heldPuts) PutObject(_ context.Context, _ ports.TargetRef, key string, data []byte) error {
	*s.held = append(*s.held, ports.ObjectChange{Key: key, Data: data})
	return nil
}

// The publish a reread waits for writes its row and then the row's signature,
// so the reread can find that row torn too: it is read again, not refused.
func TestStateFactsRereadsARowTornByThePublishItWaitsFor(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	f.publishRow(t)
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
	_, err := ops.Apply(ctx, f.h.Deps, ops.Options{})
	require.NoError(t, err)
	objects := f.h.Deps.Objects
	var held []ports.ObjectChange
	f.h.Deps.Objects = heldPuts{ObjectStore: objects, held: &held}
	_, err = ops.FleetPublish(ctx, f.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	var order []string
	for _, w := range held {
		order = append(order, filepath.Base(w.Key))
	}
	require.Equal(t, []string{"facts.age", "facts.age.minisig", domain.FleetFileName, domain.FleetFileName + ".minisig"}, order)
	land := func(w ports.ObjectChange) {
		require.NoError(t, os.WriteFile(filepath.Join(f.offsite, filepath.FromSlash(w.Key)), w.Data, 0o644))
	}

	// The facts land before the first read reaches them, the row before
	// the second read's row, and its signature before the third's.
	rowKey, err := domain.FleetKey(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	_, sigKey, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	rows, pairs := 0, 0
	f.h.Deps.Objects = beforeGet{ObjectStore: objects, hook: func(key string) error {
		switch key {
		case sigKey:
			if pairs++; pairs == 1 {
				land(held[0])
				land(held[1])
			}
		case rowKey:
			if rows++; rows == 2 {
				land(held[2])
			} else if rows == 3 {
				land(held[3])
			}
		}
		return nil
	}}
	var waits []time.Duration
	f.h.Deps.Sleep = func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}
	report, err := f.facts(t)
	require.GreaterOrEqual(t, rows, 2)
	require.Equal(t, rows-1, pairs, "the second read went past its row, so the row was not torn")
	require.NoError(t, err, "a row torn by the publish a reread waited for was refused")
	assert.Equal(t, 3, rows)
	assert.Equal(t, "public_key=NEWER\n", report.Facts)
	assert.Equal(t, []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}, waits)

	// A row that does not verify on the first read is refused at once: no
	// publish is known to be under way.
	other := signer.New(filepath.Join(t.TempDir(), "other.key"), "other")
	otherKey, err := other.EnsureKey(ctx)
	require.NoError(t, err)
	f.roster.Installations[0].PublicKey = otherKey.Line
	rows, waits = 0, nil
	_, err = f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not verify against the roster's key")
	assert.Equal(t, 1, rows, "a row that never verified was read again")
	assert.Empty(t, waits)
}

// A refusal that clears on the next read is not reported, and one that holds
// is reported as the last read found it, after three reads and 300ms of
// waiting (#561).
func TestStateFactsReportsOnlyWhatHoldsAcrossItsReads(t *testing.T) {
	const notTheOnes, notSigned = "not the ones its row names", "not signed by the key the roster lists"
	for name, tc := range map[string]struct {
		pairs []string // what each read finds; the last holds after it
		want  string
		reads int
	}{
		"a signature that fails once":           {[]string{"badSig", "genuine"}, "", 2},
		"out of step, then a failing signature": {[]string{"older", "badSig"}, notSigned, 3},
		"a failing signature, then out of step": {[]string{"badSig", "older"}, notTheOnes, 3},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			f := newFactsRig(t)
			f.publishRow(t)
			docKey, sigKey, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
			require.NoError(t, err)
			docPath := filepath.Join(f.offsite, filepath.FromSlash(docKey))
			sigPath := filepath.Join(f.offsite, filepath.FromSlash(sigKey))
			pair := func() [2][]byte {
				doc, err := os.ReadFile(docPath)
				require.NoError(t, err)
				sig, err := os.ReadFile(sigPath)
				require.NoError(t, err)
				return [2][]byte{doc, sig}
			}
			older := pair()
			f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
			_, err = ops.Apply(ctx, f.h.Deps, ops.Options{})
			require.NoError(t, err)
			f.publishRow(t)
			genuine := pair()
			elsewhere, err := f.h.Deps.Signer.Sign(ctx, genuine[0],
				domain.FactsComment(f.inst.Product, "inst_01OTHERINSTALLATION"))
			require.NoError(t, err)
			pairs := map[string][2][]byte{
				"genuine": genuine, "older": older, "badSig": {genuine[0], elsewhere.Encoded},
			}

			reads := 0
			f.h.Deps.Objects = beforeGet{ObjectStore: f.h.Deps.Objects, hook: func(key string) error {
				if key != sigKey {
					return nil
				}
				p := pairs[tc.pairs[min(reads, len(tc.pairs)-1)]]
				require.NoError(t, os.WriteFile(docPath, p[0], 0o644))
				require.NoError(t, os.WriteFile(sigPath, p[1], 0o644))
				reads++
				return nil
			}}
			var waits []time.Duration
			f.h.Deps.Sleep = func(_ context.Context, d time.Duration) error {
				waits = append(waits, d)
				return nil
			}
			report, err := f.facts(t)
			assert.Equal(t, tc.reads, reads)
			assert.Equal(t, []time.Duration{100 * time.Millisecond, 200 * time.Millisecond}[:tc.reads-1], waits)
			if tc.want == "" {
				require.NoError(t, err)
				assert.Equal(t, "public_key=NEWER\n", report.Facts)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, report.Facts)
		})
	}

	// A wait the caller cancels ends the reads with its error.
	f := newFactsRig(t)
	f.publishRow(t)
	docKey, _, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(f.offsite, filepath.FromSlash(docKey)), []byte("torn"), 0o644))
	f.h.Deps.Sleep = func(context.Context, time.Duration) error { return context.Canceled }
	_, err = f.facts(t)
	require.ErrorIs(t, err, context.Canceled)
}

// A row that names no facts, and facts that are not there, are refused at
// once: the publish writes the facts before the row that names them, so no
// reread can change either. A target that fails to answer is reported as it
// failed, not asked again: only a pair out of step with its row is.
func TestStateFactsRefusesAtOnceWhatNoRereadChanges(t *testing.T) {
	var waits []time.Duration
	sleep := func(_ context.Context, d time.Duration) error {
		waits = append(waits, d)
		return nil
	}

	a := newAuthorityRig(t)
	a.h.Deps.Sleep = sleep
	_, err := ops.StateFacts(context.Background(), a.h.Deps, ops.StateFactsOptions{
		TargetOptions: ops.TargetOptions{URL: a.target}, Roster: a.roster,
		Product: a.inst.Product, InstallationID: a.inst.ID, Identity: "unused",
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "names no facts")
	assert.Contains(t, domain.AsError(err).Hint, "sets no sync.recipient")

	f := newFactsRig(t)
	f.h.Deps.Sleep = sleep
	f.publishRow(t)
	_, sigKey, err := domain.FactsKeys(f.inst.Product, f.inst.ID)
	require.NoError(t, err)
	require.NoError(t, os.Remove(filepath.Join(f.offsite, filepath.FromSlash(sigKey))))
	_, err = f.facts(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no facts are published beside the row")

	f.publishRow(t)
	f.h.Deps.Objects = beforeGet{ObjectStore: f.h.Deps.Objects, hook: func(key string) error {
		if key == sigKey {
			return assert.AnError
		}
		return nil
	}}
	_, err = f.facts(t)
	require.ErrorIs(t, err, assert.AnError)
	assert.Empty(t, waits, "a refusal no reread can change was read again")
}

// No facts run follows an operation that failed: it changed nothing the facts
// describe.
func TestNoFactsRunFollowsAFailedOperation(t *testing.T) {
	f := newFactsRig(t)
	runs := len(f.h.Runtime.OneShots)
	f.h.Health.FailingWaits = 1
	_, err := ops.ConfigSet(context.Background(), f.h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"http_port": "9000"},
	})
	require.Error(t, err)
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran after a failed operation")
}

// Facts kept on the machine that are not the ones its record names are not
// vouched for: the row names no digest until the next run replaces them.
func TestARowVouchesOnlyForTheFactsItsRecordNames(t *testing.T) {
	f := newFactsRig(t)
	require.NoError(t, os.WriteFile(f.h.Paths.FactsFile(f.state(t).Facts.Digest), []byte("not these"), 0o600))
	assert.Empty(t, f.publishRow(t).FactsDigest)
}

// A facts run that finds another operation holding the lock does not wait for
// it, and records no problem: the next operation runs the task again.
func TestAFactsRunGivesWayToAHeldLock(t *testing.T) {
	f := newFactsRig(t)
	before := *f.state(t).Facts
	runs := len(f.h.Runtime.OneShots)
	// The configuration change takes the deployment lock first; the facts
	// task's is the second, after the setup above took it once.
	f.h.Locker.RefuseNth = map[string]int{"deployment": f.h.Locker.Acquired("deployment") + 2}
	_, err := ops.ConfigSet(context.Background(), f.h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"http_port": "9000"},
	})
	f.h.Locker.RefuseNth = nil
	require.NoError(t, err)
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran without the lock")
	assert.Equal(t, before, *f.state(t).Facts, "a facts run that could not take the lock recorded a problem")
}

// `init` starts nothing, so it runs no facts task, which could start the
// services the task needs: the first apply or start makes the facts.
func TestInitRunsNoFactsTask(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	src := filepath.Join(t.TempDir(), "bundle-1.2.0")
	copyBundle(t, testBundlePath(t), src)
	retargetManifest(t, src, h.Root)
	path := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), `min_manager_version: "0.0.0"`, `min_manager_version: "0.16.0"`, 1) +
		"\ntasks:\n  entry:\n    service: app\n    command: [relay-entry]\n\npublished:\n  task: entry\n"
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
	h.Deps.Signer = signer.New(h.Paths.SigningKeyFile(), "demo")

	recipient, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "authority.age"))
	require.NoError(t, err)
	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, ReleasePath: src, SyncRecipient: recipient,
	})
	require.NoError(t, err)
	assert.Empty(t, h.Runtime.OneShots, "init ran the facts task")
	assert.Nil(t, installation(t, h).Sync.Facts)
}

// Facts are published only to the recipient they were encrypted to: cleared,
// nothing is published; changed, the old facts are not offered to the new
// recipient, even when the next run fails.
func TestFactsGoOnlyToTheRecipientTheyWereMadeFor(t *testing.T) {
	f := newFactsRig(t)
	_, err := ops.SetSettings(context.Background(), f.h.Deps, ops.SetSettingsOptions{Unset: []string{"sync.recipient"}})
	require.NoError(t, err)
	assert.Empty(t, f.publishRow(t).FactsDigest, "facts were published after sync.recipient was cleared")

	f = newFactsRig(t)
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{ExitCode: 1}
	other, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "other.age"))
	require.NoError(t, err)
	require.NoError(t, setSettings(t, f.h, map[string]string{"sync.recipient": other}))
	assert.Empty(t, f.publishRow(t).FactsDigest, "facts made for the old recipient were offered to the new one")
}

// What a facts run made is recorded only if the recipient it encrypted to is
// still the one configured when it commits, and only one run commits at a
// time.
func TestAFactsRunCommitsOnlyWhatIsStillCurrent(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts.Digest
	base := f.h.Locker.Acquired("deployment")
	other, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "other.age"))
	require.NoError(t, err)
	// The change takes the lock, then the facts task, then the commit:
	// the recipient changes just before the commit.
	f.h.Locker.BeforeAcquire = func() {
		if f.h.Locker.Acquired("deployment") == base+2 {
			inst := installation(t, f.h)
			inst.Sync.Recipient = other
			require.NoError(t, f.h.Deps.State.SaveInstallation(context.Background(), inst))
		}
	}
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=FOR-THE-OLD-RECIPIENT\n"}
	_, err = ops.ConfigSet(context.Background(), f.h.Deps, ops.ConfigSetOptions{Set: map[string]string{"http_port": "9000"}})
	f.h.Locker.BeforeAcquire = nil
	require.NoError(t, err)
	if facts := f.state(t).Facts; facts != nil {
		assert.Equal(t, before, facts.Digest, "facts made for a recipient no longer configured were recorded")
	}

	// The same for a release replaced while the task ran.
	r := newFactsRig(t)
	beforeR := r.state(t).Facts.Digest
	baseR := r.h.Locker.Acquired("deployment")
	r.h.Locker.BeforeAcquire = func() {
		if r.h.Locker.Acquired("deployment") == baseR+2 {
			current, err := r.h.Deps.State.CurrentRelease(context.Background())
			require.NoError(t, err)
			current.Digest = "sha256:another-release"
			require.NoError(t, r.h.Deps.State.SetCurrentRelease(context.Background(), current))
		}
	}
	r.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=FOR-THE-OLD-RELEASE\n"}
	_, err = ops.ConfigSet(context.Background(), r.h.Deps, ops.ConfigSetOptions{Set: map[string]string{"http_port": "9000"}})
	r.h.Locker.BeforeAcquire = nil
	require.NoError(t, err)
	assert.Equal(t, beforeR, r.state(t).Facts.Digest, "facts made under a release no longer installed were recorded")

	// A refresh already under way holds the facts lock, and a second one
	// gives way to it.
	g := newFactsRig(t)
	beforeG := g.state(t).Facts.Digest
	g.h.Locker.RefuseNth = map[string]int{"facts": g.h.Locker.Acquired("facts") + 1}
	g.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=SECOND\n"}
	_, err = ops.Apply(context.Background(), g.h.Deps, ops.Options{})
	g.h.Locker.RefuseNth = nil
	require.NoError(t, err)
	assert.Equal(t, beforeG, g.state(t).Facts.Digest, "a facts run did not give way to one under way")
}

// The facts run is not what the row reports as the machine's last operation.
func TestTheFactsRunIsNotTheRowsLastOperation(t *testing.T) {
	f := newFactsRig(t)
	// Distinct times, so the journal's order is the order things ran.
	f.h.Deps.Now = steppingClock()
	_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	row := f.publishRow(t)
	require.NotNil(t, row.LastOperation)
	assert.Equal(t, string(domain.OpTypeApply), row.LastOperation.Kind)
}

// A target that refuses the facts gets no row naming them: the row it already
// has stays, consistent with the facts beside it, and the failure is named as
// the facts'.
func TestARowIsNotPublishedBesideFactsThatFailedToWrite(t *testing.T) {
	f := newFactsRig(t)
	objects := f.h.Deps.Objects
	f.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "facts.age"}
	result, err := ops.FleetPublish(context.Background(), f.h.Deps, ops.FleetPublishOptions{})
	f.h.Deps.Objects = objects
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	require.Len(t, report.Targets, 1)
	assert.False(t, report.Targets[0].Published, "a row naming facts that did not reach the target was published")
	assert.NotEmpty(t, report.Targets[0].FactsError)
	assert.Contains(t, result.Summary, "facts")
}

// saveFailing is a state store whose next installation save fails, once armed.
type saveFailing struct {
	ports.StateStore
	armed *bool
}

func (s saveFailing) SaveInstallation(ctx context.Context, inst domain.Installation) error {
	if *s.armed {
		*s.armed = false
		return assert.AnError
	}
	return s.StateStore.SaveInstallation(ctx, inst)
}

// The previous facts survive a run whose record cannot be saved: the new pair
// is kept beside the old one until the record naming it commits.
func TestThePreviousFactsSurviveARecordThatCannotBeSaved(t *testing.T) {
	f := newFactsRig(t)
	before := f.state(t).Facts.Digest
	armed := false
	store := f.h.Deps.State
	f.h.Deps.State = saveFailing{StateStore: store, armed: &armed}
	base := f.h.Locker.Acquired("deployment")
	// The change takes the lock, then the facts task, then the commit,
	// whose save is the one that fails.
	f.h.Locker.BeforeAcquire = func() {
		if f.h.Locker.Acquired("deployment") == base+2 {
			armed = true
		}
	}
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEVER-RECORDED\n"}
	_, err := ops.ConfigSet(context.Background(), f.h.Deps, ops.ConfigSetOptions{Set: map[string]string{"http_port": "9000"}})
	f.h.Locker.BeforeAcquire, f.h.Deps.State = nil, store
	require.NoError(t, err)

	assert.Equal(t, before, f.state(t).Facts.Digest)
	assert.Equal(t, before, f.publishRow(t).FactsDigest, "the previous facts were lost to a record that did not save")
	report, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, relayFacts, report.Facts)
}

// The row's last operation is found past any number of facts runs, such as
// those after settings that run no operation of their own.
func TestTheLastOperationIsFoundPastManyFactsRuns(t *testing.T) {
	f := newFactsRig(t)
	f.h.Deps.Now = steppingClock()
	for i := 0; i < 10; i++ {
		require.NoError(t, setSettings(t, f.h, map[string]string{"sync.interval": fmt.Sprintf("%dm", 20+i)}))
	}
	row := f.publishRow(t)
	require.NotNil(t, row.LastOperation, "ten facts runs hid the last operation")
	assert.NotEqual(t, string(domain.OpTypeTask), row.LastOperation.Kind)
}

// A target that takes the new ciphertext and refuses its signature holds facts
// the row does not vouch for: `state facts` refuses them rather than misread
// them, and the next publish writes both.
func TestHalfWrittenFactsAreRefusedUntilTheNextPublish(t *testing.T) {
	f := newFactsRig(t)
	f.publishRow(t)
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
	_, err := ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)

	objects := f.h.Deps.Objects
	f.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "facts.age.minisig"}
	_, err = ops.FleetPublish(context.Background(), f.h.Deps, ops.FleetPublishOptions{})
	f.h.Deps.Objects = objects
	require.NoError(t, err)
	report, err := f.facts(t)
	require.Error(t, err, "half-written facts were read")
	assert.Contains(t, err.Error(), "not the ones its row names", "a publish cut off part way read as a forgery")
	assert.Empty(t, report.Facts)

	f.publishRow(t)
	report, err = f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, "public_key=NEWER\n", report.Facts)
}

// A machine joins at `init` with the sync settings (RFC 0057 §6, `init
// --sync-*`): its row reaches the authority, `state ls` lists it as not yet in
// the roster, and once the roster names it its facts are read, and a document
// built from them reaches another installation and applies there.
func TestAMachineJoinedAtInitIsReadAndItsFactsReachAnother(t *testing.T) {
	ctx := context.Background()
	f := newFactsRig(t)
	recipient := installation(t, f.h).Sync.Recipient

	h := newHarnessFor(t, "relay")
	h.setHookEnv()
	machine, err := sopsage.GenerateIdentity(h.Paths.AgeIdentityFile())
	require.NoError(t, err)
	h.Secrets.SetMachineRecipient(machine)
	h.Secrets.Seed(map[string]string{"db_password": "a-relay-password", "session_key": "a-relay-session-key"})
	h.Deps.Signer = signer.New(h.Paths.SigningKeyFile(), "relay")
	h.Deps.Targets, h.Deps.Objects = f.h.Deps.Targets, f.h.Deps.Objects
	path := filepath.Join(h.Release.Root, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), `min_manager_version: "0.0.0"`, `min_manager_version: "0.16.0"`, 1) +
		"\ntasks:\n  entry:\n    service: app\n    command: [relay-entry]\n\npublished:\n  task: entry\n"
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))

	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{
		Product: "relay", NoRecoveryKey: true, ReleasePath: h.Release.Root,
		SyncTarget: f.target, SyncAuthority: f.key, SyncRecipient: recipient,
	})
	require.NoError(t, err)
	joined := installation(t, h)
	joined.Backup.Targets = []domain.BackupTargetConfig{{URL: f.target}}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, joined))
	require.NoError(t, setSettings(t, h, map[string]string{"sync.enabled": "true"}))
	h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "address=joined.example\n"}
	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	_, err = ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	joined = installation(t, h)

	list, err := ops.StateList(ctx, f.h.Deps, ops.StateListOptions{
		TargetOptions: ops.TargetOptions{URL: f.target}, Roster: f.roster,
	})
	require.NoError(t, err)
	var listed *ops.StateRow
	for i := range list.Rows {
		if list.Rows[i].Product == "relay" {
			listed = &list.Rows[i]
		}
	}
	require.NotNil(t, listed, "state ls does not list the machine that joined")
	assert.Equal(t, joined.ID, listed.InstallationID)
	assert.False(t, listed.Expected, "a machine the roster does not name was listed as expected")

	f.roster.Installations = append(f.roster.Installations, domain.FleetRosterEntry{
		Product: joined.Product, ID: joined.ID, PublicKey: joined.Signing.PublicKey,
	})
	report, err := ops.StateFacts(ctx, f.h.Deps, ops.StateFactsOptions{
		TargetOptions: ops.TargetOptions{URL: f.target}, Roster: f.roster,
		Product: joined.Product, InstallationID: joined.ID, Identity: f.identity,
	})
	require.NoError(t, err)
	require.Equal(t, "address=joined.example\n", report.Facts)

	address := strings.TrimSpace(strings.TrimPrefix(report.Facts, "address="))
	_, err = f.statePublish(t, f.publishOpts("settings:\n  installation.domains: "+address+"\n"))
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, f.syncOK(t).Result)
	assert.Equal(t, []string{"joined.example"}, installation(t, f.h).Domains)
}

// refreshing has the installed release ask for its facts before every
// `fleet publish` (#353).
func (f *factsRig) refreshing(t *testing.T) {
	t.Helper()
	patchManifest(t, f.h.Release.Root, `min_manager_version: "0.16.0"`, `min_manager_version: "0.17.0"`)
	patchManifest(t, f.h.Release.Root, "\npublished:\n  task: entry\n", "\npublished:\n  task: entry\n  refresh: publish\n")
	f.reload(t)
}

// refreshingEvery is refreshing, bounded by refresh_every.
func (f *factsRig) refreshingEvery(t *testing.T, every string) {
	t.Helper()
	f.refreshing(t)
	patchManifest(t, f.h.Release.Root, `min_manager_version: "0.17.0"`, `min_manager_version: "0.24.0"`)
	patchManifest(t, f.h.Release.Root, "  refresh: publish\n", "  refresh: publish\n  refresh_every: "+every+"\n")
	f.reload(t)
}

// reload makes the release patched in place the installed one again: the
// record names it by digest, and a patch moves that.
func (f *factsRig) reload(t *testing.T) {
	t.Helper()
	rel, err := release.Load(f.h.Release.Root)
	require.NoError(t, err)
	current, err := f.h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	current.Digest = rel.Digest
	require.NoError(t, f.h.Deps.State.SetCurrentRelease(context.Background(), current))
	f.h.Release = rel
}

func (f *factsRig) publishRefreshing(t *testing.T) {
	t.Helper()
	_, err := ops.FleetPublish(context.Background(), f.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
}

// A release that asks for it has its facts task run before every fleet
// publish, so facts that change while the installation does not, such as a
// canary's verdict on its relay, reach the authority. Output that has not
// changed keeps the facts it has, so the row's digest moves only with them.
func TestAReleaseCanAskForItsFactsBeforeEveryPublish(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	before := f.state(t).Facts.Digest

	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "relay=down\n"}
	f.publishRefreshing(t)
	after := f.state(t).Facts.Digest
	assert.NotEqual(t, before, after, "the facts were not refreshed before the publish")
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, after, row.FactsDigest, "the row named facts other than the ones refreshed for it")
	report, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, "relay=down\n", report.Facts)

	runs := len(f.h.Runtime.OneShots)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs+1, "the task did not run before the second publish")
	assert.Equal(t, after, f.state(t).Facts.Digest, "unchanged facts were sealed and published again")
}

// A release that bounds its refreshes has the task run before a publish only
// once the facts the machine keeps are older than the bound, counted from the
// last run that printed them, changed or not. Every row between carries the
// facts kept, so a row a minute costs no task operation a minute (#647). Facts
// a run failed to replace are older than any bound, so the next publish runs
// the task again, inside the bound too.
func TestAReleaseCanBoundHowOftenItsFactsRefreshBeforeAPublish(t *testing.T) {
	f := newFactsRig(t)
	f.refreshingEvery(t, "1h")
	kept := f.state(t).Facts
	require.False(t, kept.Checked.IsZero(), "the run that made the facts did not say when")
	at := func(d time.Duration) { f.h.Deps.Now = func() time.Time { return kept.Checked.Add(d) } }
	runs := len(f.h.Runtime.OneShots)

	at(59 * time.Minute)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs, "facts younger than the bound were refreshed")
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, kept.Digest, row.FactsDigest, "the row did not carry the facts kept")

	at(61 * time.Minute)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs+1, "facts older than the bound were not refreshed")
	checked := f.state(t).Facts
	assert.Equal(t, kept.Digest, checked.Digest, "unchanged facts were sealed again")
	assert.WithinDuration(t, kept.Checked.Add(61*time.Minute), checked.Checked.Time, time.Second,
		"a run that found the facts unchanged did not count as one")
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs+1, "facts the publish before checked were refreshed again")

	// A run after an operation, inside the bound, that failed.
	ctx := context.Background()
	inst, err := f.h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Sync.Facts.Problem = "the facts task exited 1"
	require.NoError(t, f.h.Deps.State.SaveInstallation(ctx, inst))
	at(90 * time.Minute)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs+2, "facts a run failed to replace inside the bound were not tried again")
	assert.Empty(t, f.state(t).Facts.Problem)

	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{ExitCode: 1}
	at(151 * time.Minute)
	f.publishRefreshing(t)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs+4, "facts a run failed to replace were not tried again")
	row, _ = publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, kept.Digest, row.FactsDigest, "the row did not keep the facts the failed run left")
	assert.Equal(t, "the facts task exited 1", row.FactsProblem)
}

// An operation left unfinished holds back the facts task a publish runs first,
// as it holds back every operation, and the row tells the authority so, as a
// class: the machine needs a person, which its stale facts alone do not say
// (#574).
func TestAnUnfinishedOperationIsTheRowsFactsProblem(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	before := f.state(t).Facts.Digest
	require.NoError(t, f.h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: "op_stuck", Type: domain.OpTypeUpdate,
		Status: domain.StatusRunning, StartedAt: domain.NewTime(f.h.Deps.Now()),
	}))
	runs := len(f.h.Runtime.OneShots)

	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran over an unfinished operation")
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, before, row.FactsDigest, "the previous facts were not kept")
	assert.Equal(t, "an unfinished operation held the facts task back", row.FactsProblem)
}

// An operation still running, whose process holds the lock, is not stuck. The
// gate holds the facts task back, and what it would record waits for the lock,
// which a publish does not wait for, so the row is published with nothing
// recorded against its facts.
func TestARunningOperationIsNotTheRowsFactsProblem(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	ctx := context.Background()
	before := f.state(t).Facts
	require.NoError(t, f.h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion: domain.OperationSchemaVersion, ID: "op_live", Type: domain.OpTypeApply,
		Status: domain.StatusRunning, StartedAt: domain.NewTime(f.h.Deps.Now()),
	}))
	release, err := f.h.Deps.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{PID: os.Getpid(), OperationID: "op_live", Type: string(domain.OpTypeApply)},
	})
	require.NoError(t, err)
	defer func() { _ = release() }()
	runs := len(f.h.Runtime.OneShots)

	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran over an operation in flight")
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, before.Digest, row.FactsDigest)
	assert.Equal(t, before.Problem, row.FactsProblem, "an operation in flight was published as one that is stuck")
}

// Unasked, a publish runs no facts task: not for a release without the field,
// and not for a sync's publish, which follows an operation that ran it once.
func TestAPublishRefreshesNoFactsUnasked(t *testing.T) {
	f := newFactsRig(t)
	runs := len(f.h.Runtime.OneShots)
	f.publishRefreshing(t)
	assert.Len(t, f.h.Runtime.OneShots, runs, "a release that did not ask had its facts task run")

	f.refreshing(t)
	f.publish(t, 50, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, f.syncOK(t).Result)
	assert.Len(t, f.h.Runtime.OneShots, runs+1, "a sync ran the facts task again for its own publish")
}

// A refresh that finds the deployment lock held gives way, as a run after an
// operation does (RFC 0057 decision 56), and the row is published anyway.
func TestARefreshBeforeAPublishGivesWayToAHeldLock(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	before := *f.state(t).Facts
	runs := len(f.h.Runtime.OneShots)
	f.h.Locker.RefuseNth = map[string]int{"deployment": f.h.Locker.Acquired("deployment") + 1}
	f.publishRefreshing(t)
	f.h.Locker.RefuseNth = nil
	assert.Len(t, f.h.Runtime.OneShots, runs, "the facts task ran without the lock")
	assert.Equal(t, before, *f.state(t).Facts)
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, before.Digest, row.FactsDigest)
}

// A kept pair is reused only when it is still the one its record names: one
// whose ciphertext was damaged is replaced, though the output is the same.
func TestDamagedFactsAreReplacedThoughTheOutputIsTheSame(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	digest := f.state(t).Facts.Digest
	path := f.h.Paths.FactsFile(digest)
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	var pair map[string]any
	require.NoError(t, json.Unmarshal(raw, &pair))
	pair["ciphertext"] = []byte("damaged")
	raw, err = json.Marshal(pair)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, raw, 0o600))

	f.publishRefreshing(t)
	assert.NotEqual(t, digest, f.state(t).Facts.Digest, "damaged facts were kept")
	row, _ := publishedRow(t, f.offsite, f.inst)
	assert.Equal(t, f.state(t).Facts.Digest, row.FactsDigest, "the row named no facts")
}

// Facts signed by a key the machine no longer signs with are signed again,
// though the output is the same: the row names the key that signs now.
func TestFactsAreSignedAgainAfterTheKeyRotates(t *testing.T) {
	f := newFactsRig(t)
	digest := f.state(t).Facts.Digest
	_, err := ops.RotateSigningKey(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	_, err = ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.NotEqual(t, digest, f.state(t).Facts.Digest, "facts signed by the retired key were kept")
}

// The refresh before a publish runs the task with a timeout that leaves the
// publish time inside the fleet unit's own, and records without waiting for a
// lock another operation holds: the row goes out with the facts it has.
func TestARefreshBeforeAPublishFitsInsideThePublish(t *testing.T) {
	f := newFactsRig(t)
	f.refreshing(t)
	f.publishRefreshing(t)
	last := f.h.Runtime.OneShots[len(f.h.Runtime.OneShots)-1]
	assert.LessOrEqual(t, last.Timeout, 3*time.Minute, "the facts task may outlast the fleet unit")
	assert.False(t, f.h.Locker.Waited("deployment"), "the record before a publish waits for another operation")

	before := *f.state(t).Facts
	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "relay=down\n"}
	// The task's own lock is the first; the record's is the second.
	f.h.Locker.RefuseNth = map[string]int{"deployment": f.h.Locker.Acquired("deployment") + 2}
	f.publishRefreshing(t)
	f.h.Locker.RefuseNth = nil
	assert.Equal(t, before, *f.state(t).Facts, "facts were recorded under a lock another operation held")
}

// Facts sit beside the row under fleet/, and `fleet ls` reads the row and
// its signature there, so the facts pair is the machine's own and is not a
// row that could not be read: listed as one, it made every fleet that
// publishes facts report a problem and exit non-zero.
func TestFleetListDoesNotReadAMachinesFactsAsARow(t *testing.T) {
	f := newFactsRig(t)
	f.publishRow(t)

	report, err := ops.FleetList(context.Background(), f.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: f.target}, Roster: f.roster,
	})
	require.NoError(t, err)
	require.NotEmpty(t, report.Rows)
	for _, row := range report.Rows {
		assert.Empty(t, row.Problem, "%s was reported as a problem", row.Key)
	}
}

// putCounting counts the objects put whose key ends in one of the suffixes,
// and can refuse every read, as a write-only credential does.
type putCounting struct {
	ports.ObjectStore
	suffixes []string
	puts     *int
	noReads  bool
}

func (p putCounting) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	for _, s := range p.suffixes {
		if strings.HasSuffix(key, s) {
			*p.puts++
		}
	}
	return p.ObjectStore.PutObject(ctx, ref, key, data)
}

func (p putCounting) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if p.noReads {
		return nil, assert.AnError
	}
	return p.ObjectStore.GetObject(ctx, ref, key)
}

// Facts the row on the target already names are not sent again within the same
// hour (#721): the next publish of the hour, a forced one, one whose read of
// the row failed and one with new facts each send them.
func TestUnchangedFactsAreSentOncePerHour(t *testing.T) {
	f := newFactsRig(t)
	// Schema 9, so the facts carry their set too.
	f.h.Deps.Checker = mldsa.NewChecker(signer.NewChecker())
	f.roster = pqRoster(f.inst, withPQKey(t, f.h))
	authorityStates(t, f.h, f.key, domain.FleetSetsSchema)
	at := time.Date(2026, 12, 12, 10, 5, 0, 0, time.UTC)
	f.h.Deps.Now = func() time.Time { return at }
	puts := 0
	objects := f.h.Deps.Objects
	factsFiles := []string{"facts.age", "facts.age" + ports.SignaturesExt, "facts.age.minisig"}
	f.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: factsFiles, puts: &puts}
	t.Cleanup(func() { f.h.Deps.Objects = objects })
	publish := func(opts ops.FleetPublishOptions) int {
		t.Helper()
		puts = 0
		result, err := ops.FleetPublish(context.Background(), f.h.Deps, opts)
		require.NoError(t, err)
		report, ok := result.Data.(ops.FleetPublishReport)
		require.True(t, ok)
		require.Len(t, report.Targets, 1)
		require.True(t, report.Targets[0].Published, "the row was not published")
		return puts
	}

	assert.Equal(t, len(factsFiles), publish(ops.FleetPublishOptions{}), "the first publish did not send the facts and their signatures")
	at = at.Add(time.Minute)
	assert.Zero(t, publish(ops.FleetPublishOptions{}), "facts the row on the target names were sent again")
	report, err := f.facts(t)
	require.NoError(t, err)
	assert.Equal(t, relayFacts, report.Facts, "the facts beside a row that did not resend them are not its")

	at = at.Add(time.Minute)
	assert.Equal(t, len(factsFiles), publish(ops.FleetPublishOptions{Force: true}), "a forced publish did not send the facts")

	at = at.Add(time.Minute)
	f.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: factsFiles, puts: &puts, noReads: true}
	assert.Equal(t, len(factsFiles), publish(ops.FleetPublishOptions{}), "a publish that could not read the row did not send the facts")
	f.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: factsFiles, puts: &puts}

	at = time.Date(2026, 12, 12, 11, 0, 0, 0, time.UTC)
	assert.Equal(t, len(factsFiles), publish(ops.FleetPublishOptions{}), "the first publish of the next hour did not send the facts")
	at = at.Add(time.Minute)
	assert.Zero(t, publish(ops.FleetPublishOptions{}))

	f.h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "public_key=NEWER\n"}
	_, err = ops.Apply(context.Background(), f.h.Deps, ops.Options{})
	require.NoError(t, err)
	at = at.Add(time.Minute)
	assert.Equal(t, len(factsFiles), publish(ops.FleetPublishOptions{}), "new facts were not sent")
}

// Removing an installation removes its fleet row and facts, with their
// signatures, from the targets it published them to (#726): a rebuilt machine
// gets a new id, so nothing would replace them, and every `fleet ls` would read
// them again.
func TestRemovingAnInstallationRemovesItsRowAndFacts(t *testing.T) {
	f := newFactsRig(t)
	withPQKey(t, f.h)
	authorityStates(t, f.h, f.key, domain.FleetSetsSchema)
	f.publishRow(t)
	dir := filepath.Join(f.offsite, "fleet", f.inst.Product, f.inst.ID)
	names := []string{"status.json", "status.json.sigs", "status.json.minisig", "facts.age", "facts.age.sigs", "facts.age.minisig"}
	for _, name := range names {
		require.FileExists(t, filepath.Join(dir, name))
	}
	// A schema 10 row's identity object, beside it (#734).
	require.NoError(t, os.WriteFile(filepath.Join(dir, domain.IdentityFileName), []byte("{}\n"), 0o644))
	names = append(names, domain.IdentityFileName)

	_, err := ops.Remove(context.Background(), f.h.Deps, ops.RemoveOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: f.inst.ID,
	})
	require.NoError(t, err)
	for _, name := range names {
		assert.NoFileExists(t, filepath.Join(dir, name), "the removal left %s on the target", name)
	}
}

// refusingRow deletes as a store with batch deletes may: the keys of one call
// in any order, here every key but a refused row.
type refusingRow struct{ ports.ObjectStore }

func (r refusingRow) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	var refused error
	for _, key := range keys {
		if strings.HasSuffix(key, "/"+domain.FleetFileName) {
			refused = assert.AnError
			continue
		}
		if err := r.DeleteObject(ctx, ref, key); err != nil {
			return 0, err
		}
	}
	return 0, refused
}

// A target that refuses to delete the row keeps it whole, signatures and facts
// with it (#726): keys of one delete go in no order, and a row whose
// signature went first would read as a finding (RFC 0026 A11).
func TestARowATargetWillNotDeleteKeepsItsSignatures(t *testing.T) {
	f := newFactsRig(t)
	f.publishRow(t)
	f.h.Deps.Objects = refusingRow{f.h.Deps.Objects}

	_, err := ops.Remove(context.Background(), f.h.Deps, ops.RemoveOptions{
		Options: ops.Options{Force: true}, ConfirmedInstallationID: f.inst.ID,
	})
	require.NoError(t, err)
	dir := filepath.Join(f.offsite, "fleet", f.inst.Product, f.inst.ID)
	for _, name := range []string{"status.json", "status.json.minisig", "facts.age", "facts.age.minisig"} {
		assert.FileExists(t, filepath.Join(dir, name), "a row the target kept lost %s", name)
	}
}
