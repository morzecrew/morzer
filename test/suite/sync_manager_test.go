package suite

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	gominisign "github.com/jedisct1/go-minisign"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/domain"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// managerRig is a machine on morzer 0.31.0 that follows an authority and lets
// its document update morzer; 0.32.0 is published, and proves itself.
type managerRig struct {
	*syncRig
	sk     gominisign.PrivateKey
	feed   *fakeManagerFeed
	binary string
}

const named32 = "manager:\n  min_version: 0.32.0\nparameters:\n  log_level: debug\n"

// provingScript is a stand-in manager that answers its proof with answer.
func provingScript(reports, answer string) []byte {
	return []byte("#!/bin/sh\nif [ \"$1\" = manager-proof ]; then\n" + answer + "\nexit 0\nfi\n" +
		strings.TrimPrefix(string(managerScript(reports)), "#!/bin/sh\n"))
}

// proofOf answers for each installation given as "product result message", with
// a field this morzer does not know.
func proofOf(entries ...string) string {
	var items []string
	for _, e := range entries {
		f := strings.SplitN(e+"  ", " ", 3)
		items = append(items, fmt.Sprintf(`{"product":"%s","result":"%s","message":"%s","later":[1]}`, f[0], f[1], strings.TrimSpace(f[2])))
	}
	return `echo '{"data":{"installations":[` + strings.Join(items, ",") + `]}}'`
}

func newManagerRig(t *testing.T) *managerRig {
	t.Helper()
	return managerRigOn(t, newProofRig(t))
}

func managerRigOn(t *testing.T, sync *syncRig) *managerRig {
	t.Helper()
	sk, key := minisignKeypair(t)
	r := &managerRig{syncRig: sync, sk: sk, binary: filepath.Join(t.TempDir(), "bin", "morzer")}
	require.NoError(t, os.MkdirAll(filepath.Dir(r.binary), 0o755))
	require.NoError(t, os.WriteFile(r.binary, managerScript("0.31.0"), 0o755)) // an executable stand-in
	d := r.h.Deps
	r.feed = &fakeManagerFeed{newest: "0.33.0"}
	r.release(t, proofOf("demo ok"))
	d.ManagerFeed, d.ManagerUnpacker = r.feed, signed.ForKey(key, infraexec.New())
	d.ManagerPath, d.ManagerVersion = r.binary, domain.MustParseVersion("0.31.0")
	d.LockerFor = func(p domain.Paths) ports.Locker { return lock.New(p.LockDir()) }
	d.Locker = d.LockerFor(d.Paths)
	d.StateFor = func(p domain.Paths) ports.StateStore { return state.New(p) }
	r.change(t, func(i *domain.Installation) { i.Sync.AllowManager = domain.AllowManagerOn })
	return r
}

// release publishes 0.32.0 with the proof given.
func (r *managerRig) release(t *testing.T, proof string) {
	t.Helper()
	r.feed.dir = publishManagerBinary(t, r.sk, "0.32.0", provingScript("0.32.0", proof))
}

func (r *managerRig) change(t *testing.T, change func(*domain.Installation)) {
	t.Helper()
	inst := installation(t, r.h)
	change(&inst)
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
}

func (r *managerRig) reports(t *testing.T) string {
	t.Helper()
	v, err := r.h.Deps.ManagerUnpacker.Version(context.Background(), r.binary)
	require.NoError(t, err)
	return v.String()
}

// restarted is the next process, which runs the binary now at the path.
func (r *managerRig) restarted(t *testing.T) {
	t.Helper()
	r.h.Deps.ManagerVersion = domain.MustParseVersion(r.reports(t))
}

func (r *managerRig) logLevel(t *testing.T) any {
	t.Helper()
	return installation(t, r.h).Parameters["log_level"]
}

// addOther puts a second installation on the machine, which does not sync.
func (r *managerRig) addOther(t *testing.T, allow string) domain.Paths {
	t.Helper()
	paths := r.h.Paths.For("other")
	for _, dir := range paths.ManagedDirs() {
		require.NoError(t, os.MkdirAll(dir.Path, os.FileMode(dir.Mode)))
	}
	require.NoError(t, os.WriteFile(paths.InstallationFile(), nil, 0o600))
	inst := installation(t, r.h)
	inst.Product, inst.ID = "other", "inst_other"
	inst.Sync = domain.SyncConfig{AllowManager: allow}
	require.NoError(t, state.New(paths).SaveInstallation(context.Background(), inst))
	return paths
}

// duringProof runs change while the new binary proves itself.
type duringProof struct {
	ports.ManagerUnpacker
	change func()
}

func (u duringProof) Prove(ctx context.Context, path, root string) ([]ports.InstallationProof, error) {
	u.change()
	return u.ManagerUnpacker.Prove(ctx, path, root)
}

