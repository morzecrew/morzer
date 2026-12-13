package suite

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/adapters/target"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/proxylab"
)

// A machine following its authority through a git repository (RFC 0069): the
// sync rig, its target moved from a directory to a repository behind git's
// own server.

// newGitSyncRig is a sync rig whose sync.target is g, reached through the
// object registry, beside the local backup registry.
func newGitSyncRig(t *testing.T) (*syncRig, *gitServer) {
	t.Helper()
	r := newSyncRig(t)
	g := newGitServer(t)
	backups, ok := r.h.Deps.Targets.(*target.Registry)
	require.True(t, ok)
	objects, err := target.NewObjects(backups, g.adapter())
	require.NoError(t, err)
	r.h.Deps.Objects = objects
	r.write = func(t *testing.T, key string, data []byte) {
		t.Helper()
		require.NoError(t, g.adapter().PutObject(context.Background(), g.ref(), key, data))
	}
	r.inst.Sync.Target = g.url()
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), r.inst))
	r.inst = installation(t, r.h)
	return r, g
}

func (r *syncRig) tick(t *testing.T) ops.SyncReport {
	t.Helper()
	report, err := ops.SyncNow(context.Background(), r.h.Deps, ops.SyncOptions{Tick: true})
	require.NoError(t, err)
	return report
}

func wanted(requests []gitRequest) int {
	n := 0
	for _, r := range requests {
		if r.wants {
			n++
		}
	}
	return n
}

// A tick whose ref has not moved since a read that concluded reads nothing;
// one whose ref moved reads and applies (decisions 5 and 6).
func TestASyncThroughGitReadsOnlyARefThatMoved(t *testing.T) {
	r, g := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")

	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
	assert.Equal(t, "debug", installation(t, r.h).Parameters["log_level"])
	seen := r.state(t).RefSeen
	require.NotNil(t, seen, "the tip was not recorded after a read that concluded")
	assert.Equal(t, gitRun(t, g.dir, "rev-parse", gitStateRefOf(r)), seen.Tip)

	g.reset()
	report := r.tick(t)
	assert.Equal(t, "ref unchanged", report.Skipped)
	assert.Zero(t, wanted(g.reset()), "a tick over an unmoved ref fetched objects")

	r.publish(t, 200, "parameters:\n  log_level: warn\n")
	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
	assert.Equal(t, "warn", installation(t, r.h).Parameters["log_level"])
}

func gitStateRefOf(r *syncRig) string {
	return "refs/heads/" + strings.TrimSuffix(domain.DesiredStatePrefix(r.inst.Product, r.inst.ID), "/")
}

// A tip is recorded only once a read concluded: a repository that answered
// nothing leaves the record as it was, and the next tick reads again.
func TestAGitTipIsRecordedOnlyAfterAReadConcludes(t *testing.T) {
	r, g := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	g.set(func(g *gitServer) { g.failAll = true })

	assert.Equal(t, domain.SyncUnreachable, r.tick(t).Result)
	assert.Nil(t, r.state(t).RefSeen, "a tip was recorded by a read that did not conclude")

	// The tick's ls-refs answered, and the fetch after it did not.
	g.set(func(g *gitServer) { g.failAll, g.v2Only = false, true })
	r.h.Deps.Objects = freshObjects(t, r, g)
	assert.Equal(t, domain.SyncUnreachable, r.tick(t).Result)
	assert.Nil(t, r.state(t).RefSeen, "a tip was recorded by a fetch that failed after the tick's ask")

	g.set(func(g *gitServer) { g.v2Only = false })
	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
}

