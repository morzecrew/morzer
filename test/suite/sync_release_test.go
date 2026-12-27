package suite

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0068: an authority's document names the release its machine installs,
// from the machine's own channel, or holds it where it is. The rig is the
// pending-values rig: 1.2.0 installed, following an authority, and a channel
// whose 1.3.0 needs admin_email, which only it declares and lets the
// authority manage, and reads api_token, which only it declares.

// newReleaseRig is that rig on a machine that lets the authority name its
// release, with patch applied to the channel's 1.3.0.
func newReleaseRig(t *testing.T, allow string, patch func(t *testing.T, dir string)) *syncRig {
	t.Helper()
	r := newPendingRigWith(t, patch)
	inst := installation(t, r.h)
	inst.Policy.RequireSignature = true
	inst.Policy.SigningKeys = []string{"RWQfakekey"}
	inst.Sync.AllowRelease = allow
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	r.inst = inst
	return r
}

// namesRelease is a document body naming version, with what 1.3.0 needs,
// and more parameters, each a `name: value` line.
func namesRelease(version string, parameters ...string) string {
	body := "release:\n  version: " + version + "\nparameters:\n  admin_email: " + adminEmail + "\n"
	for _, p := range parameters {
		body += "  " + p + "\n"
	}
	return body + "secrets:\n  api_token: token-from-the-authority\n"
}

// releaseState is what state records of the named release.
func releaseState(t *testing.T, r *syncRig) domain.SyncRelease {
	t.Helper()
	rel := installation(t, r.h).Sync.Release
	require.NotNil(t, rel, "state records nothing of the release")
	return *rel
}

// onlyUpdate is the one update operation in the journal.
func onlyUpdate(t *testing.T, h *harness) domain.OperationRecord {
	t.Helper()
	recs, err := h.Deps.State.Operations(context.Background(), ports.Filter{})
	require.NoError(t, err)
	var updates []domain.OperationRecord
	for _, rec := range recs {
		if rec.Type == domain.OpTypeUpdate {
			updates = append(updates, rec)
		}
	}
	require.Len(t, updates, 1)
	return updates[0]
}

// everyLock runs before ahead of every lock taken, where hookedLocker runs
// it once.
type everyLock struct {
	inner  ports.Locker
	before func()

	// only limits it to the locks one type of operation takes.
	only domain.OperationType
}

func (l *everyLock) Acquire(ctx context.Context, name string, opts ports.LockOptions) (func() error, error) {
	if l.only == "" || opts.Owner.Type == string(l.only) {
		l.before()
	}
	return l.inner.Acquire(ctx, name, opts)
}

func (l *everyLock) Owner(ctx context.Context, name string) (ports.LockOwner, bool, error) {
	return l.inner.Owner(ctx, name)
}

// The whole of it, in one cycle: the release staged, the document's values
// applied with those only 1.3.0 reads left pending, and the update taking
// them, its journal and its statement naming the document. The row reports
// it, and no value reaches it.
func TestADocumentNamingTheReleaseInstallsItInOneCycle(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()

	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.Equal(t, domain.SyncOK, report.Result, report.Summary())
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseInstalled, report.Release.State, report.Summary())
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
	assert.Contains(t, report.Summary(), "release 1.3.0 installed")

	inst := installation(t, r.h)
	assert.Equal(t, adminEmail, inst.Parameters["admin_email"], "the update did not take the pending value")
	assert.Nil(t, inst.Pending)
	token, ok := r.secret(t, "api_token")
	require.True(t, ok)
	assert.Equal(t, "token-from-the-authority", token)
	rel := releaseState(t, r)
	assert.Equal(t, int64(40), rel.Serial)
	assert.Equal(t, domain.ReleaseInstalled, rel.State)

	// The update took the value the document's configuration left pending
	// for the release the cycle staged: stage, config, update.
	update := onlyUpdate(t, r.h)
	assert.Equal(t, "admin_email", update.Flags["pending"])
	assert.Equal(t, "40", update.Flags["document_serial"])
	assert.Equal(t, domain.MinisignKeyID(r.key), update.Flags["document_authority_key_id"])
	assert.Equal(t, update.ID, rel.OperationID)
	statement := syncStatement(t, r.h, update.ID)
	require.NotNil(t, statement, "the update's statement names no document")
	assert.Equal(t, int64(40), statement.Serial)

	// Naming the installed release again changes nothing.
	updates := countUpdates(t, r.h)
	r.publish(t, 41, namesRelease("1.3.0"))
	again := r.syncOK(t)
	require.NotNil(t, again.Release)
	assert.Equal(t, domain.ReleaseInstalled, again.Release.State)
	assert.Equal(t, updates, countUpdates(t, r.h), "naming the installed release ran an update")

	inst = installation(t, r.h)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + r.offsite}}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	_, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	row, body := publishedRow(t, r.offsite, inst)
	require.NotNil(t, row.Sync)
	require.NotNil(t, row.Sync.Release)
	assert.Equal(t, "1.3.0", row.Sync.Release.Version)
	assert.Equal(t, domain.ReleaseInstalled, row.Sync.Release.State)
	assert.NotContains(t, string(body), adminEmail, "a value reached the row")
	assert.NotContains(t, string(body), "token-from-the-authority", "a secret reached the row")
}