// A document naming a newer morzer updates it and applies nothing; the next
// sync, on the new morzer, applies the whole document (spec 0089 rows 5, 6
// and 9). It installs exactly the version named, not the newest.
func TestADocumentUpdatesMorzerBeforeAnythingElse(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)

	report := r.syncOK(t)
	assert.Equal(t, domain.SyncManagerFirst, report.Result)
	assert.Equal(t, "updated morzer to 0.32.0; the next sync applies desired-state document 10", report.Summary())
	assert.Equal(t, "0.32.0", r.reports(t))
	assert.Zero(t, r.feed.asked, "a named version asked what the newest is")
	assert.NotEqual(t, "debug", r.logLevel(t), "the morzer that was replaced applied the document")
	s := r.state(t)
	assert.Nil(t, s.Applied, "the document's serial was recorded")
	require.NotNil(t, s.Manager)
	assert.Equal(t, domain.ManagerUpdated, s.Manager.State)
	assert.EqualValues(t, 10, s.Manager.Serial)
	recs, err := r.h.Deps.State.Operations(context.Background(), ports.Filter{Type: domain.OpTypeManagerUpdate})
	require.NoError(t, err)
	assert.Len(t, recs, 1)

	r.restarted(t)
	report = r.syncOK(t)
	assert.Equal(t, domain.SyncOK, report.Result)
	assert.Equal(t, "debug", r.logLevel(t))
	s = r.state(t)
	assert.EqualValues(t, 10, s.Applied.Serial)
	assert.Equal(t, domain.ManagerInstalled, s.Manager.State)

	// A document that names none leaves none recorded.
	r.publish(t, 11, "parameters:\n  log_level: info\n")
	r.syncOK(t)
	assert.Nil(t, r.state(t).Manager)
}

// A morzer at min_version or newer has nothing to do, whatever the switch
// says (row 5).
func TestAMorzerNewEnoughHasNothingToDo(t *testing.T) {
	for _, running := range []string{"0.32.0", "0.40.0", "0.32.1-5-gabc1234"} {
		r := newManagerRig(t)
		r.change(t, func(i *domain.Installation) { i.Sync.AllowManager = "" })
		r.h.Deps.ManagerVersion = domain.MustParseVersion(running)
		r.publish(t, 10, named32)
		assert.Equal(t, domain.SyncOK, r.syncOK(t).Result, running)
		assert.Equal(t, domain.ManagerInstalled, r.state(t).Manager.State, running)
		assert.Equal(t, "0.31.0", r.reports(t), running)
	}
}

// Each refusal names its class, leaves the binary alone and refuses the
// section alone: the rest applies on the running morzer (row 8).
func TestEachRefusalOfAMorzerLeavesItAndAppliesTheRest(t *testing.T) {
	for name, tc := range map[string]struct {
		given       func(t *testing.T, r *managerRig)
		class, says string
	}{
		"the switch off": {
			given: func(t *testing.T, r *managerRig) {
				r.change(t, func(i *domain.Installation) { i.Sync.AllowManager = "" })
			},
			class: domain.ManagerNotAllowed, says: "not on for demo",
		},
		"another installation's switch off": {
			given: func(t *testing.T, r *managerRig) { r.addOther(t, "") },
			class: domain.ManagerNotAllowed, says: "not on for other",
		},
		"another installation that cannot be read": {
			given: func(t *testing.T, r *managerRig) {
				paths := r.addOther(t, domain.AllowManagerOn)
				require.NoError(t, os.WriteFile(filepath.Join(paths.VarDir, "manager", "installation.json"), []byte("{"), 0o600))
			},
			class: domain.ManagerNotAllowed, says: "other, which cannot be read",
		},
		"another installation this user cannot look for": {
			given: func(t *testing.T, r *managerRig) {
				if os.Geteuid() == 0 {
					t.Skip("root reads anything")
				}
				dir := r.addOther(t, domain.AllowManagerOn).EtcDir
				require.NoError(t, os.Chmod(dir, 0))
				t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
			},
			class: domain.ManagerNotAllowed, says: "other, which cannot be read",
		},
		"a dev build": {
			given: func(_ *testing.T, r *managerRig) { r.h.Deps.ManagerVersion = domain.MustParseVersion("0.0.0") },
			class: domain.ManagerDevBuild,
		},
		"a build after the release named": {
			given: func(_ *testing.T, r *managerRig) {
				r.h.Deps.ManagerVersion = domain.MustParseVersion("0.32.0-5-gabc1234")
			},
			class: domain.ManagerDevBuild,
		},
		"not published": {
			given: func(_ *testing.T, r *managerRig) {
				r.feed.err = domain.ValidationError(ports.ErrManagerNotPublished, "no such release")
			},
			class: domain.ManagerNotPublished, says: "no such release",
		},
		"another key's signature": {
			given: func(t *testing.T, r *managerRig) {
				r.sk, _ = minisignKeypair(t)
				r.release(t, proofOf("demo ok"))
			},
			class: domain.ManagerBadSignature,
		},
		"a binary that does not run": {
			given: func(t *testing.T, r *managerRig) {
				r.feed.dir = publishManagerBinary(t, r.sk, "0.32.0", []byte("#!/bin/sh\nexit 3\n"))
			},
			class: domain.ManagerProofFailed,
		},
		"a proof that fails, beside one unreachable": {
			given: func(t *testing.T, r *managerRig) {
				r.addOther(t, domain.AllowManagerOn)
				r.release(t, proofOf("demo unreachable no answer", "other failed cannot read it"))
			},
			class: domain.ManagerProofFailed, says: "other: cannot read it",
		},
		"a proof that leaves an installation out": {
			given: func(t *testing.T, r *managerRig) {
				r.addOther(t, domain.AllowManagerOn)
			},
			class: domain.ManagerProofFailed, says: "other: the new morzer did not answer for it",
		},
		"a proof that answers nothing it can read": {
			given: func(t *testing.T, r *managerRig) { r.release(t, "echo hello") },
			class: domain.ManagerProofFailed,
		},
		"a binary with no proof to run": {
			given: func(t *testing.T, r *managerRig) { r.release(t, "exit 2") },
			class: domain.ManagerProofFailed, says: "the new morzer did not prove",
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newManagerRig(t)
			tc.given(t, r)
			r.publish(t, 10, named32)
			report := r.syncOK(t)
			assert.Equal(t, domain.SyncOK, report.Result)
			assert.Contains(t, report.Summary(), "morzer 0.32.0 refused ("+tc.class+")")
			assert.Equal(t, "debug", r.logLevel(t), "the rest of the document did not apply")
			assert.Equal(t, "0.31.0", r.reports(t))
			m := r.state(t).Manager
			require.NotNil(t, m)
			assert.Equal(t, domain.ManagerRefused, m.State)
			assert.Equal(t, tc.class, m.Class, m.Message)
			assert.Contains(t, m.Message, tc.says)
		})
	}
}

