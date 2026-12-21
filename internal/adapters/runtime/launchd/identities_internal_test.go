package launchd

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

func planOf(t *testing.T, services string) nativeplan.Plan {
	t.Helper()
	p, err := nativeplan.Parse([]nativeplan.File{{Name: "services.yaml", Data: []byte("services:\n" + services)}}, rules)
	require.NoError(t, err)
	return p
}

// An Up creates the underscore user the services name, with the group of its
// own name, at the highest ids below 500 the host has free, each marked with
// the installation; a second Up changes nothing.
func TestUpCreatesAMissingUnderscoreIdentity(t *testing.T) {
	h := newHost(t)
	h.up(t)
	assert.Equal(t, map[string]string{
		"PrimaryGroupID": "498", "RealName": "morzer service _proxy", "Password": "*", mark: "demo",
	}, h.f.dir[groups]["_proxy"], "499 is the host's")
	assert.Equal(t, map[string]string{
		"UniqueID": "497", "PrimaryGroupID": "498", "RealName": "morzer service _proxy", "Password": "*",
		"UserShell": "/usr/bin/false", "NFSHomeDirectory": "/var/empty", "IsHidden": "1", mark: "demo",
	}, h.f.dir[users]["_proxy"])
	assert.Equal(t, []string{"-create /Groups/_proxy", "-create /Groups/_proxy " + mark + " demo"}, h.f.wrote[:2],
		"the mark before the rest, so a creation cut short is still ours")

	h.f.wrote = nil
	h.up(t)
	assert.Empty(t, h.f.wrote)
}

// An identity two installations name is deleted when the second is removed,
// users first; the host's own are never changed.
func TestReleaseHostDeletesWhatNoInstallationNames(t *testing.T) {
	h := newHost(t)
	h.up(t)
	require.NoError(t, h.r.identities(ctx, "other", planOf(t, "  web: {program: {release: web}, user: _proxy}\n"), true))
	assert.Equal(t, "demo,other", h.f.dir[users]["_proxy"][mark])
	assert.Equal(t, "demo,other", h.f.dir[groups]["_proxy"][mark])

	h.f.wrote = nil
	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	// The manager's own jobs, its boot plist among them, and another
	// product's whose name begins with this one's, are no job of the
	// installation's (#881).
	h.f.jobs["dev.morzer.demo"] = &fakeJob{path: "/w.plist", running: true, leaving: -1}
	h.f.jobs["dev.morzer.demo-backup"] = &fakeJob{path: "/x.plist", running: true, leaving: -1}
	h.f.jobs["dev.morzer.demox.app"] = &fakeJob{path: "/y.plist", running: true, leaving: -1}
	require.NoError(t, os.WriteFile(filepath.Join(h.r.daemonDir, "dev.morzer.demo.plist"), nil, 0o644))
	require.NoError(t, h.r.ReleaseHost(ctx, "demo"))
	assert.Equal(t, "other", h.f.dir[users]["_proxy"][mark])
	require.NoError(t, h.r.ReleaseHost(ctx, "demo"))
	require.NoError(t, h.r.ReleaseHost(ctx, "other"))
	assert.Equal(t, []string{
		"-create /Users/_proxy " + mark + " other",
		"-create /Groups/_proxy " + mark + " other",
		"-delete /Users/_proxy",
		"-delete /Groups/_proxy",
	}, h.f.wrote)
	assert.Contains(t, h.f.dir[groups], "_spare")
	assert.Contains(t, h.f.dir[groups], "wheel")
}

// The mark names the product, which a tree under --root shares with the
// machine's installation: one's removal leaves the users and groups while
// launchd holds, or loads at boot, a job of the other's (#857).
func TestARemovalLeavesTheUsersAnotherTreesJobsRunAs(t *testing.T) {
	h := newHost(t)
	h.up(t)
	other := h.otherTree(t)
	h.f.wrote = nil

	// Its loaded jobs keep them, with no plist at boot among them.
	boot := filepath.Join(h.r.daemonDir, Label("demo", "killswitch")+".plist")
	plist, err := os.ReadFile(boot)
	require.NoError(t, err)
	require.NoError(t, os.Remove(boot))
	require.NoError(t, other.r.Down(ctx, other.cfg, ports.DownOptions{}))
	require.NoError(t, other.r.ReleaseHost(ctx, "demo"))
	assert.Empty(t, h.f.wrote, "a removal took the users of the other tree's running jobs")
	require.NoError(t, os.WriteFile(boot, plist, 0o644))
	// And so does its plist at boot, with none of its jobs loaded.
	require.NoError(t, h.r.Stop(ctx, h.cfg, nil, 0))
	require.NoError(t, other.r.ReleaseHost(ctx, "demo"))
	assert.Empty(t, h.f.wrote, "a removal took the users of the other tree's job at boot")
	assert.Equal(t, "demo", h.f.dir[users]["_proxy"][mark])

	require.NoError(t, h.r.Down(ctx, h.cfg, ports.DownOptions{}))
	require.NoError(t, other.r.ReleaseHost(ctx, "demo"))
	assert.NotContains(t, h.f.dir[users], "_proxy")
	assert.NotContains(t, h.f.dir[groups], "_proxy")
}

// A user or group the host has without the mark is used as it is, and a
// group the service names is the user's primary group when it is created.
func TestTheHostsOwnIdentityIsLeftAlone(t *testing.T) {
	h := newHost(t)
	require.NoError(t, h.r.identities(ctx, "demo",
		planOf(t, "  a: {program: {release: a}, user: root, group: wheel}\n  b: {program: {release: b}, user: _b, group: _spare}\n"), true))
	assert.Equal(t, []string{"_b", "root"}, slices.Sorted(maps.Keys(h.f.dir[users])), "only _b is created")
	assert.Equal(t, "499", h.f.dir[users]["_b"]["PrimaryGroupID"])
	assert.NotContains(t, h.f.dir[groups]["_spare"], mark)
	assert.NotContains(t, h.f.dir[users]["root"], mark)
}