// A release the document left pending is retried at every tick, so an
// unchanged ref does not skip it (decision 6, RFC 0068).
func TestAGitTickReadsAgainWhileAReleaseIsPending(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)

	inst := installation(t, r.h)
	inst.Sync.Release = &domain.SyncRelease{
		Serial: 100, AuthorityKeyID: inst.Sync.Applied.AuthorityKeyID, Version: "1.3.0", State: domain.ReleasePending,
	}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.Equal(t, "ref unchanged", r.tick(t).Skipped,
		"a pending release this machine does not let the document own stopped the skip")

	inst = installation(t, r.h)
	inst.Policy.RequireSignature, inst.Policy.SigningKeys = true, []string{"RWQfakekey"}
	inst.Update.Channel, inst.Update.Check = "oci://127.0.0.1:1/demo/bundle:stable", true
	inst.Sync.AllowRelease = domain.AllowReleaseGated
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.Empty(t, r.tick(t).Skipped, "an unchanged ref skipped a pending release in force")
}

// A tick reads an unchanged ref again while the last read did not conclude,
// so a recovery after an outage is recorded rather than skipped (§5.4).
func TestAnUnchangedGitRefIsReadAgainAfterAReadThatDidNotConclude(t *testing.T) {
	r, g := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)

	// Each tick is a process of its own, which has read nothing yet.
	g.set(func(g *gitServer) { g.failAll = true })
	r.h.Deps.Objects = freshObjects(t, r, g)
	require.Equal(t, domain.SyncUnreachable, r.tick(t).Result)
	g.set(func(g *gitServer) { g.failAll = false })

	report := r.tick(t)
	assert.Empty(t, report.Skipped, "the tick after an outage skipped an unchanged ref")
	assert.Equal(t, domain.SyncCurrent, r.state(t).LastFetch.Result, "the recovery was not recorded")
}

// The document in force expiring under an unchanged ref is found by the tick
// and recorded once; the tick after skips again.
func TestAnExpiryUnderAnUnchangedGitRefIsRecorded(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)
	require.Equal(t, "ref unchanged", r.tick(t).Skipped)

	clockLater(r.h, 8*24*time.Hour)
	assert.Equal(t, domain.SyncExpired, r.tick(t).Result, "an expiry under an unchanged ref was skipped")
	assert.Equal(t, "ref unchanged", r.tick(t).Skipped, "a recorded expiry was read again")
}

// A cycle after the expiry is enough, whatever it found: a newer document
// refused then reports itself, not the expiry, and the ticks after it skip.
func TestOneCycleAfterAnExpiryIsEnough(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)

	clockLater(r.h, 8*24*time.Hour)
	stranger := signer.New(filepath.Join(t.TempDir(), "stranger.key"), "stranger")
	_, err := stranger.EnsureKey(context.Background())
	require.NoError(t, err)
	r.put(t, 200, r.seal(t, r.envelope(200)+"parameters:\n  log_level: warn\n", r.recipient), stranger,
		domain.DesiredStateComment(r.inst.Product, r.inst.ID, 200))
	assert.NotEqual(t, domain.SyncOK, r.tick(t).Result, "a document a stranger signed was applied")
	assert.Equal(t, "ref unchanged", r.tick(t).Skipped, "an expiry a cycle had passed kept the ref read every tick")
}

// A ref that was there when the tick asked and gone when it read is not
// recorded as seen: back at the same commit, it is read and applied.
func TestARefThatVanishedDuringTheReadIsNotRecorded(t *testing.T) {
	r, g := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	ref := gitStateRefOf(r)
	tip := gitRun(t, g.dir, "rev-parse", ref)
	g.set(func(g *gitServer) {
		g.afterLsRefs = func() { gitRun(t, g.dir, "update-ref", "-d", ref) }
	})
	assert.Equal(t, domain.SyncAbsent, r.tick(t).Result)
	assert.Nil(t, r.state(t).RefSeen, "a tip was recorded for a ref the read found gone")

	gitRun(t, g.dir, "update-ref", ref, tip)
	r.h.Deps.Objects = freshObjects(t, r, g)
	assert.Equal(t, domain.SyncOK, r.tick(t).Result, "the restored ref was skipped")
	assert.Equal(t, "debug", installation(t, r.h).Parameters["log_level"])
}