// A swap that fails is refused as failed. Windows moves the running binary
// aside first, to a name something else holds here; the document names nothing
// more, since the release installed is not one for Windows.
func TestASwapOfMorzerThatFailsIsRefused(t *testing.T) {
	r := newManagerRig(t)
	r.h.Deps.Platform = "windows"
	require.NoError(t, os.MkdirAll(filepath.Join(r.binary+".old", "x"), 0o755))
	r.publish(t, 10, "manager:\n  min_version: 0.32.0\n")
	assert.Equal(t, domain.SyncOK, r.syncOK(t).Result)
	m := r.state(t).Manager
	assert.Equal(t, domain.ManagerFailed, m.Class)
	assert.Contains(t, m.Message, "cannot remove")
	assert.Equal(t, "0.31.0", r.reports(t))
}

// A user who cannot replace the binary refuses it, and nothing escalates
// (row 13).
func TestAMorzerThisUserCannotReplaceIsRefused(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	r := newManagerRig(t)
	dir := filepath.Dir(r.binary)
	require.NoError(t, os.Chmod(dir, 0o555))
	t.Cleanup(func() { _ = os.Chmod(dir, 0o755) })
	r.publish(t, 10, named32)
	assert.Equal(t, domain.SyncOK, r.syncOK(t).Result)
	assert.Equal(t, domain.ManagerNotWritable, r.state(t).Manager.Class)
}

// While the update waits nothing of the document is applied, it is tried
// again at the next sync, and past the document's expiry nothing is tried or
// applied (rows 9 and 10).
func TestAPendingMorzerHoldsTheDocumentUntilItExpires(t *testing.T) {
	for name, tc := range map[string]struct {
		given func(t *testing.T, r *managerRig) (lift func())
		cause string
	}{
		"a feed that does not answer": {
			given: func(_ *testing.T, r *managerRig) func() {
				r.feed.err = domain.ValidationError(errors.New("no route"), "cannot reach the release")
				return func() { r.feed.err = nil }
			},
			cause: domain.ManagerUnreachable,
		},
		"a sync target the proof could not reach": {
			given: func(t *testing.T, r *managerRig) func() {
				r.release(t, proofOf("demo unreachable no answer"))
				return func() { r.release(t, proofOf("demo ok")) }
			},
			cause: domain.ManagerUnreachable,
		},
		"another installation's lock": {
			given: func(t *testing.T, r *managerRig) func() {
				paths := r.addOther(t, domain.AllowManagerOn)
				r.release(t, proofOf("demo ok", "other ok"))
				release, err := lock.New(paths.LockDir()).Acquire(context.Background(), "deployment", ports.LockOptions{})
				require.NoError(t, err)
				// Reachable to the end: a lock whose file is collected is free.
				t.Cleanup(func() { _ = release() })
				return func() { require.NoError(t, release()) }
			},
			cause: domain.ManagerLocked,
		},
		// Row 23: the locks were not held while the new binary proved itself.
		"a switch turned off meanwhile": {
			given: func(t *testing.T, r *managerRig) func() {
				paths := r.addOther(t, domain.AllowManagerOn)
				r.release(t, proofOf("demo ok", "other ok"))
				store := state.New(paths)
				set := func(allow string) {
					inst, err := store.LoadInstallation(context.Background())
					require.NoError(t, err)
					inst.Sync.AllowManager = allow
					require.NoError(t, store.SaveInstallation(context.Background(), inst))
				}
				unpacker := r.h.Deps.ManagerUnpacker
				r.h.Deps.ManagerUnpacker = duringProof{unpacker, func() { set("") }}
				return func() { r.h.Deps.ManagerUnpacker = unpacker; set(domain.AllowManagerOn) }
			},
			cause: domain.ManagerLocked,
		},
		"an installation changed meanwhile": {
			given: func(t *testing.T, r *managerRig) func() {
				unpacker := r.h.Deps.ManagerUnpacker
				r.h.Deps.ManagerUnpacker = duringProof{unpacker, func() {
					r.change(t, func(i *domain.Installation) { i.Policy.RetainReleases = 7 })
				}}
				return func() { r.h.Deps.ManagerUnpacker = unpacker }
			},
			cause: domain.ManagerLocked,
		},
		"an installation added meanwhile": {
			given: func(t *testing.T, r *managerRig) func() {
				unpacker := r.h.Deps.ManagerUnpacker
				r.h.Deps.ManagerUnpacker = duringProof{unpacker, func() { r.addOther(t, domain.AllowManagerOn) }}
				return func() { r.h.Deps.ManagerUnpacker = unpacker; r.release(t, proofOf("demo ok", "other ok")) }
			},
			cause: domain.ManagerLocked,
		},
		"another self-update finished first": {
			given: func(t *testing.T, r *managerRig) func() {
				unpacker := r.h.Deps.ManagerUnpacker
				r.h.Deps.ManagerUnpacker = duringProof{unpacker, func() {
					require.NoError(t, os.WriteFile(r.binary, managerScript("0.32.0"), 0o755)) // the stand-in binary
				}}
				return func() {
					r.h.Deps.ManagerUnpacker = unpacker
					require.NoError(t, os.WriteFile(r.binary, managerScript("0.31.0"), 0o755)) // the stand-in binary
				}
			},
			cause: domain.ManagerLocked,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newManagerRig(t)
			tc.given(t, r)
			r.publish(t, 10, named32)

			report := r.syncOK(t)
			assert.Equal(t, domain.SyncManagerFirst, report.Result)
			assert.Equal(t, "desired-state document 10 waits for morzer 0.32.0 pending ("+tc.cause+"); nothing of it was applied",
				report.Summary())
			assert.NotEqual(t, "debug", r.logLevel(t))
			s := r.state(t)
			assert.Nil(t, s.Applied)
			assert.Nil(t, s.Refused)
			assert.Nil(t, s.LastFetch, "a result no older manager knows was recorded")
			assert.False(t, s.LastReached.IsZero(), "the target answered, and nothing says so")
			require.NotNil(t, s.Manager)
			assert.Equal(t, domain.ManagerPending, s.Manager.State)

			before := r.h.Deps.Now
			r.h.Deps.Now = func() time.Time { return before().AddDate(1, 0, 0) }
			assert.Equal(t, domain.SyncExpired, r.syncOK(t).Result)
			assert.NotEqual(t, "debug", r.logLevel(t))
			status, err := ops.SyncStatus(context.Background(), r.h.Deps)
			require.NoError(t, err)
			assert.Contains(t, status.Manager.Message, "the document has expired")

			// Another machine, whose wait ends before the document does.
			r = newManagerRig(t)
			lift := tc.given(t, r)
			r.publish(t, 10, named32)
			r.syncOK(t)
			lift()
			assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
			assert.Equal(t, "0.32.0", r.reports(t))
		})
	}
}