// A missing name without the underscore is refused, by Validate before
// anything changes; a missing underscore name passes Validate unmade.
func TestAMissingIdentityWithoutTheUnderscoreIsRefused(t *testing.T) {
	h := newHost(t)
	_, err := h.r.Validate(ctx, h.cfg)
	require.NoError(t, err)
	assert.Empty(t, h.f.wrote)

	for services, want := range map[string]string{
		"  a: {program: {release: a}, user: proxy}\n":                `the service user "proxy" does not exist on this host`,
		"  a: {program: {release: a}, user: root, group: proxies}\n": `the service group "proxies" does not exist on this host`,
	} {
		err := h.r.identities(ctx, "demo", planOf(t, services), true)
		require.ErrorIs(t, err, domain.ErrValidation, services)
		assert.ErrorContains(t, err, want)
	}
	assert.Empty(t, h.f.wrote)
}

// A record the mark is on but no id, which a creation cut short left, is
// finished as the adapter's own.
func TestACreationCutShortIsFinished(t *testing.T) {
	h := newHost(t)
	h.f.dir[groups]["_proxy"] = map[string]string{mark: "demo"}
	h.up(t)
	assert.Equal(t, "498", h.f.dir[groups]["_proxy"]["PrimaryGroupID"])
	assert.Equal(t, "demo", h.f.dir[groups]["_proxy"][mark])
	assert.Equal(t, "498", h.f.dir[users]["_proxy"]["PrimaryGroupID"])
}

// Below 500, every id held, there is none to give.
func TestNoFreeIDIsAnError(t *testing.T) {
	h := newHost(t)
	for id := 1; id <= topID; id++ {
		h.f.dir[users]["u"+strconv.Itoa(id)] = map[string]string{"UniqueID": strconv.Itoa(id)}
	}
	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.ErrorContains(t, err, `no id below 500 is free for the service group "_proxy"`)
}

// A service that names no group runs as its user's primary group, so a user
// the adapter made earlier with a group keeps it and no other is made; an
// installation naming the user marks that group too.
func TestAUserNamedAloneKeepsItsPrimaryGroup(t *testing.T) {
	h := newHost(t)
	require.NoError(t, h.r.identities(ctx, "demo", planOf(t, "  a: {program: {release: a}, user: _a, group: _g}\n"), true))
	require.NoError(t, h.r.identities(ctx, "demo", planOf(t, "  a: {program: {release: a}, user: _a}\n"), true))
	require.NoError(t, h.r.identities(ctx, "other", planOf(t, "  a: {program: {release: a}, user: _a}\n"), true))
	assert.NotContains(t, h.f.dir[groups], "_a", "a group nothing runs as")
	assert.Equal(t, "demo,other", h.f.dir[groups]["_g"][mark])
	assert.Equal(t, "demo,other", h.f.dir[users]["_a"][mark])
}

// The host's identities are changed under one lock, so two installations
// applying at once cannot both take the same free id: a holder waits.
func TestIdentitiesWaitForTheHostLock(t *testing.T) {
	h := newHost(t)
	require.NoError(t, os.MkdirAll(h.r.daemonDir, 0o755))
	unlock, err := lock.Directory(h.r.daemonDir)
	require.NoError(t, err)
	short, cancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, h.r.Up(short, h.cfg, ports.UpOptions{}), domain.ErrInterrupted)
	require.ErrorIs(t, h.r.ReleaseHost(short, "demo"), domain.ErrInterrupted)
	assert.Empty(t, h.f.wrote)

	require.NoError(t, unlock())
	h.up(t)
	assert.Contains(t, h.f.dir[users], "_proxy")
}

// A user whose creation failed after some of its attributes were written is
// given the rest by the next Up, its id written last so that a record holding
// one is complete.
func TestAUserCutShortAfterItsFirstAttributesIsFinished(t *testing.T) {
	h := newHost(t)
	h.f.refuse["dscl UserShell"] = 1
	require.Error(t, h.r.Up(ctx, h.cfg, ports.UpOptions{}))
	delete(h.f.refuse, "dscl UserShell")
	h.up(t)
	assert.Equal(t, map[string]string{
		"UniqueID": "497", "PrimaryGroupID": "498", "RealName": "morzer service _proxy", "Password": "*",
		"UserShell": "/usr/bin/false", "NFSHomeDirectory": "/var/empty", "IsHidden": "1", mark: "demo",
	}, h.f.dir[users]["_proxy"])
}

// An installation that names a user the adapter made, with a group of its
// own, still claims the user's primary group: removing the installation that
// made both must not delete the group under a user another still names.
func TestAUserJoinedWithAGroupKeepsItsPrimaryGroup(t *testing.T) {
	h := newHost(t)
	require.NoError(t, h.r.identities(ctx, "demo", planOf(t, "  a: {program: {release: a}, user: _a}\n"), true))
	require.NoError(t, h.r.identities(ctx, "other", planOf(t, "  b: {program: {release: b}, user: _a, group: _g}\n"), true))
	require.NoError(t, h.r.ReleaseHost(ctx, "demo"))
	assert.Equal(t, "other", h.f.dir[groups]["_a"][mark])
	assert.Equal(t, "other", h.f.dir[groups]["_g"][mark])
	assert.Equal(t, h.f.dir[groups]["_a"]["PrimaryGroupID"], h.f.dir[users]["_a"]["PrimaryGroupID"])
}