// Re-pinning the authority forgets the tip, so a document refused under the
// old key is read under the new one; setting the same key keeps it.
func TestChangingTheAuthorityForgetsTheGitTip(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)
	require.NotNil(t, r.state(t).RefSeen)

	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": r.key}))
	assert.NotNil(t, r.state(t).RefSeen, "setting the same authority forgot the tip")
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": authorityKey2}))
	assert.Nil(t, r.state(t).RefSeen, "a new authority kept the tip the old one's read recorded")

	// Moving the target forgets it too: a tip is one repository's.
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": r.key}))
	require.Equal(t, domain.SyncOK, r.tick(t).Result)
	require.NotNil(t, r.state(t).RefSeen)
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.target": r.inst.Sync.Target}))
	assert.NotNil(t, r.state(t).RefSeen, "setting the same target forgot the tip")
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.target": "git+https://git.example.invalid/acme/other.git"}))
	assert.Nil(t, r.state(t).RefSeen, "another repository kept this one's tip")
}

// Without --target, a reader of rows reads a git sync.target, where they are,
// and a named URL that is the sync.target keeps its credential and route.
func TestRowReadersFindAGitSyncTarget(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	_, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	list, err := ops.FleetList(ctx, r.h.Deps, ops.FleetListOptions{StaleAfter: -1})
	require.NoError(t, err, "fleet ls with no target did not read the git sync.target")
	assert.Equal(t, []string{g.url()}, list.Targets)
	require.Len(t, list.Rows, 1)

	g.set(func(g *gitServer) { g.token = "pw1a2b" })
	require.NoError(t, r.h.Deps.Secrets.Set(ctx, "sync_git", domain.NewSecret("token: pw1a2b\n")))
	inst := installation(t, r.h)
	inst.Sync.Credentials = "sync_git"
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	r.h.Deps.Objects = freshObjects(t, r, g)
	named, err := ops.FleetList(ctx, r.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: g.url()}, StaleAfter: -1,
	})
	require.NoError(t, err)
	require.Len(t, named.Rows, 1)
	assert.Empty(t, named.Rows[0].Problem, "the named sync.target was read without its credential")
}

// With a git sync.target, the row goes there and to no backup target, as one
// commit; and a row already there that cannot be read is not replaced
// (decisions 8 and 21).
func TestTheRowGoesToAGitSyncTargetAlone(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	backup := filepath.Join(t.TempDir(), "backups")
	inst := installation(t, r.h)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: "file://" + backup}}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))

	result, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	require.Len(t, report.Targets, 1)
	assert.Equal(t, g.url(), report.Targets[0].URL)
	assert.True(t, report.Targets[0].Published, report.Targets[0].Error)

	key, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	fleetRef := "refs/heads/" + strings.TrimSuffix(key, "/"+domain.FleetFileName)
	assert.Equal(t, "1", gitRun(t, g.dir, "rev-list", "--count", fleetRef))
	assert.Contains(t, gitRun(t, g.dir, "ls-tree", "-r", "--name-only", fleetRef), key)
	_, err = os.Stat(filepath.Join(backup, filepath.FromSlash(key)))
	assert.ErrorIs(t, err, os.ErrNotExist, "the row went to a backup target as well")

	// A new command, which has read nothing yet, against a repository
	// that answers nothing.
	r.h.Deps.Objects = freshObjects(t, r, g)
	g.set(func(g *gitServer) { g.failAll = true })
	result, err = ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	again, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	failed := again.Targets[0]
	assert.False(t, failed.Published, "a row was published over one that could not be read")
	assert.NotEmpty(t, failed.Error)
}