// What another installation's timer writes at each tick is not a change that
// stops the swap: it may tick faster than a proof takes.
func TestAnotherInstallationsTickDoesNotStopTheSwap(t *testing.T) {
	r := newManagerRig(t)
	r.h.Deps.ManagerUnpacker = duringProof{r.h.Deps.ManagerUnpacker, func() {
		r.change(t, func(i *domain.Installation) {
			at := domain.NewTime(r.h.Deps.Now())
			i.Sync.LastReached, i.Sync.LastFetch = at, &domain.SyncFetch{At: at, Result: domain.SyncCurrent}
			i.Sync.RefSeen = &domain.SyncRef{Tip: "abc", At: at}
		})
	}}
	r.publish(t, 10, named32)
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
}

// A document this morzer cannot parse still updates it, and is refused whole
// once its `manager` is refused (rows 4 and 8).
func TestADocumentForANewerMorzerIsReadForItsManagerFirst(t *testing.T) {
	const newer = named32 + "from_a_newer_morzer: {}\n"
	r := newManagerRig(t)
	r.publish(t, 10, newer)
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
	assert.Nil(t, r.state(t).Refused)

	r = newManagerRig(t)
	r.change(t, func(i *domain.Installation) { i.Sync.AllowManager = "" })
	r.publish(t, 10, newer)
	assert.Equal(t, domain.SyncInvalid, r.syncOK(t).Result)
	s := r.state(t)
	assert.EqualValues(t, 10, s.Refused.Serial)
	assert.Equal(t, domain.ManagerNotAllowed, s.Manager.Class)
	assert.NotEqual(t, "debug", r.logLevel(t))

	// Expired, it updates nothing.
	r = newManagerRig(t)
	before := r.h.Deps.Now
	r.h.Deps.Now = func() time.Time { return before().AddDate(1, 0, 0) }
	r.publish(t, 10, newer)
	assert.Equal(t, domain.SyncInvalid, r.syncOK(t).Result)
	assert.Equal(t, "0.31.0", r.reports(t))
}

// An attempt that failed is not made again under its serial, though the lock
// kept the rest of the document from being recorded (row 10).
func TestAFailedUpdateOfMorzerIsTriedOncePerSerial(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)
	r.change(t, func(i *domain.Installation) {
		i.Sync.Manager = &domain.SyncManager{
			Serial: 10, AuthorityKeyID: i.Sync.Authority.KeyID(), Version: "0.32.0",
			State: domain.ManagerRefused, Class: domain.ManagerProofFailed,
		}
	})
	assert.Equal(t, domain.SyncOK, r.syncOK(t).Result)
	assert.Equal(t, "0.31.0", r.reports(t), "a failed update was tried again under its serial")

	r.publish(t, 11, named32)
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State, "a newer document is a new decision")
}

