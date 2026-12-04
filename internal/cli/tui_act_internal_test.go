package cli

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

func version(t *testing.T, s string) domain.Version {
	t.Helper()
	v, err := domain.ParseVersion(s)
	require.NoError(t, err)
	return v
}

// T12: the argv is the allowlist's. A target with spaces, shell syntax or a
// leading dash is one literal argument, and no action carries an override.
func TestTheConsolesArgvComesFromTheAllowlistAlone(t *testing.T) {
	status := ops.Status{CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0"), Digest: "sha256:aa"}}
	services := []ports.ServiceState{{Name: "web"}, {Name: "a b; rm -rf $HOME"}, {Name: "-x"}, {Name: "web"}, {Name: ""}}
	releases := []ops.ReleaseEntry{
		{Version: version(t, "1.1.0")}, {Version: version(t, "1.2.0"), Current: true}, {Version: version(t, "1.3.0")},
	}
	scope := []string{"--root=/srv/m", "--product=demo"}

	got := actionsFor(status, services, releases, scope)
	var labels [][]string
	for _, a := range got {
		labels = append(labels, append([]string{a.Label}, a.Args...))
		for _, arg := range a.Args {
			for _, flag := range []string{"--yes", "--force", "--skip-backup", "--wait", "--resume"} {
				assert.NotContains(t, arg, flag)
			}
		}
	}
	assert.Equal(t, [][]string{
		{"backup", "backup"},
		{"restart -x", "restart", "--", "-x"},
		{"restart a b; rm -rf $HOME", "restart", "--", "a b; rm -rf $HOME"},
		{"restart web", "restart", "--", "web"},
		{"update to 1.3.0", "update", "--to=1.3.0"},
		{"rollback to 1.1.0", "rollback", "--to=1.1.0"},
	}, labels)
	assert.Equal(t, `morzer --root=/srv/m --product=demo restart -- "a b; rm -rf $HOME"`, got[2].Line,
		"shown as a shell would need it, though no shell runs it")

	assert.Empty(t, actionsFor(ops.Status{}, services, releases, scope), "nothing installed, nothing to do")
}

// The command is the running executable, by its path, with the scope and the
// action's arguments as its argv: no shell is between.
func TestTheDelegatedCommandIsThisExecutableWithNoShell(t *testing.T) {
	cmd := delegated("/opt/morzer/bin/morzer", []string{"--product=demo"}, []string{"restart", "--", "a b;c"})
	assert.Equal(t, "/opt/morzer/bin/morzer", cmd.Path)
	assert.Equal(t, []string{"/opt/morzer/bin/morzer", "--product=demo", "restart", "--", "a b;c"}, cmd.Args)
}

// T12: an action the allowlist does not name now is refused, whatever the
// console was told.
func TestAnActionTheAllowlistDoesNotNameIsRefused(t *testing.T) {
	offered := []tty.ConsoleAction{{Args: []string{"backup"}}}
	assert.NoError(t, offeredAction(offered, "demo", tty.ConsoleAction{Args: []string{"backup"}}))
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"never offered", []string{"remove", "--force"}},
		{"an offered command with a flag", []string{"backup", "--skip-backup"}},
		{"out of the allowlist", []string{"restore", "b1"}},
		{"no command", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := offeredAction(offered, "demo", tty.ConsoleAction{Args: tc.args})
			assert.ErrorContains(t, err, "is not an action the console offers for demo now")
		})
	}
}

// T12, T13: a review is voided by any change to what it was planned against,
// and says which.
func TestAReviewIsVoidedByAChangeToItsInstallation(t *testing.T) {
	base := ops.Status{
		InstallationID: "inst_1",
		CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0"), Digest: "sha256:aa"},
	}
	was := identityOf(base)
	assert.Empty(t, changed(was, identityOf(base)))

	other := base
	other.InstallationID = "inst_2"
	assert.Equal(t, "the installation changed", changed(was, identityOf(other)))

	moved := base
	moved.CurrentRelease = &domain.ReleaseRecord{Version: version(t, "1.2.0"), Digest: "sha256:bb"}
	assert.Equal(t, "its current release changed", changed(was, identityOf(moved)))

	staged := base
	staged.StagedRelease = &domain.UpdateCandidate{Version: version(t, "1.3.0")}
	assert.Equal(t, "its staged release changed", changed(was, identityOf(staged)))

	locked := base
	locked.LockHeldBy = &ports.LockOwner{PID: 7, OperationID: "op", Type: "update"}
	assert.Equal(t, "its lock changed", changed(was, identityOf(locked)))

	stopped := base
	stopped.Stopped = &domain.Stop{}
	assert.Equal(t, "whether it is stopped changed", changed(was, identityOf(stopped)))
}

// The review is the command's own run with --dry-run after the scope: what it
// prints is the plan, a non-zero exit a refusal, and one that cannot start an
// error. A shell stands in for the executable, taking the scope as its script.
func TestTheReviewIsTheCommandsOwnDryRun(t *testing.T) {
	plan, passed, err := dryRun(t.Context(), "/bin/sh", []string{"-c", `echo "planned $0"`}, nil)
	require.NoError(t, err)
	assert.True(t, passed)
	assert.Equal(t, "planned --dry-run\n", plan)

	plan, passed, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "echo refused >&2; exit 4"}, nil)
	require.NoError(t, err, "a refusal is a review, not an error")
	assert.False(t, passed)
	assert.Equal(t, "refused\n", plan)

	// Not the console's terminal, which holds the operator's keys: a prompt
	// finds nothing to read and does not wait.
	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, _ = w.WriteString("y\n")
	require.NoError(t, w.Close())
	stdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = stdin; _ = r.Close() })
	plan, _, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "read line && echo answered || echo nothing to read"}, nil)
	require.NoError(t, err)
	assert.Equal(t, "nothing to read\n", plan)

	_, _, err = dryRun(t.Context(), "/nonexistent/morzer", nil, nil)
	assert.ErrorContains(t, err, "the dry run did not start")

	plan, _, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "head -c 70000 /dev/zero | tr '\\0' x"}, nil)
	require.NoError(t, err)
	assert.Equal(t, consolePlanLimit, strings.Count(plan, "x"))
	assert.True(t, strings.HasSuffix(plan, "(cut at 64 KiB)"))
}

// The command names the installation as the console was opened on it.
func TestTheDelegatedCommandKeepsTheConsolesScope(t *testing.T) {
	c := &consoleScopes{app: &App{}}
	c.app.Flags.root = "/srv/m"
	assert.Equal(t, []string{"--root=/srv/m", "--product=demo"}, c.scopeArgs()("demo"))
	assert.Equal(t, []string{"--root=/srv/m", "--product=wiki"}, c.scopeArgs()("wiki"))

	c.app.Flags.configDir = "/srv/m/etc/demo/installation.yaml"
	assert.Equal(t, []string{"--root=/srv/m", "--config=/srv/m/etc/demo/installation.yaml"}, c.scopeArgs()("demo"))
}