// The authority writes through the repository the machine publishes to: it
// reads the machine's row from its fleet ref, the machine applies what it
// wrote, and the state ref holds the newest three pairs in one commit
// (decisions 3, 13).
func TestAnAuthorityPublishesThroughGitAndTheMachineApplies(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	r.h.Secrets.SetMachineRecipient(r.recipient)
	_, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	inst := installation(t, r.h)
	a := &authorityRig{syncRig: r, target: g.url(), roster: domain.FleetRoster{Schema: 1,
		Installations: []domain.FleetRosterEntry{{Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey}}}}

	// A lone object above every serial, as no publish through git leaves:
	// the ref is replaced whole, so the prune takes it.
	docKey, _ := domain.DesiredStateKeys(inst.Product, inst.ID, 900)
	r.write(t, docKey, []byte("planted"))

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	var last ops.StatePublishReport
	for serial := int64(1); serial <= 5; serial++ {
		opts.Serial = serial
		last, err = a.statePublish(t, opts)
		require.NoError(t, err)
	}
	assert.Equal(t, []int64{2}, last.Pruned)
	ref := gitStateRefOf(r)
	assert.NotContains(t, gitRun(t, g.dir, "ls-tree", "-r", "--name-only", ref), "900.age",
		"a lone object survived a publish through git")
	assert.Equal(t, "1", gitRun(t, g.dir, "rev-list", "--count", ref), "the state ref keeps history")
	var names []string
	for _, path := range strings.Split(gitRun(t, g.dir, "ls-tree", "-r", "--name-only", ref), "\n") {
		names = append(names, filepath.Base(path))
	}
	assert.ElementsMatch(t, []string{"3.age", "3.age.minisig", "4.age", "4.age.minisig", "5.age", "5.age.minisig"}, names)

	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
	assert.Equal(t, "debug", installation(t, r.h).Parameters["log_level"])
	assert.Equal(t, int64(5), r.state(t).Applied.Serial)
}

// Through git too, an authority with an ML-DSA key commits each pair's set
// with it, a prune takes the set with its pair, and a machine pinning both
// keys applies the document (RFC 0078 D1).
func TestAnAuthoritySignsWithBothKeysThroughGit(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	r.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	r.h.Secrets.SetMachineRecipient(r.recipient)
	_, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	inst := installation(t, r.h)
	a := &authorityRig{syncRig: r, target: g.url(), roster: domain.FleetRoster{Schema: 1,
		Installations: []domain.FleetRosterEntry{{Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey}}}}
	pq := signmldsa.New(filepath.Join(t.TempDir(), "authority.key.mldsa65"), domain.SuiteMLDSA65)
	pk, err := pq.Mint(ctx)
	require.NoError(t, err)

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.SetSigner = pq
	for serial := int64(1); serial <= 5; serial++ {
		opts.Serial = serial
		_, err = a.statePublish(t, opts)
		require.NoError(t, err)
	}
	var names []string
	for _, path := range strings.Split(gitRun(t, g.dir, "ls-tree", "-r", "--name-only", gitStateRefOf(r)), "\n") {
		names = append(names, filepath.Base(path))
	}
	assert.ElementsMatch(t, []string{
		"3.age", "3.age.sigs", "3.age.minisig", "4.age", "4.age.sigs", "4.age.minisig",
		"5.age", "5.age.sigs", "5.age.minisig",
	}, names)

	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.authority": r.key + "," + pk.String()}))
	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
	assert.Equal(t, int64(5), r.state(t).Applied.Serial)
}

// What a git target allows and refuses, where it is recorded (decisions 1,
// 7 and 12).
func TestGitTargetSettings(t *testing.T) {
	r, g := newGitSyncRig(t)
	h := r.h
	ctx := context.Background()

	_, err := ops.TargetAdd(ctx, h.Deps, ops.TargetAddOptions{URL: g.url()})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "never backups")

	require.NoError(t, setSettings(t, h, map[string]string{"sync.interval": "10s"}))
	assert.Equal(t, "10s", installation(t, h).Sync.Interval)
	err = setSettings(t, h, map[string]string{"sync.interval": "5s"})
	require.Error(t, err, "an interval under 10s was accepted")
	assert.Contains(t, err.Error(), "at least 10s", "the refusal named another floor than it holds")

	// Refused by the command, naming the floor, before validation could.
	err = setSettings(t, h, map[string]string{"sync.target": "file:///srv/sync"})
	require.Error(t, err, "moving to an object store kept a 10s interval")
	assert.Contains(t, err.Error(), "the floor for")
	require.NoError(t, setSettings(t, h, map[string]string{"sync.target": "file:///srv/sync", "sync.interval": "1m"}))
	// From an object store, the floor named is the one held: 10s, which
	// only a git target then takes.
	err = setSettings(t, h, map[string]string{"sync.target": g.url(), "sync.interval": "5s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least 10s", "the refusal named the current target's floor, not the one held")

	require.NoError(t, setSettings(t, h, map[string]string{"sync.hint": "sync.example.com"}))
	err = setSettings(t, h, map[string]string{"sync.target": g.url()})
	require.Error(t, err, "a git target was accepted beside a hint")
	assert.Contains(t, domain.AsError(err).Hint, "unset sync.hint", "refused by validation, not by the command")

	ssh, err := ports.SyncTargetURL("git+ssh://git@example.com/fleet.git")
	require.NoError(t, err)
	_, err = ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{Set: map[string]string{"sync.target": ssh.URL}, Unset: []string{"sync.hint"}})
	require.NoError(t, err)
	err = setSettings(t, h, map[string]string{"sync.proxy": "socks5h://127.0.0.1:1080"})
	assert.Error(t, err, "a proxy was accepted for a git+ssh target")
}