// With the switch off, a version and a hold are each refused as not-allowed,
// the rest of the document applies, and the timer is what it was.
func TestWithTheSwitchOffAReleaseIsRefusedAndTheRestApplies(t *testing.T) {
	r := newReleaseRig(t, "", nil)
	ctx := context.Background()

	// Refused before anything is staged: a document does not have a
	// machine that never allowed it contact the vendor's registry.
	fetched := r.registry.blobBytes.Load()
	r.publish(t, 39, "release:\n  version: 1.3.0\n")
	assert.Equal(t, domain.ReleaseNotAllowed, r.syncOK(t).Release.Class)
	candidate, err := r.h.Deps.State.UpdateCandidate(ctx)
	require.NoError(t, err)
	assert.True(t, candidate.IsZero(), "a machine that does not allow it staged the release")
	assert.Equal(t, fetched, r.registry.blobBytes.Load(), "a machine that does not allow it fetched the release")

	// Staged by the timer, so the values only 1.3.0 reads wait for it.
	r.stage(t)

	r.publish(t, 40, namesRelease("1.3.0", "log_level: debug"))
	report := r.syncOK(t)
	require.Equal(t, domain.SyncOK, report.Result, report.Summary())
	assert.Equal(t, domain.ReleaseNotAllowed, report.Release.Class)
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
	inst := installation(t, r.h)
	assert.Equal(t, int64(40), inst.Sync.Applied.Serial, "a refused release refused the document")
	assert.Equal(t, "debug", inst.Parameters["log_level"])

	r.publish(t, 41, "release:\n  hold: true\nparameters:\n  admin_email: "+adminEmail+"\n")
	report = r.syncOK(t)
	assert.Equal(t, domain.ReleaseRefused, report.Release.State)
	assert.Equal(t, domain.ReleaseNotAllowed, report.Release.Class)

	// Allowed afterwards, the refused hold is still not one in force.
	allowed := installation(t, r.h)
	allowed.Sync.AllowRelease = domain.AllowReleaseGated
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, allowed))
	check := doctorCheck(t, r.h, "sync.release")
	assert.Equal(t, "ok", string(check.Status), "a refused hold was reported as holding: %s", check.Message)
	allowed.Sync.AllowRelease = ""
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, allowed))

	armAutoApply(t, r.h)
	res, err := ops.RunUnattended(ctx, r.h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "a hold bound a machine that did not allow it: %s", res.Summary())
}

// Each refusal leaves the machine on its release and the rest of the
// document applied, with its class in state and in the row.
func TestEachRefusalLeavesTheMachineWhereItIs(t *testing.T) {
	setManifest := func(from, to string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) {
			t.Helper()
			patchManifest(t, dir, from, to)
		}
	}
	for _, tc := range []struct {
		name, allow, version, class string
		patch                       func(t *testing.T, dir string)
		before                      func(t *testing.T, r *syncRig)

		// stopped: judged when the document is applied, before what
		// holds an install back, so a stopped machine refuses it too.
		stopped bool
	}{
		{name: "older", version: "1.1.0", class: domain.ReleaseOlder, stopped: true},
		{name: "a version the channel does not offer", version: "1.4.0", class: domain.ReleaseNotOffered, stopped: true},
		{name: "one older than staged", version: "1.2.5", class: domain.ReleaseNotOffered, stopped: true,
			before: func(t *testing.T, r *syncRig) { t.Helper(); r.stage(t) }},
		{name: "no backup", version: "1.3.0", class: domain.ReleaseNoBackup, stopped: true,
			before: func(t *testing.T, r *syncRig) {
				t.Helper()
				inst := installation(t, r.h)
				inst.Policy.SkipBackupBeforeUpdate = true
				require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
			}},
		{name: "a value the release needs", version: "1.3.0", class: domain.ReleasePreflight},
		{name: "the gate", version: "1.3.0", class: domain.ReleaseGate,
			patch: setManifest("rollback_safe: true", "rollback_safe: false")},
		{name: "upgrade-from", version: "1.3.0", class: domain.ReleaseUpgradeFrom,
			patch: setManifest(`min_manager_version: "0.16.0"`, `min_manager_version: "99.0.0"`)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			allow := domain.AllowReleaseGated
			if tc.allow != "" {
				allow = tc.allow
			}
			r := newReleaseRig(t, allow, tc.patch)
			if tc.before != nil {
				tc.before(t, r)
			}
			if tc.stopped {
				stop(t, r)
			}
			// No value only 1.3.0 reads: refused before it is staged, a
			// document naming one would be refused whole.
			r.publish(t, 40, "release:\n  version: "+tc.version+"\nparameters:\n  log_level: debug\n")
			report := r.syncOK(t)
			require.Equal(t, domain.SyncOK, report.Result, report.Summary())
			require.NotNil(t, report.Release)
			assert.Equal(t, domain.ReleaseRefused, report.Release.State, report.Summary())
			assert.Equal(t, tc.class, report.Release.Class, report.Summary())
			assert.Equal(t, "1.2.0", currentVersion(t, r.h))
			inst := installation(t, r.h)
			assert.Equal(t, "debug", inst.Parameters["log_level"], "the rest of the document was not applied")
			assert.Equal(t, tc.class, releaseState(t, r).Class)
			row := domain.NewFleetRow(domain.FleetRowInputs{Installation: inst})
			require.NotNil(t, row.Sync.Release, "the row says nothing of the release")
			assert.Equal(t, tc.class, row.Sync.Release.Class)
			assert.Equal(t, domain.ReleaseRefused, row.Sync.Release.State)
		})
	}
}

