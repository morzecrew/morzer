package launchd

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

	require.NoError(t, os.Chmod(programsDir(h.paths), 0o777))
	_, problems = h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{programsDir(h.paths) + " is writable by its group and every user"}, problems)
	require.NoError(t, os.Chmod(programsDir(h.paths), 0o755))

	program := h.job("app").path // the plist, which names the copy
	data, err := os.ReadFile(program)
	require.NoError(t, err)
	copied := filepath.Join(programsDir(h.paths), strings.Split(strings.Split(string(data), programsDir(h.paths)+"/")[1], "<")[0])
	require.NoError(t, os.Remove(copied))
	_, problems = h.check(t, "launchd.programs", false)
	assert.Equal(t, []string{"service app runs " + copied + ", which is gone"}, problems)

	require.NoError(t, os.WriteFile(h.cfg.Files[0], []byte(xrayService), 0o644))
	h.r.platform, h.cfg.Images = darwinArm, map[string]string{"xray": "registry.example/xray@sha256:" + strings.Repeat("a", 64)}
	_, problems = h.check(t, "launchd.programs", false)
	assert.Contains(t, problems, "image xray has no payload for darwin/arm64 here")
}

func TestReplaceableAcceptsAStickyDirectory(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "sticky")
	require.NoError(t, os.Mkdir(dir, 0o755))
	require.NoError(t, os.Chmod(dir, 0o777|os.ModeSticky))
	assert.Empty(t, replaceable(dir))
	require.NoError(t, os.Chmod(dir, 0o775))
	assert.Equal(t, []string{dir + " is writable by its group"}, replaceable(dir))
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