// A tick that reads nothing tells doctor the host answered, at most once a
// minute, and doctor's window never drops under three minutes, so a 10s git
// interval is not warned of between those writes (.telltale/specs/0069-a-git-repository-a-machine-syncs-and-publishes-through/logs/rfc-0069-git-target.md).
func TestASkippedGitTickKeepsTheAuthorityHeardFrom(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.interval": "10s"}))
	require.Equal(t, domain.SyncOK, r.tick(t).Result)

	now := r.h.Deps.Now()
	inst := installation(t, r.h)
	inst.Sync.LastReached = domain.NewTime(now.Add(-2 * time.Minute))
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "sync.authority").Status,
		"doctor warned of a git target two minutes quiet, inside its three-minute window")

	require.Equal(t, "ref unchanged", r.tick(t).Skipped)
	assert.True(t, r.state(t).LastReached.Equal(now), "a skip a minute after the last answer did not record this one")

	inst = installation(t, r.h)
	inst.Sync.LastReached = domain.NewTime(now.Add(-30 * time.Second))
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	require.Equal(t, "ref unchanged", r.tick(t).Skipped)
	assert.True(t, r.state(t).LastReached.Equal(now.Add(-30*time.Second)), "a skip within a minute wrote state")
}

// doctor asks the repository for the state ref and reads the row this
// machine pushed there, warning before the first and passing after it
// (decision 19).
func TestDoctorChecksAGitSyncTarget(t *testing.T) {
	r, g := newGitSyncRig(t)
	assert.Equal(t, events.CheckWarn, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor passed a repository holding no row of this machine's")
	_, err := ops.FleetPublish(context.Background(), r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "network.sync_repository").Status)

	// Three minutes on: inside two hourly periods, and past two of a
	// one-minute fleet.interval, which the timer runs on in its place (RFC
	// 0070 decision 10).
	clockLater(r.h, 3*time.Minute)
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "network.sync_repository").Status)
	inst := installation(t, r.h)
	inst.Policy.FleetInterval = "1m0s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.Equal(t, events.CheckWarn, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor measured the row's age against the calendar the timer does not run on")
	inst.Policy.FleetInterval = ""
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))

	// Three hours on, with no publish since: past two hourly periods.
	clockLater(r.h, 3*time.Hour)
	stale := doctorCheck(t, r.h, "network.sync_repository")
	assert.Equal(t, events.CheckWarn, stale.Status, "doctor passed a row three periods old")
	assert.Contains(t, stale.Message, "two fleet periods")

	// A row at this machine's key that is not a row, or is another
	// installation's, says nothing of this machine's.
	key, err := domain.FleetKey(r.inst.Product, r.inst.ID)
	require.NoError(t, err)
	own, err := g.adapter().GetObject(context.Background(), g.ref(), key)
	require.NoError(t, err)
	r.write(t, key, []byte("{}"))
	r.h.Deps.Objects = freshObjects(t, r, g)
	assert.Contains(t, doctorCheck(t, r.h, "network.sync_repository").Message, "not a fleet row")
	r.write(t, key, bytes.Replace(own, []byte(r.inst.ID), []byte("inst_01SOMEBODYELSE"), 1))
	r.h.Deps.Objects = freshObjects(t, r, g)
	assert.Contains(t, doctorCheck(t, r.h, "network.sync_repository").Message, "another installation's row")

	g.set(func(g *gitServer) { g.failAll = true })
	r.h.Deps.Objects = freshObjects(t, r, g)
	check := doctorCheck(t, r.h, "network.sync_repository")
	assert.Equal(t, events.CheckWarn, check.Status)
	assert.Contains(t, check.Message, "did not answer")
}