// A named release this manager is too old to read is refused as upgrade-from, by a
// second document as by the first, and another version is still not offered. Once the
// manager is updated, the next document naming it installs it.
func TestANamedReleaseThatNeedsANewerManager(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, func(t *testing.T, dir string) {
		t.Helper()
		patchManifest(t, dir, `min_manager_version: "0.16.0"`, `min_manager_version: "0.31.0"`)
	})
	runsManager(t, r.h, "0.30.0")
	for i, tc := range []struct{ version, class string }{
		{"1.3.0", domain.ReleaseUpgradeFrom},
		{"1.3.0", domain.ReleaseUpgradeFrom},
		{"1.2.5", domain.ReleaseNotOffered},
	} {
		r.publish(t, int64(40+i), "release:\n  version: "+tc.version+"\n")
		report := r.syncOK(t)
		require.NotNil(t, report.Release, report.Summary())
		assert.Equal(t, domain.ReleaseRefused, report.Release.State, report.Summary())
		assert.Equal(t, tc.class, report.Release.Class, "document %d, naming %s", 40+i, tc.version)
		assert.Contains(t, report.Release.Message, "requires morzer 0.31.0 or newer")
	}

	runsManager(t, r.h, "0.31.0")
	r.publish(t, 50, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.NotNil(t, report.Release, report.Summary())
	assert.Equal(t, domain.ReleaseInstalled, report.Release.State, report.Summary())
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}

// The operator lifts the gate with ungated: the release the gate refuses
// installs.
func TestUngatedInstallsWhatTheGateRefuses(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseUngated, func(t *testing.T, dir string) {
		t.Helper()
		patchManifest(t, dir, "rollback_safe: true", "rollback_safe: false")
	})
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseInstalled, report.Release.State, report.Summary())
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}

// What holds the timer's install back holds this one, reported as pending
// with its cause, and the first cycle after the cause clears installs it,
// with nothing newer published.
func TestAHeldBackReleaseIsInstalledAtTheNextCycle(t *testing.T) {
	for _, tc := range []struct {
		cause      string
		hold, heal func(t *testing.T, r *syncRig)
	}{
		{cause: domain.ReleaseStopped,
			hold: func(t *testing.T, r *syncRig) {
				t.Helper()
				inst := installation(t, r.h)
				inst.Stopped = &domain.Stop{At: domain.NewTime(r.h.Deps.Now()), OperationID: "op_stop"}
				require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
			},
			heal: func(t *testing.T, r *syncRig) {
				t.Helper()
				inst := installation(t, r.h)
				inst.Stopped = nil
				require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
			}},
		{cause: domain.ReleaseWaiting,
			hold: func(t *testing.T, r *syncRig) {
				t.Helper()
				require.NoError(t, r.h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
					SchemaVersion: 1, ID: "op_stuck", Type: domain.OpTypeUpdate,
					Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(r.h.Deps.Now()),
				}))
			},
			heal: func(t *testing.T, r *syncRig) {
				t.Helper()
				recs, err := r.h.Deps.State.Operations(context.Background(), ports.Filter{})
				require.NoError(t, err)
				for _, rec := range recs {
					if rec.ID == "op_stuck" {
						rec.Status = domain.StatusCompensated
						require.NoError(t, r.h.Deps.State.AppendOperation(context.Background(), rec))
					}
				}
			}},
	} {
		t.Run(tc.cause, func(t *testing.T) {
			r := newReleaseRig(t, domain.AllowReleaseGated, nil)
			tc.hold(t, r)
			r.publish(t, 40, namesRelease("1.3.0"))
			report := r.syncOK(t)
			require.NotNil(t, report.Release)
			assert.Equal(t, domain.ReleasePending, report.Release.State, report.Summary())
			assert.Equal(t, tc.cause, report.Release.Cause)
			assert.Equal(t, "1.2.0", currentVersion(t, r.h))
			assert.Equal(t, tc.cause, releaseState(t, r).Cause)

			// Still held, a tick changes nothing, not even when it got there.
			reached := releaseState(t, r).At
			clockLater(r.h, time.Minute)
			again := r.syncOK(t)
			assert.Equal(t, domain.SyncCurrent, again.Result)
			assert.Equal(t, "1.2.0", currentVersion(t, r.h))
			assert.Equal(t, reached, releaseState(t, r).At, "a tick that found it still held moved when it got there")

			tc.heal(t, r)
			next := r.syncOK(t)
			assert.Equal(t, domain.SyncCurrent, next.Result, "something newer was published")
			require.NotNil(t, next.Release, "the tick did not look at the pending release")
			assert.Equal(t, domain.ReleaseInstalled, next.Release.State, next.Summary())
			assert.Equal(t, "1.3.0", currentVersion(t, r.h))
			assert.Equal(t, domain.ReleaseInstalled, releaseState(t, r).State)
		})
	}
}

// stop records the installation as stopped, as `morzer stop` leaves it.
func stop(t *testing.T, r *syncRig) {
	t.Helper()
	inst := installation(t, r.h)
	inst.Stopped = &domain.Stop{At: domain.NewTime(r.h.Deps.Now()), OperationID: "op_stop"}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
}

