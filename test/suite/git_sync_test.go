package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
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

	g.set(func(g *gitServer) { g.failAll = false })
	assert.Equal(t, domain.SyncOK, r.tick(t).Result)
}

// A release the document left pending is retried at every tick, so an
// unchanged ref does not skip it (decision 6, RFC 0068).
func TestAGitTickReadsAgainWhileAReleaseIsPending(t *testing.T) {
	r, _ := newGitSyncRig(t)
	r.publish(t, 100, "parameters:\n  log_level: debug\n")
	require.Equal(t, domain.SyncOK, r.tick(t).Result)

	inst := installation(t, r.h)
	inst.Sync.Release = &domain.SyncRelease{Serial: 100, Version: "1.3.0", State: domain.ReleasePending}
	require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	assert.Empty(t, r.tick(t).Skipped, "an unchanged ref skipped a pending release")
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
	report := result.Data.(ops.FleetPublishReport)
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
	objects, err := target.NewObjects(r.h.Deps.Targets.(*target.Registry), g.adapter())
	require.NoError(t, err)
	r.h.Deps.Objects = objects
	g.set(func(g *gitServer) { g.failAll = true })
	result, err = ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	failed := result.Data.(ops.FleetPublishReport).Targets[0]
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

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	var last ops.StatePublishReport
	for serial := int64(1); serial <= 5; serial++ {
		opts.Serial = serial
		last, err = a.statePublish(t, opts)
		require.NoError(t, err)
	}
	assert.Equal(t, []int64{2}, last.Pruned)
	ref := gitStateRefOf(r)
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
	assert.Error(t, err, "an interval under 10s was accepted")

	err = setSettings(t, h, map[string]string{"sync.target": "file:///srv/sync"})
	require.Error(t, err, "moving to an object store kept a 10s interval")
	assert.Contains(t, err.Error(), "sync.interval")
	require.NoError(t, setSettings(t, h, map[string]string{"sync.target": "file:///srv/sync", "sync.interval": "1m"}))

	require.NoError(t, setSettings(t, h, map[string]string{"sync.hint": "sync.example.com"}))
	err = setSettings(t, h, map[string]string{"sync.target": g.url()})
	require.Error(t, err, "a git target was accepted beside a hint")
	assert.Contains(t, err.Error(), "sync.hint")

	ssh, err := ports.SyncTargetURL("git+ssh://git@example.com/fleet.git")
	require.NoError(t, err)
	_, err = ops.SetSettings(ctx, h.Deps, ops.SetSettingsOptions{Set: map[string]string{"sync.target": ssh.URL}, Unset: []string{"sync.hint"}})
	require.NoError(t, err)
	err = setSettings(t, h, map[string]string{"sync.proxy": "socks5h://127.0.0.1:1080"})
	assert.Error(t, err, "a proxy was accepted for a git+ssh target")
}