func freshObjects(t *testing.T, r *syncRig, g *gitServer) ports.ObjectStore {
	t.Helper()
	backups, ok := r.h.Deps.Targets.(*target.Registry)
	require.True(t, ok)
	objects, err := target.NewObjects(backups, g.adapter())
	require.NoError(t, err)
	return objects
}

// rowUnreadable fails every read of the fleet row and passes the rest
// through, so a publish's ordering check fails while its write would not.
type rowUnreadable struct{ ports.ObjectStore }

func (u rowUnreadable) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if strings.HasSuffix(key, "/"+domain.FleetFileName) {
		return nil, errors.New("the read failed on the way")
	}
	return u.ObjectStore.GetObject(ctx, ref, key)
}

// A git publish whose read of the row already there failed is not made, even
// where its write would get through: the ordering check never ran (decision
// 21). An object store's publish goes on, for a credential that cannot read.
func TestAGitPublishWhoseOrderingReadFailedIsNotMade(t *testing.T) {
	r, g := newGitSyncRig(t)
	r.h.Deps.Objects = rowUnreadable{freshObjects(t, r, g)}
	result, err := ops.FleetPublish(context.Background(), r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	status := report.Targets[0]
	assert.False(t, status.Published, "a row was published with no ordering check")
	assert.Contains(t, status.Error, "could not be read")
}

// An installation that is there and cannot be read may name sync.proxy for a
// git+https target, so a reader naming it without --proxy is refused rather
// than sent direct (RFC 0066 decision 24, RFC 0069 decision 12).
func TestAnUnreadableInstallationLeavesNoGitTargetReadDirect(t *testing.T) {
	r, g := newGitSyncRig(t)
	require.NoError(t, os.WriteFile(r.h.Paths.InstallationState(), []byte("{not: [json"), 0o600))
	g.reset()
	_, err := ops.FleetList(context.Background(), r.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: g.url()}, StaleAfter: -1,
	})
	require.Error(t, err, "a git target was read with its proxies unknown")
	assert.Contains(t, domain.AsError(err).Hint, "--proxy")
	assert.Empty(t, g.reset(), "the repository was reached")
}

// sync.proxy may name an https:// proxy: the git fetch goes through it, its
// login read from a secret and sent inside TLS, and the row says it carried
// the fetch (RFC 0072).
func TestAGitSyncGoesThroughAnHTTPSProxy(t *testing.T) {
	r, _ := newGitSyncRig(t)
	ctx := context.Background()
	p := proxylab.Start(t, proxylab.HTTPS, "relay", "pw", nil)
	require.NoError(t, r.h.Deps.Secrets.Set(ctx, "proxy_login", domain.NewSecret("relay:pw")))
	require.NoError(t, setSettings(t, r.h, map[string]string{"sync.proxy": p.URL(), "sync.proxy_credentials": "proxy_login"}))
	assert.Equal(t, []string{p.URL()}, installation(t, r.h).Sync.Proxy)

	r.publish(t, 1, "parameters:\n  log_level: debug\n")
	r.syncOK(t)
	require.NotNil(t, r.state(t).LastFetch)
	assert.Equal(t, 1, r.state(t).LastFetch.Proxy, "the row does not say the proxy carried the fetch")
	assert.NotEmpty(t, p.Targets(), "the fetch did not go through the proxy")
}