// A dry run downloads nothing and says morzer would be updated first.
func TestADryRunOfANamedMorzerUpdatesNothing(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)
	before := fakes.Tree(t, r.h.Paths.Root())
	report, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Equal(t, "would update morzer to 0.32.0 first; the sync after it applies desired-state document 10", report.Summary())
	assert.Equal(t, before, fakes.Tree(t, r.h.Paths.Root()))
	assert.Zero(t, r.feed.downloads, "a dry run downloaded")
}

// An unchanged hint does not skip a document that waits for morzer, before
// the swap or after it (row 10).
func TestAnUnchangedHintDoesNotSkipADocumentThatWaitsForMorzer(t *testing.T) {
	r := newManagerRig(t)
	hints := fakes.NewHints()
	hints.Set(hintName, "serial=1")
	r.h.Deps.Hints = hints
	r.change(t, func(i *domain.Installation) { i.Sync.Hint, i.Sync.HintSpread = hintName, "0s" })
	r.publish(t, 9, "parameters:\n  log_level: info\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)
	require.Contains(t, r.tick(t).Skipped, "hint unchanged")

	r.publish(t, 10, named32)
	hints.Set(hintName, "serial=2")
	r.feed.err = errors.New("no route")
	require.Equal(t, domain.ManagerPending, r.tick(t).Manager.State)
	assert.Equal(t, domain.SyncManagerFirst, r.tick(t).Result, "the hint skipped a pending update")
	r.h.Deps.Hints = fakes.NewHints()
	assert.Equal(t, domain.SyncManagerFirst, r.tick(t).Result, "a hint nobody could read skipped a pending update")
	r.h.Deps.Hints = hints
	r.feed.err = nil
	require.Equal(t, domain.ManagerUpdated, r.tick(t).Manager.State)
	r.restarted(t)
	assert.Equal(t, domain.SyncOK, r.tick(t).Result, "the hint skipped the document after the swap")
	assert.Contains(t, r.tick(t).Skipped, "hint unchanged")
}

// Nor does an unchanged git ref.
func TestAnUnchangedGitRefDoesNotSkipADocumentThatWaitsForMorzer(t *testing.T) {
	sync, _ := newGitSyncRig(t)
	require.NoError(t, os.MkdirAll(sync.h.Paths.EtcDir, 0o755))
	require.NoError(t, os.WriteFile(sync.h.Paths.InstallationFile(), nil, 0o600))
	r := managerRigOn(t, sync)
	r.publish(t, 10, named32)
	r.feed.err = errors.New("no route")
	require.Equal(t, domain.ManagerPending, r.tick(t).Manager.State)
	assert.Nil(t, r.state(t).RefSeen, "a read that ended at manager was taken as concluded")
	r.feed.err = nil
	require.Equal(t, domain.ManagerUpdated, r.tick(t).Manager.State)
	r.restarted(t)
	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
	assert.Equal(t, "ref unchanged", r.tick(t).Skipped)
}

// A document this morzer cannot parse updates it only when it names the
// installation and serial its signature does.
func TestAMorzerNamedForAnotherInstallationUpdatesNothing(t *testing.T) {
	r := newManagerRig(t)
	body := strings.Replace(r.envelope(10), r.inst.ID, "inst_other", 1) + named32 + "from_a_newer_morzer: {}\n"
	r.put(t, 10, r.seal(t, body, r.recipient), r.authority, domain.DesiredStateComment(r.inst.Product, r.inst.ID, 10))
	assert.Equal(t, domain.SyncInvalid, r.syncOK(t).Result)
	assert.Equal(t, "0.31.0", r.reports(t))
	assert.Nil(t, r.state(t).Manager)
}

// Another authority starts without what the last one named.
func TestAnotherAuthorityDropsTheMorzerTheLastOneNamed(t *testing.T) {
	r := newManagerRig(t)
	r.feed.err = errors.New("no route")
	r.publish(t, 10, named32)
	r.syncOK(t)
	require.NotNil(t, r.state(t).Manager)
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": authorityKey2}))
	assert.Nil(t, r.state(t).Manager)
}

// This installation's own lock held: said, not downloaded for, and nothing is
// written under a lock another operation has. The next tick updates.
func TestAnUpdateOfMorzerWaitsForThisInstallationsLock(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)
	release, err := r.h.Deps.Locker.Acquire(context.Background(), "deployment", ports.LockOptions{})
	require.NoError(t, err)
	t.Cleanup(func() { _ = release() })

	for range 2 {
		report := r.syncOK(t)
		assert.Equal(t, domain.SyncManagerFirst, report.Result)
		assert.Equal(t, domain.ManagerLocked, report.Manager.Cause)
	}
	assert.Zero(t, r.feed.downloads, "a tick downloaded the release to find a lock held")
	assert.Nil(t, r.state(t).Manager)

	require.NoError(t, release())
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
}

// This machine's own failure is not the document's: nothing is recorded, and
// the next tick tries again.
func TestAMachinesOwnFailureRefusesNoMorzer(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)
	feed := r.h.Deps.ManagerFeed
	r.h.Deps.ManagerFeed = nil
	_, err := r.sync(t)
	require.Error(t, err)
	assert.Nil(t, r.state(t).Manager)
	assert.NotEqual(t, "debug", r.logLevel(t))

	r.h.Deps.ManagerFeed = feed
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
}