// A registry the staging cannot reach is this machine's own failure: the
// release waits, pending, and the first tick that reaches it installs it.
func TestAnUnreachableRegistryLeavesTheReleasePending(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	inst := installation(t, r.h)
	channel := inst.Update.Channel
	inst.Update.Channel = "oci://127.0.0.1:1/demo/bundle:stable"
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))

	r.publish(t, 40, "release:\n  version: 1.3.0\n")
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleasePending, report.Release.State, report.Summary())
	assert.Equal(t, domain.ReleaseUnreachable, report.Release.Cause)

	inst = installation(t, r.h)
	inst.Update.Channel = channel
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	next := r.syncOK(t)
	require.NotNil(t, next.Release)
	assert.Equal(t, domain.ReleaseRefused, next.Release.State, next.Summary())
	// Tried: refused by the update itself, before its engine ran.
	assert.Equal(t, domain.ReleasePreflight, next.Release.Class, "1.3.0 needs admin_email, which nothing gave")
	assert.Contains(t, next.Release.Message, "admin_email")
}

// sync.allow_release turned off while a cycle runs reaches it: the release is
// refused as not-allowed, recorded so, and nothing is installed. Turned off
// before the configuration commits, the record says so; after it, the
// update's lock does.
func TestTheSwitchTurnedOffMidCycleRefusesTheRelease(t *testing.T) {
	beforeRecord := func(r *syncRig) bool {
		candidate, err := r.h.Deps.State.UpdateCandidate(context.Background())
		require.NoError(t, err)
		return candidate.IsStaged()
	}
	beforeUpdate := func(r *syncRig) bool {
		applied := installation(t, r.h).Sync.Applied
		return applied != nil && applied.Serial == 40
	}
	for name, tc := range map[string]struct {
		body string
		when func(r *syncRig) bool
	}{
		"a version, before the record": {namesRelease("1.3.0"), beforeRecord},
		"a hold, before the record":    {"release:\n  hold: true\n", beforeRecord},
		"a version, before the update": {namesRelease("1.3.0"), beforeUpdate},
	} {
		t.Run(name, func(t *testing.T) {
			r := newReleaseRig(t, domain.AllowReleaseGated, nil)
			if strings.Contains(tc.body, "hold") {
				r.stage(t)
			}
			turned := false
			r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, before: func() {
				if turned || !tc.when(r) {
					return
				}
				turned = true
				inst := installation(t, r.h)
				inst.Sync.AllowRelease = ""
				require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
			}}
			r.publish(t, 40, tc.body)
			report := r.syncOK(t)
			require.True(t, turned, "the switch was never turned off")
			require.NotNil(t, report.Release)
			assert.Equal(t, domain.ReleaseNotAllowed, report.Release.Class, report.Summary())
			assert.Equal(t, domain.ReleaseNotAllowed, releaseState(t, r).Class)
			assert.Equal(t, "1.2.0", currentVersion(t, r.h))
		})
	}
}

// moveChannel has the channel point at 1.4.0, as a vendor publishing again
// does.
func moveChannel(t *testing.T, r *syncRig) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "bundle-1.4.0.tar.zst")
	writeTarZst(t, otherRelease(t, r, nil), path)
	archive, err := os.ReadFile(path)
	require.NoError(t, err)
	r.registry.republish(archive)
}

// The channel is what the document's release is checked against when it is
// applied and again before the install: one the channel moved past while the
// install was held back is refused, and the installed release named after the
// channel moved is installed, whatever the channel offers.
func TestAChannelThatMovesOnRefusesTheHeldBackInstall(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	inst := installation(t, r.h)
	inst.Stopped = &domain.Stop{At: domain.NewTime(r.h.Deps.Now()), OperationID: "op_stop"}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))

	r.publish(t, 40, namesRelease("1.3.0"))
	require.Equal(t, domain.ReleaseStopped, r.syncOK(t).Release.Cause)

	moveChannel(t, r)
	inst = installation(t, r.h)
	inst.Stopped = nil
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	next := r.syncOK(t)
	require.NotNil(t, next.Release)
	assert.Equal(t, domain.ReleaseRefused, next.Release.State, next.Summary())
	assert.Equal(t, domain.ReleaseNotOffered, next.Release.Class)
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))

	// 1.4.0 manages neither admin_email nor api_token.
	r.publish(t, 41, "release:\n  version: 1.2.0\n")
	assert.Equal(t, domain.ReleaseInstalled, r.syncOK(t).Release.State,
		"naming the installed release after the channel moved was refused")
}

