package launchd

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/domain"
)

func (h *host) check(t *testing.T, id string, stopped bool) (string, []string) {
	t.Helper()
	for _, c := range h.r.HostChecks(h.cfg, stopped) {
		if c.ID == id {
			passed, problems, _ := c.Run(ctx)
			return passed, problems
		}
	}
	t.Fatalf("no check %s", id)
	return "", nil
}

// Each service's user and group must exist; the check names the service.
func TestDoctorChecksEachIdentity(t *testing.T) {
	h := newHost(t)
	_, problems := h.check(t, "launchd.identities", false)
	assert.Empty(t, problems)

	h.r.ids = func(_ context.Context, user, _ string) (int, int, error) {
		return -1, -1, domain.ValidationError(nil, "the service user %q does not exist on this host", user)
	}
	_, problems = h.check(t, "launchd.identities", false)
	assert.Equal(t, []string{
		`service app: the service user "_proxy" does not exist on this host`,
		`service killswitch: the service user "_proxy" does not exist on this host`,
	}, problems)
	for _, c := range h.r.HostChecks(h.cfg, false) {
		assert.Equal(t, c.ID == "launchd.held", c.WarnOnly, c.ID)
	}
}

// What the services run must be there, and no other user may replace it.
func TestDoctorChecksWhatTheServicesRun(t *testing.T) {
	h := newHost(t)
	h.up(t)
	_, problems := h.check(t, "launchd.programs", false)
	assert.Empty(t, problems)

	require.NoError(t, os.Chmod(nativehost.ProgramsDir(h.paths), 0o777))
	_, problems = h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{nativehost.ProgramsDir(h.paths) + " is writable by every user"}, problems)
	require.NoError(t, os.Chmod(nativehost.ProgramsDir(h.paths), 0o755))

	program := h.job("app").path // the plist, which names the copy
	data, err := os.ReadFile(program)
	require.NoError(t, err)
	copied := filepath.Join(nativehost.ProgramsDir(h.paths), strings.Split(strings.Split(string(data), nativehost.ProgramsDir(h.paths)+"/")[1], "<")[0])
	require.NoError(t, os.Remove(copied))
	_, problems = h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{"service app runs " + copied + ", which is gone"}, problems)

	require.NoError(t, os.WriteFile(h.cfg.Files[0], []byte(xrayService), 0o644))
	h.r.platform, h.cfg.Images = darwinArm, map[string]string{"xray": "registry.example/xray@sha256:" + strings.Repeat("a", 64)}
	_, problems = h.check(t, "launchd.programs", false)
	assert.Contains(t, problems, "image xray has no payload for darwin/arm64 here")
}

// A store directory that cannot be read is a problem, not a pass: what is in
// it went unchecked.
func TestDoctorReportsAStoreItCannotRead(t *testing.T) {
	h := newHost(t)
	require.NoError(t, os.MkdirAll(filepath.Dir(nativehost.ProgramsDir(h.paths)), 0o755))
	require.NoError(t, os.Symlink(filepath.Base(nativehost.ProgramsDir(h.paths)), nativehost.ProgramsDir(h.paths)))
	_, problems := h.check(t, "launchd.programs", false)
	require.Len(t, problems, 1)
	assert.Contains(t, problems[0], "cannot check "+nativehost.ProgramsDir(h.paths))
}

// What is under the directories counts too: a copy another user could
// write, and a service whose record no longer says what it runs.
func TestDoctorLooksUnderTheDirectories(t *testing.T) {
	h := newHost(t)
	h.up(t)
	copies, err := filepath.Glob(filepath.Join(nativehost.ProgramsDir(h.paths), "sha256-*", "*"))
	require.NoError(t, err)
	require.NotEmpty(t, copies)
	require.NoError(t, os.Chmod(copies[0], 0o777))
	_, problems := h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{copies[0] + " is writable by every user"}, problems, "named once, by the walk and as a program")
	require.NoError(t, os.Chmod(copies[0], 0o755))

	require.NoError(t, os.Remove(h.r.manager(h.cfg).recordPath("app")))
	_, problems = h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{"service app has no record of what it runs"}, problems)
}

func TestReplaceableAcceptsAStickyDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sticky")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o777|os.ModeSticky))
	assert.Empty(t, replaceable(dir))
	require.NoError(t, os.Chmod(dir, 0o775))
	got := replaceable(dir)
	require.Len(t, got, 1)
	assert.Contains(t, got[0], dir+" is writable by group ")
}

// A label the operator disabled warns, unless `morzer stop` holds the
// installation, which disabled it.
func TestDoctorNamesAHeldService(t *testing.T) {
	h := newHost(t)
	h.up(t)
	_, problems := h.check(t, "launchd.held", false)
	assert.Empty(t, problems)

	h.f.disabled[Label("demo", "app")] = true
	_, problems = h.check(t, "launchd.held", false)
	assert.Equal(t, []string{"service app is disabled (launchctl disable system/dev.morzer.demo.app), so apply leaves it as it is"}, problems)
	passed, problems := h.check(t, "launchd.held", true)
	assert.Empty(t, problems)
	assert.Contains(t, passed, "held by morzer")
}

// Past shownUnder, what is under a directory is counted, not named.
func TestReplaceableCountsWhatItDoesNotName(t *testing.T) {
	dir := t.TempDir()
	for i := range shownUnder + 2 {
		path := filepath.Join(dir, fmt.Sprintf("f%02d", i))
		require.NoError(t, os.WriteFile(path, nil, 0o644))
		require.NoError(t, os.Chmod(path, 0o666))
	}
	got := replaceable(dir)
	require.Len(t, got, shownUnder+1)
	assert.Equal(t, "and 2 more under "+dir, got[shownUnder])
}