// What the system answers, a full disk say, is this machine's own too, at
// whichever step it answers it; what the release holds is not.
func TestAFullDiskRefusesNoMorzer(t *testing.T) {
	full := &fs.PathError{Op: "write", Path: "morzer", Err: syscall.ENOSPC}
	for name, tc := range map[string]struct {
		unpack, version, prove error
		class                  string
	}{
		"unpacking":                   {unpack: domain.ValidationError(full, "cannot write")},
		"starting it":                 {version: domain.ValidationError(domain.Internal(nil, "cannot open a pipe"), "does not run")},
		"proving it":                  {prove: domain.ValidationError(domain.RuntimeError(syscall.EMFILE, "cannot start"), "cannot prove")},
		"a file the release lacks":    {unpack: domain.ValidationError(fs.ErrNotExist, "no binary"), class: domain.ManagerBadSignature},
		"one this machine cannot run": {version: domain.ValidationError(syscall.ENOEXEC, "does not run"), class: domain.ManagerProofFailed},
	} {
		t.Run(name, func(t *testing.T) {
			r := newManagerRig(t)
			r.publish(t, 10, named32)
			good := r.h.Deps.ManagerUnpacker
			r.h.Deps.ManagerUnpacker = failingUnpacker{good, tc.unpack, tc.version, tc.prove}
			_, err := r.sync(t)
			if tc.class != "" {
				require.NoError(t, err)
				assert.Equal(t, tc.class, r.state(t).Manager.Class)
				return
			}
			require.Error(t, err)
			assert.Nil(t, r.state(t).Manager)
			assert.NotEqual(t, "debug", r.logLevel(t))
			r.h.Deps.ManagerUnpacker = good
			assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
		})
	}
}

// failingUnpacker fails the steps given an error.
type failingUnpacker struct {
	ports.ManagerUnpacker
	unpack, version, prove error
}

func (u failingUnpacker) Unpack(ctx context.Context, dir string, v domain.Version, dst string) error {
	if u.unpack != nil {
		return u.unpack
	}
	return u.ManagerUnpacker.Unpack(ctx, dir, v, dst)
}

func (u failingUnpacker) Version(ctx context.Context, path string) (domain.Version, error) {
	if u.version != nil {
		return domain.Version{}, u.version
	}
	return u.ManagerUnpacker.Version(ctx, path)
}

func (u failingUnpacker) Prove(ctx context.Context, path, root string) ([]ports.InstallationProof, error) {
	if u.prove != nil {
		return nil, u.prove
	}
	return u.ManagerUnpacker.Prove(ctx, path, root)
}

// An installation added after the swap listed what it locks is not proved and
// then left unlocked.
func TestAnInstallationTheSwapWouldNotLockStopsIt(t *testing.T) {
	r := newManagerRig(t)
	r.release(t, proofOf("demo ok", "other ok"))
	r.publish(t, 10, named32)
	added := false
	r.h.Deps.Supervisor = listingUnits{fakes.NewSupervisor(), func() {
		if !added {
			added = true
			r.addOther(t, domain.AllowManagerOn)
		}
	}}
	report := r.syncOK(t)
	assert.True(t, added)
	assert.Equal(t, domain.ManagerPending, report.Manager.State)
	assert.Equal(t, "0.31.0", r.reports(t))
	assert.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
}

// listingUnits runs change once the installations to lock are listed.
type listingUnits struct {
	ports.Supervisor
	change func()
}

func (s listingUnits) UnitsManagerPaths(ctx context.Context, product string) ([]string, error) {
	s.change()
	return s.Supervisor.UnitsManagerPaths(ctx, product)
}

// A document that expires while the release downloads or proves itself no
// longer updates morzer: nothing would apply it afterwards.
func TestADocumentThatExpiresDuringTheProofUpdatesNoMorzer(t *testing.T) {
	r := newManagerRig(t)
	r.publish(t, 10, named32)
	before := r.h.Deps.Now
	r.h.Deps.ManagerUnpacker = duringProof{r.h.Deps.ManagerUnpacker, func() {
		r.h.Deps.Now = func() time.Time { return before().AddDate(1, 0, 0) }
	}}
	report := r.syncOK(t)
	assert.Equal(t, domain.ManagerPending, report.Manager.State)
	assert.Contains(t, report.Manager.Message, "the document expired")
	assert.Equal(t, "0.31.0", r.reports(t))
	assert.Equal(t, domain.SyncExpired, r.syncOK(t).Result)
}

// An update a newer document passed over is said to be, not to have expired.
func TestAPendingMorzerSaysWhatEndedItsWait(t *testing.T) {
	r := newManagerRig(t)
	r.feed.err = errors.New("no route")
	r.publish(t, 10, named32)
	r.syncOK(t)
	r.publish(t, 11, "from_a_newer_morzer: {}\n")
	require.Equal(t, domain.SyncInvalid, r.syncOK(t).Result)
	status, err := ops.SyncStatus(context.Background(), r.h.Deps)
	require.NoError(t, err)
	require.NotNil(t, status.Manager)
	assert.Contains(t, status.Manager.Message, "a newer document")
}