// Under the lock, right before installing, the staged candidate must still be
// the named release: one another poll replaced meanwhile is not installed.
func TestTheInstallIsRefusedWhenTheCandidateChangedUnderIt(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	r.stage(t)

	// Another poll's record lands once the configuration committed, after
	// the cycle's own checks and before the update's lock.
	replaced := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, before: func() {
		inst, err := r.h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		if replaced || inst.Sync.Applied == nil || inst.Sync.Applied.Serial != 40 {
			return
		}
		replaced = true
		candidate, err := r.h.Deps.State.UpdateCandidate(ctx)
		require.NoError(t, err)
		candidate.SourceRef = "oci://elsewhere.example/demo/bundle:stable"
		require.NoError(t, r.h.Deps.State.SetUpdateCandidate(ctx, candidate))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseNotOffered, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
	require.True(t, replaced, "the candidate was never replaced, so nothing was checked under the lock")
	assert.Contains(t, releaseState(t, r).Message, "no longer offers 1.3.0")
}

// A named release whose index names another release, or has expired, is
// refused as index-expired: the authority cannot override the vendor's
// freshness signal.
func TestAReleaseBehindAnIndexNamingAnotherIsRefused(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	vendor := pinVendorKey(t, r)
	vendor.publish(1000, unservedRelease)

	// Nothing is staged, so no value only 1.3.0 reads.
	r.publish(t, 40, "release:\n  version: 1.3.0\n")
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseIndexExpired, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

func TestAnIndexThatExpiresWhileTheInstallWaitsRefusesIt(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	vendor := pinVendorKey(t, r)
	vendor.issued = r.h.Deps.Now().Add(-5 * 24 * time.Hour)
	vendor.publish(1000, vendor.release)
	inst := installation(t, r.h)
	inst.Stopped = &domain.Stop{At: domain.NewTime(r.h.Deps.Now()), OperationID: "op_stop"}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))

	r.publish(t, 40, namesRelease("1.3.0"))
	require.Equal(t, domain.ReleaseStopped, r.syncOK(t).Release.Cause)

	clockLater(r.h, 3*24*time.Hour)
	inst = installation(t, r.h)
	inst.Stopped = nil
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	next := r.syncOK(t)
	require.NotNil(t, next.Release)
	assert.Equal(t, domain.ReleaseIndexExpired, next.Release.Class, next.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// An index that has expired when the document is applied refuses the release
// then, before what holds an install back.
func TestAnIndexExpiredWhenTheDocumentIsAppliedRefusesIt(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	vendor := pinVendorKey(t, r)
	vendor.issued = r.h.Deps.Now().Add(-5 * 24 * time.Hour)
	vendor.publish(1000, vendor.release)
	r.stage(t)
	clockLater(r.h, 3*24*time.Hour)
	stop(t, r)

	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseRefused, report.Release.State, report.Summary())
	assert.Equal(t, domain.ReleaseIndexExpired, report.Release.Class)
}

// And one that expires after the cycle's checks, while the install waits for
// the lock, is judged again under it.
func TestAnIndexThatExpiresBeforeTheLockRefusesTheInstall(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	vendor := pinVendorKey(t, r)
	vendor.issued = r.h.Deps.Now().Add(-5 * 24 * time.Hour)
	vendor.publish(1000, vendor.release)

	moved := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, before: func() {
		inst, err := r.h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		if moved || inst.Sync.Applied == nil || inst.Sync.Applied.Serial != 40 {
			return
		}
		moved = true
		clockLater(r.h, 3*24*time.Hour)
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.True(t, moved)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseIndexExpired, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// pinVendorKey pins a vendor key on r, whose index judges the channel, as
// indexedChannel does.
func pinVendorKey(t *testing.T, r *syncRig) indexVendor {
	t.Helper()
	ctx := context.Background()
	keyPath := filepath.Join(t.TempDir(), "vendor.key")
	pub, err := signer.New(keyPath, "vendor").EnsureKey(ctx)
	require.NoError(t, err)
	inst := installation(t, r.h)
	inst.Policy.SigningKeys = []string{pub.Line}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	ref, err := ports.ParseRef(inst.Update.Channel)
	require.NoError(t, err)
	resolved, err := r.h.Deps.Source.Resolve(ctx, ref)
	require.NoError(t, err)
	return indexVendor{
		t: t, registry: r.registry, keyPath: keyPath,
		release: domain.ChannelIndexRelease{Version: resolved.Version, Digest: resolved.Digest},
		issued:  r.h.Deps.Now().Add(-time.Hour),
	}
}

// A failed install rolls back and is not tried again under its serial; a
// newer document naming it is a new decision, and is tried.
func TestAFailedInstallIsTriedOncePerSerial(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, func(t *testing.T, dir string) {
		t.Helper()
		path := filepath.Join(dir, "hooks", "smoke-test")
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		patched := strings.Replace(string(raw), "set -eu\n", "set -eu\n[ ! -f \"${DEMO_DATA_DIR:?}/.fail-smoke\" ] || "+
			"{ echo \"injected smoke failure\" >&2; exit 1; }\n", 1)
		require.NotEqual(t, string(raw), patched)
		require.NoError(t, os.WriteFile(path, []byte(patched), 0o755))
	})
	heal := failSmoke(t, r.h)

	r.publish(t, 40, namesRelease("1.3.0"))
	report, _ := r.sync(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseFailed, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
	assert.NotEmpty(t, releaseState(t, r).OperationID)
	candidate, err := r.h.Deps.State.UpdateCandidate(context.Background())
	require.NoError(t, err)
	assert.Empty(t, candidate.Failed, "a document's failed install marked the timer's candidate")

	updates := countUpdates(t, r.h)
	r.syncOK(t)
	assert.Equal(t, updates, countUpdates(t, r.h), "a failed install was tried again under its serial")

	heal()
	r.publish(t, 41, namesRelease("1.3.0"))
	assert.Equal(t, domain.ReleaseInstalled, r.syncOK(t).Release.State)
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}

// A hold stops the timer installing anything, auto_apply on, while it stages
// and notifies. An operator's update still runs, and its journal says it ran
// under a hold. A document without the hold lifts it, and so does its expiry.
func TestAHoldBindsTheTimerAndNotAPerson(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	r.stage(t)
	r.publish(t, 40, "release:\n  hold: true\nparameters:\n  admin_email: "+adminEmail+
		"\nsecrets:\n  api_token: token-from-the-authority\n")
	report := r.syncOK(t)
	assert.Equal(t, domain.ReleaseHeld, report.Release.State)

	inst := installation(t, r.h)
	inst.Update.AutoApply = true
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	res, err := ops.RunUnattended(ctx, r.h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.False(t, res.Applied, "the timer installed under a hold")
	assert.True(t, res.Staged.IsStaged(), "a hold stopped staging")
	assert.Contains(t, res.Summary(), "holds its release")

	doctor := doctorCheck(t, r.h, "sync.release")
	assert.Equal(t, "warn", string(doctor.Status), doctor.Message)
	assert.Contains(t, doctor.Message, "1.3.0 is staged")

	// Lapsed with its document: the timer decides again.
	later := r.h.Deps.Now
	clockLater(r.h, 8*24*time.Hour)
	assert.False(t, installation(t, r.h).Sync.ReleaseInForce(r.h.Deps.Now()))
	doctor = doctorCheck(t, r.h, "sync.release")
	assert.Contains(t, doctor.Message, "lapsed")
	r.h.Deps.Now = later

	result, err := ops.Update(ctx, r.h.Deps, ops.UpdateOptions{To: "1.3.0"})
	require.NoError(t, err)
	assert.Equal(t, "hold", result.Record.Flags["authority_release"])
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}

func TestADocumentWithoutTheHoldLiftsIt(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	r.stage(t)
	values := "parameters:\n  admin_email: " + adminEmail + "\nsecrets:\n  api_token: token-from-the-authority\n"
	r.publish(t, 40, "release:\n  hold: true\n"+values)
	require.Equal(t, domain.ReleaseHeld, r.syncOK(t).Release.State)
	r.publish(t, 41, values)
	require.Equal(t, domain.SyncOK, r.syncOK(t).Result)
	assert.Nil(t, installation(t, r.h).Sync.Release, "a document without release left the hold recorded")

	armAutoApply(t, r.h)
	res, err := ops.RunUnattended(ctx, r.h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "the hold was not lifted: %s", res.Summary())
}

// A dry run stages nothing and records nothing, and reports what it can
// decide without fetching.
func TestADryRunOfANamedReleaseStagesNothing(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	r.publish(t, 40, "release:\n  version: 1.3.0\n")
	report, err := ops.SyncNow(ctx, r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Contains(t, report.Summary(), "would stage and install release 1.3.0")
	candidate, err := r.h.Deps.State.UpdateCandidate(ctx)
	require.NoError(t, err)
	assert.True(t, candidate.IsZero(), "a dry run staged the release")
	assert.Nil(t, installation(t, r.h).Sync.Release)
	assert.Equal(t, 0, countUpdates(t, r.h))

	// With it staged already, the values only it reads plan as pending.
	r.stage(t)
	report, err = ops.SyncNow(ctx, r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Contains(t, report.Summary(), "would stage and install release 1.3.0")
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))

	r.publish(t, 41, namesRelease("1.1.0"))
	report, err = ops.SyncNow(ctx, r.h.Deps, ops.SyncOptions{Options: ops.Options{DryRun: true}})
	require.NoError(t, err)
	assert.Equal(t, domain.ReleaseOlder, report.Release.Class)
}

// The switch needs a pinned key, the channel and update.check, and none of
// them can be turned off under it.
func TestTheSwitchNeedsAKeyTheChannelAndConsent(t *testing.T) {
	r := newPendingRig(t)
	ctx := context.Background()
	set := func(values map[string]string) error {
		_, err := ops.SetSettings(ctx, r.h.Deps, ops.SetSettingsOptions{Set: values})
		return err
	}
	err := set(map[string]string{"sync.allow_release": "gated"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "sync.allow_release needs release.require_signature")
	require.Error(t, set(map[string]string{"sync.allow_release": "sometimes"}))

	inst := installation(t, r.h)
	inst.Policy.SigningKeys = []string{"RWQfakekey"}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	require.NoError(t, set(map[string]string{"release.require_signature": "true", "sync.allow_release": "ungated"}))
	assert.Equal(t, domain.AllowReleaseUngated, installation(t, r.h).Sync.AllowRelease)

	for name, value := range map[string]string{"update.check": "false", "release.require_signature": "false"} {
		err := set(map[string]string{name: value})
		require.Error(t, err, name)
		assert.Contains(t, err.Error(), "cannot be turned off while sync.allow_release is ungated", name)
	}
	_, err = ops.SetSettings(ctx, r.h.Deps, ops.SetSettingsOptions{Unset: []string{"update.channel"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "update.channel cannot be turned off while sync.allow_release is ungated")
	require.NoError(t, set(map[string]string{"sync.allow_release": "off", "update.check": "false"}))
	assert.Empty(t, installation(t, r.h).Sync.AllowRelease)
}

// A hold lapses with its document: once that expires, the timer installs as
// it would with no authority at all.
func TestAHoldLapsesWithItsDocument(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	ctx := context.Background()
	r.stage(t)
	r.publish(t, 40, "release:\n  hold: true\nparameters:\n  admin_email: "+adminEmail+
		"\nsecrets:\n  api_token: token-from-the-authority\n")
	require.Equal(t, domain.ReleaseHeld, r.syncOK(t).Release.State)
	armAutoApply(t, r.h)

	held, err := ops.RunUnattended(ctx, r.h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	require.False(t, held.Applied, "the timer installed under the hold")

	clockLater(r.h, 8*24*time.Hour)
	res, err := ops.RunUnattended(ctx, r.h.Deps, ops.UnattendedOptions{})
	require.NoError(t, err)
	assert.True(t, res.Applied, "a lapsed hold still held the timer: %s", res.Summary())
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}

// A document applied while the timer's tick staged takes the release from it:
// the tick's install is refused under the update's lock.
func TestAHoldAppliedWhileTheTickRanStopsItsInstall(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	r.stage(t)
	r.publish(t, 40, "parameters:\n  admin_email: "+adminEmail+"\nsecrets:\n  api_token: token-from-the-authority\n")
	r.syncOK(t)
	armAutoApply(t, r.h)

	held := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, before: func() {
		if held {
			return
		}
		held = true
		inst := installation(t, r.h)
		inst.Sync.Release = &domain.SyncRelease{
			Serial: inst.Sync.Applied.Serial, AuthorityKeyID: inst.Sync.Applied.AuthorityKeyID,
			Hold: true, State: domain.ReleaseHeld,
		}
		require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	}}
	_, err := ops.RunUnattended(context.Background(), r.h.Deps, ops.UnattendedOptions{})
	require.True(t, held)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "took its release while the tick ran")
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// A named install whose document a newer one replaced while it waited for the
// lock is not installed, and leaves the newer document's outcome alone.
func TestANamedInstallSupersededBeforeTheLockInstallsNothing(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	replaced := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, before: func() {
		inst := installation(t, r.h)
		if replaced || inst.Sync.Applied == nil || inst.Sync.Applied.Serial != 40 {
			return
		}
		replaced = true
		inst.Sync.Applied.Serial = 41
		inst.Sync.Release = &domain.SyncRelease{
			Serial: 41, AuthorityKeyID: inst.Sync.Applied.AuthorityKeyID, Hold: true, State: domain.ReleaseHeld,
		}
		require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.True(t, replaced)
	require.NotNil(t, report.Release)
	assert.NotEqual(t, domain.ReleaseRefused, report.Release.State,
		"a release the newer document took over was reported refused: %s", report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
	assert.Equal(t, 0, countUpdates(t, r.h), "the superseded release was installed")
	assert.Equal(t, domain.ReleaseHeld, releaseState(t, r).State, "the newer document's outcome was overwritten")
}

// A named update that ran and failed is not tried again under its serial, even
// when its outcome was never recorded, as after a crash: the journal says.
func TestAFailedInstallWhoseOutcomeWasLostIsNotRetried(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, func(t *testing.T, dir string) {
		t.Helper()
		path := filepath.Join(dir, "hooks", "smoke-test")
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), "set -eu\n",
			"set -eu\n[ ! -f \"${DEMO_DATA_DIR:?}/.fail-smoke\" ] || exit 1\n", 1)), 0o755))
	})
	ctx := context.Background()
	failSmoke(t, r.h)
	r.publish(t, 40, namesRelease("1.3.0"))
	_, _ = r.sync(t)
	require.Equal(t, domain.ReleaseFailed, releaseState(t, r).Class)
	updates := countUpdates(t, r.h)

	inst := installation(t, r.h)
	inst.Sync.Release.State, inst.Sync.Release.Class, inst.Sync.Release.OperationID = domain.ReleasePending, "", ""
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseFailed, report.Release.Class, report.Summary())
	assert.Equal(t, updates, countUpdates(t, r.h), "the serial's update ran again")
	assert.NotEmpty(t, releaseState(t, r).OperationID)
}

// A resumed named install still names its document, in the journal and in its
// statement.
func TestAResumedNamedInstallStillNamesItsDocument(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	armed := true
	store := r.h.Deps.State
	r.h.Deps.State = saveThenFail{saveFailingWhen{StateStore: store, when: recording("admin_email", adminEmail), armed: &armed}}
	r.publish(t, 40, namesRelease("1.3.0"))
	_, _ = r.sync(t)
	r.h.Deps.State = store
	require.False(t, armed, "the update's record step never ran")

	result, err := ops.Update(context.Background(), r.h.Deps, ops.UpdateOptions{Options: ops.Options{Resume: true}, To: "1.3.0"})
	require.NoError(t, err)
	assert.Equal(t, "40", result.Record.Flags["document_serial"])
	assert.Equal(t, domain.MinisignKeyID(r.key), result.Record.Flags["document_authority_key_id"])
	statement := syncStatement(t, r.h, result.Record.ID)
	require.NotNil(t, statement, "the resumed update's statement names no document")
	assert.Equal(t, int64(40), statement.Serial)
}

// The serial is tried once under the update's lock: an update for it that
// another cycle ran and finished while this one waited is not run again.
func TestASerialAnotherCycleTriedIsNotRunAgain(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	// At the update's lock, after every check made before it.
	appended := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, only: domain.OpTypeUpdate, before: func() {
		inst := installation(t, r.h)
		if appended {
			return
		}
		appended = true
		require.NoError(t, r.h.Deps.State.AppendOperation(context.Background(), domain.OperationRecord{
			SchemaVersion: 1, ID: "op_other_cycle", Type: domain.OpTypeUpdate, Status: domain.StatusCompensated,
			StartedAt: domain.NewTime(r.h.Deps.Now()), FinishedAt: domain.NewTime(r.h.Deps.Now()),
			Flags: map[string]string{
				"document_serial": "40", "document_authority_key_id": inst.Sync.Applied.AuthorityKeyID,
			},
		}))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.True(t, appended)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseFailed, report.Release.Class, report.Summary())
	assert.Equal(t, "op_other_cycle", releaseState(t, r).OperationID)
	assert.Equal(t, 1, countUpdates(t, r.h), "the serial's update ran a second time")
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// A gate decided under one sync.allow_release does not carry an install made
// under another: changed while the install waited for the lock, the release
// is judged again at the next cycle.
func TestAGateDecidedUnderAnotherModeIsJudgedAgain(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseUngated, func(t *testing.T, dir string) {
		t.Helper()
		patchManifest(t, dir, "rollback_safe: true", "rollback_safe: false")
	})
	// At the update's lock, after the install judged the gate.
	gated := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, only: domain.OpTypeUpdate, before: func() {
		if gated {
			return
		}
		inst := installation(t, r.h)
		gated = true
		inst.Sync.AllowRelease = domain.AllowReleaseGated
		require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	r.syncOK(t)
	require.True(t, gated)
	assert.Equal(t, "1.2.0", currentVersion(t, r.h), "a release the gate refuses was installed on an ungated decision")
	assert.Equal(t, domain.ReleasePending, releaseState(t, r).State, "the install judged the gate after the change")
	assert.Empty(t, releaseState(t, r).Class)

	next := r.syncOK(t)
	require.NotNil(t, next.Release)
	assert.Equal(t, domain.ReleaseGate, next.Release.Class, next.Summary())
}

// Skipping the pre-update backup set while the install waited for the lock
// refuses it there, as no-backup: the backup is required on this path.
func TestSkippingTheBackupBeforeTheLockRefusesTheInstall(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	skipped := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, only: domain.OpTypeUpdate, before: func() {
		if skipped {
			return
		}
		skipped = true
		inst := installation(t, r.h)
		inst.Policy.SkipBackupBeforeUpdate = true
		require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.True(t, skipped)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleaseNoBackup, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// An index record that cannot be read under the lock refuses the install as
// this machine's own failure, preflight, and never as an expired index.
func TestAnUnreadableIndexRecordUnderTheLockIsAPreflightRefusal(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	vendor := pinVendorKey(t, r)
	vendor.publish(1000, vendor.release)
	broken := false
	r.h.Deps.Locker = &everyLock{inner: r.h.Deps.Locker, only: domain.OpTypeUpdate, before: func() {
		if broken {
			return
		}
		broken = true
		require.NoError(t, os.WriteFile(r.h.Deps.Paths.ChannelIndexesFile(), []byte("null\n"), 0o640))
	}}
	r.publish(t, 40, namesRelease("1.3.0"))
	report := r.syncOK(t)
	require.True(t, broken)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleasePreflight, report.Release.Class, report.Summary())
	assert.Equal(t, "1.2.0", currentVersion(t, r.h))
}

// A download the registry fails while the cycle stages the named release is
// this machine's to retry, not the vendor refusing it: the release is
// pending, unreachable, and the next tick stages it again (#502).
func TestANamedReleaseWhoseDownloadFailedIsStagedAgainAtTheNextTick(t *testing.T) {
	r := newReleaseRig(t, domain.AllowReleaseGated, nil)
	r.registry.mu.Lock()
	r.registry.blobStatus = http.StatusServiceUnavailable
	r.registry.mu.Unlock()

	r.publish(t, 40, "release:\n  version: 1.3.0\nparameters:\n  log_level: debug\n")
	report := r.syncOK(t)
	require.NotNil(t, report.Release)
	assert.Equal(t, domain.ReleasePending, report.Release.State, report.Summary())
	assert.Equal(t, domain.ReleaseUnreachable, report.Release.Cause)
	candidate, err := r.h.Deps.State.UpdateCandidate(context.Background())
	require.NoError(t, err)
	assert.Empty(t, candidate.Refused, "the failed download was remembered as a refusal")

	// The next tick, with nothing newer published, stages it: the update
	// then refuses it for the value only 1.3.0 reads, which document 40,
	// published before it was staged, could not give.
	r.registry.mu.Lock()
	r.registry.blobStatus = 0
	r.registry.mu.Unlock()
	again := r.syncOK(t)
	assert.Equal(t, domain.SyncCurrent, again.Result)
	require.NotNil(t, again.Release, "the tick did not try the pending release")
	assert.Equal(t, domain.ReleasePreflight, again.Release.Class, again.Summary())
	candidate, err = r.h.Deps.State.UpdateCandidate(context.Background())
	require.NoError(t, err)
	assert.True(t, candidate.IsStaged(), "the next tick did not stage the release again")

	r.publish(t, 41, namesRelease("1.3.0"))
	assert.Equal(t, domain.ReleaseInstalled, r.syncOK(t).Release.State)
	assert.Equal(t, "1.3.0", currentVersion(t, r.h))
}