// One document names the morzer and the release that needs it, with a value
// only that release declares: nothing of it applies in the first cycle, and
// all of it in the second (row 9).
func TestADocumentNamesMorzerAndTheReleaseThatNeedsIt(t *testing.T) {
	sync := newReleaseRig(t, domain.AllowReleaseGated, func(t *testing.T, dir string) {
		t.Helper()
		patchManifest(t, dir, `min_manager_version: "0.16.0"`, `min_manager_version: "0.32.0"`)
	})
	require.NoError(t, os.MkdirAll(sync.h.Paths.EtcDir, 0o755))
	require.NoError(t, os.WriteFile(sync.h.Paths.InstallationFile(), nil, 0o600))
	r := managerRigOn(t, sync)
	r.publish(t, 40, "manager:\n  min_version: 0.32.0\n"+namesRelease("1.3.0"))

	require.Equal(t, domain.ManagerUpdated, r.syncOK(t).Manager.State)
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
	assert.NotContains(t, installation(t, r.h).Parameters, "admin_email")

	r.restarted(t)
	report := r.syncOK(t)
	require.Equal(t, domain.SyncOK, report.Result, report.Summary())
	assert.Equal(t, "1.3.0", currentVersion(t, r.h), report.Summary())
	assert.Equal(t, adminEmail, installation(t, r.h).Parameters["admin_email"])
}

// Two installations with an authority each: either may name the morzer both
// run, and the other's document then finds it installed (row 12).
func TestEitherAuthorityNamesTheMorzerBothInstallationsRun(t *testing.T) {
	r := newManagerRig(t)
	paths := r.addOther(t, domain.AllowManagerOn)
	r.release(t, proofOf("demo ok", "other ok"))
	r.publish(t, 10, strings.Replace(named32, "0.32.0", "0.31.0", 1))

	second := *r.syncRig
	h := *r.h
	d := *r.h.Deps
	h.Deps, second.h = &d, &h
	h.Paths, d.Paths, d.State, d.Locker = paths, paths, d.StateFor(paths), d.LockerFor(paths)
	second.authority = signer.New(filepath.Join(t.TempDir(), "second.key"), "second")
	pub, err := second.authority.EnsureKey(context.Background())
	require.NoError(t, err)
	second.inst, err = d.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	second.inst.Sync.Target, second.inst.Sync.Enabled = "file://"+r.offsite, true
	second.inst.Sync.Authority = domain.AuthorityKeys{pub.Line}
	require.NoError(t, d.State.SaveInstallation(context.Background(), second.inst))
	identity, err := os.ReadFile(r.h.Paths.AgeIdentityFile())
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(paths.AgeIdentityFile()), 0o700))
	require.NoError(t, os.WriteFile(paths.AgeIdentityFile(), identity, 0o600))
	second.publish(t, 7, named32)

	assert.Equal(t, domain.ManagerUpdated, second.syncOK(t).Manager.State)
	assert.Equal(t, "0.32.0", r.reports(t))
	assert.Nil(t, r.state(t).Manager, "the other installation's document was recorded here")

	r.restarted(t)
	assert.Equal(t, domain.SyncOK, r.syncOK(t).Result)
	assert.Equal(t, domain.ManagerInstalled, r.state(t).Manager.State)
}

// While a sync target does not answer the proof, the timer downloads the
// release once per sync.interval, though a hint has it tick more often; an
// operator's sync tries at once (row 10).
func TestAnUpdateOfMorzerThatWaitsForATargetIsDownloadedOncePerInterval(t *testing.T) {
	r := newManagerRig(t)
	hints := fakes.NewHints()
	hints.Set(hintName, "serial=1")
	r.h.Deps.Hints = hints
	r.change(t, func(i *domain.Installation) { i.Sync.Hint, i.Sync.HintSpread, i.Sync.Interval = hintName, "0s", "15m" })
	r.release(t, proofOf("demo unreachable no answer"))
	r.publish(t, 10, named32)
	start := r.h.Deps.Now()
	at := func(after time.Duration) {
		r.h.Deps.Now = func() time.Time { return start.Add(after) }
		report := r.tick(t)
		assert.Equal(t, domain.SyncManagerFirst, report.Result)
		assert.Equal(t, domain.ManagerUnreachable, report.Manager.Cause)
	}

	at(0)
	at(time.Minute)
	at(15*time.Minute - time.Second)
	assert.Equal(t, 1, r.feed.downloads, "a tick within the interval downloaded the release again")
	at(15 * time.Minute)
	assert.Equal(t, 2, r.feed.downloads)
	at(16 * time.Minute)
	assert.Equal(t, 2, r.feed.downloads, "the second try did not move the next one")
	assert.True(t, r.state(t).Manager.At.Equal(start), "a try that found the same moved when it was reached")

	r.syncOK(t)
	assert.Equal(t, 3, r.feed.downloads, "an operator's sync did not try at once")

	// Without a hint the timer ticks at the interval itself, and one that
	// fires a little early does not wait for the next.
	r.change(t, func(i *domain.Installation) { i.Sync.Hint = "" })
	at(31*time.Minute - time.Second)
	assert.Equal(t, 4, r.feed.downloads)
	r.change(t, func(i *domain.Installation) { i.Sync.Hint = hintName })

	// A newer document is a new decision.
	r.release(t, proofOf("demo ok"))
	r.publish(t, 11, named32)
	assert.Equal(t, domain.ManagerUpdated, r.tick(t).Manager.State)
}

// duringDownload runs change while the release downloads.
type duringDownload struct {
	ports.ManagerFeed
	change func()
}

func (f duringDownload) Download(ctx context.Context, v domain.Version, dir string) error {
	f.change()
	return f.ManagerFeed.Download(ctx, v, dir)
}

// What the document was read under holds until the swap: an authority replaced,
// or sync turned off, while the release downloads stops it (row 23).
func TestAnAuthorityReplacedWhileMorzerDownloadsStopsTheSwap(t *testing.T) {
	for name, change := range map[string]map[string]string{
		"another authority": {"sync.authority": authorityKey2},
		"sync turned off":   {"sync.enabled": "false"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newManagerRig(t)
			r.publish(t, 10, named32)
			r.h.Deps.ManagerFeed = duringDownload{r.feed, func() { require.NoError(t, setSettings(t, r.h, change)) }}
			report, err := r.sync(t)
			require.NoError(t, err)
			assert.Equal(t, "0.31.0", r.reports(t), "%s", report.Summary())
		})
	}
}

// The authority reads in the machine's row what became of the morzer it named:
// why one is refused or waits, and that one went through (spec 0089 row 24).
func TestTheAuthorityReadsWhatBecameOfTheMorzerItNamed(t *testing.T) {
	a := newAuthorityRig(t)
	a.discoverable(t)
	r := managerRigOn(t, a.syncRig)
	_, err := ops.FleetPublish(context.Background(), r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err, "the row says this morzer reads manager")
	reported := func(serial int64) domain.FleetSyncManager {
		t.Helper()
		_, err := a.publishSerial(t, serial, named32)
		require.NoError(t, err)
		r.syncOK(t)
		status := a.fleetRowStatus(t)
		require.Empty(t, status.Problem)
		assert.Equal(t, 11, status.Row.Schema)
		require.NotNil(t, status.Row.Sync.Manager)
		got := *status.Row.Sync.Manager
		assert.False(t, got.At.IsZero())
		got.At = domain.Time{}
		return got
	}

	r.release(t, proofOf("demo failed no-room"))
	assert.Equal(t, domain.FleetSyncManager{Version: "0.32.0", Serial: 100,
		State: domain.ManagerRefused, Class: domain.ManagerProofFailed}, reported(100))

	r.release(t, proofOf("demo unreachable"))
	assert.Equal(t, domain.FleetSyncManager{Version: "0.32.0", Serial: 101,
		State: domain.ManagerPending, Cause: domain.ManagerUnreachable}, reported(101))

	r.release(t, proofOf("demo ok"))
	assert.Equal(t, domain.FleetSyncManager{Version: "0.32.0", Serial: 102, State: domain.ManagerUpdated}, reported(102))
	r.restarted(t)
	r.syncOK(t)
	row := a.fleetRowStatus(t).Row
	assert.Equal(t, domain.ManagerInstalled, row.Sync.Manager.State)
	assert.EqualValues(t, 102, row.Sync.Applied.Serial)
	assert.Equal(t, "0.32.0", row.ManagerVersion)
}

// An authority whose morzer reads no schema 11 still reads the row.
func TestAnOlderAuthorityStillReadsTheRowOfANamedMorzer(t *testing.T) {
	a := olderAuthority(t, 10)
	a.discoverable(t)
	r := managerRigOn(t, a.syncRig)
	r.release(t, proofOf("demo failed no-room"))
	r.publish(t, 100, "fleet_schema: 10\n"+named32)
	assert.Equal(t, domain.ManagerRefused, r.syncOK(t).Manager.State)
	status := a.fleetRowStatus(t)
	require.Empty(t, status.Problem)
	assert.Equal(t, 10, status.Row.Schema)
	assert.Nil(t, status.Row.Sync.Manager)
}

// A row still says pending once the wait has ended, and its refused serial
// tells the authority so.
func TestTheRowTellsAWaitThatEndedByItsRefusedSerial(t *testing.T) {
	for name, end := range map[string]func(*testing.T, *managerRig){
		"its document expired": func(_ *testing.T, r *managerRig) {
			before := r.h.Deps.Now
			r.h.Deps.Now = func() time.Time { return before().AddDate(1, 0, 0) }
		},
		"a newer document was refused": func(t *testing.T, r *managerRig) {
			t.Helper()
			r.publish(t, 11, "from_a_newer_morzer: {}\n")
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newManagerRig(t)
			authorityStates(t, r.h, r.key, domain.FleetReadSchema)
			r.release(t, proofOf("demo unreachable"))
			r.publish(t, 10, named32)
			row := func() domain.FleetSync {
				return *domain.NewFleetRow(domain.FleetRowInputs{Installation: installation(t, r.h)}).Sync
			}
			require.Equal(t, domain.ManagerPending, r.syncOK(t).Manager.State)
			assert.Nil(t, row().Refused, "it still waits")

			end(t, r)
			r.syncOK(t)
			require.NotNil(t, row().Manager)
			assert.Equal(t, domain.ManagerPending, row().Manager.State)
			require.NotNil(t, row().Refused)
			assert.GreaterOrEqual(t, row().Refused.Serial, row().Manager.Serial)
		})
	}
}
