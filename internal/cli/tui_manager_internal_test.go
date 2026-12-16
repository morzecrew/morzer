package cli

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/cli/restart"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// feed is a release feed that answers Newest and counts the asking.
type feed struct {
	newest string
	err    error
	asked  int
}

func (f *feed) Newest(context.Context) (ports.ManagerRelease, error) {
	f.asked++
	if f.err != nil {
		return ports.ManagerRelease{}, f.err
	}
	return ports.ManagerRelease{Version: domain.MustParseVersion(f.newest)}, nil
}

func (f *feed) Download(context.Context, domain.Version, string) error { return errors.New("not here") }

// managerScopes is a console on a machine under root with one installation,
// demo, whose manager.check is consent, running morzer 0.26.0 from bin.
func managerScopes(t *testing.T, consent bool, f *feed) *consoleScopes {
	t.Helper()
	root := t.TempDir()
	bin := filepath.Join(t.TempDir(), "bin")
	require.NoError(t, os.MkdirAll(bin, 0o755))
	machine := &ops.Deps{
		Paths:          domain.PathsUnder(root, "morzer"),
		StateFor:       func(p domain.Paths) ports.StateStore { return state.New(p) },
		ManagerFeed:    f,
		ManagerVersion: domain.MustParseVersion("0.26.0"),
		ManagerPath:    filepath.Join(bin, "morzer"),
	}
	demo := domain.PathsUnder(root, "demo")
	require.NoError(t, os.MkdirAll(demo.EtcDir, 0o750))
	// What the listing finds an installation by.
	require.NoError(t, os.WriteFile(filepath.Join(demo.EtcDir, domain.InstallationFileName), []byte("product: demo\n"), 0o600))
	inst := domain.Installation{Product: "demo", ID: "inst_demo"}
	inst.Update.ManagerCheck = consent
	require.NoError(t, state.New(demo).SaveInstallation(context.Background(), inst))
	app := &App{}
	app.Flags.root = root
	return &consoleScopes{app: app, machine: machine}
}

// Row 34: unasked, the console asks GitHub only where an installation has
// manager.check on (spec 0046 decision 2); asked, it asks.
func TestTheConsoleAsksForANewerMorzerOnlyWithConsent(t *testing.T) {
	ctx := context.Background()

	f := &feed{newest: "0.27.0"}
	c := managerScopes(t, false, f)
	found, err := c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.True(t, found.NotAsked)
	assert.Zero(t, f.asked, "GitHub was asked unprompted")

	found, err = c.checkManager(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, "0.27.0", found.Newer)
	assert.Equal(t, 1, f.asked)

	f = &feed{newest: "0.27.0"}
	c = managerScopes(t, true, f)
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{Newer: "0.27.0"}, found)

	f = &feed{newest: "0.26.0"}
	c = managerScopes(t, true, f)
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Empty(t, found.Newer, "up to date")
}

// Rows 32, 34 and 39: self-update is offered only once a check found a newer
// morzer, to that release by name, for no installation, under sudo where the
// binary's directory or an installation's state is not the console's user's.
func TestMorzersUpdateIsOfferedOnceACheckFoundIt(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	ctx := context.Background()
	c := managerScopes(t, false, &feed{newest: "0.27.0"})
	asRoot(t)
	assert.Empty(t, c.managerActions(ctx), "nothing before a check")
	_, err := c.checkManager(ctx, true)
	require.NoError(t, err)

	actions := c.managerActions(ctx)
	require.Len(t, actions, 1)
	a := actions[0]
	assert.Equal(t, []string{"self-update", "--to=0.27.0"}, a.Args, "the release found, by name")
	assert.Equal(t, "morzer --root="+c.app.Flags.root+" self-update --to=0.27.0", a.Line, "--root alone, no installation's scope")
	assert.False(t, a.Sudo)
	assert.False(t, a.SudoReview)

	for _, tc := range []struct {
		name           string
		bin, var_      bool
		sudo, sudoPlan bool
	}{
		{"a user who can write both", true, true, false, false},
		{"a directory the user cannot write", false, true, true, true},
		{"an installation's state the user cannot write", true, false, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effectiveUID = func() int { return 1000 }
			writable = func(dir string) bool {
				if dir == filepath.Dir(c.machine.ManagerPath) {
					return tc.bin
				}
				return tc.var_
			}
			a := c.managerActions(ctx)[0]
			assert.Equal(t, tc.sudo, a.Sudo)
			assert.Equal(t, tc.sudoPlan, a.SudoReview, "row 39: the dry run takes no lock")
			if tc.sudo {
				assert.Contains(t, a.Line, "sudo morzer")
			}
		})
	}
}

// A self-update's review stands on its line: an installation that changed
// since does not void it, a line that changed does.
func TestMorzersUpdateIsVoidedOnlyByItsLine(t *testing.T) {
	a := tty.ConsoleAction{Args: []string{"self-update", "--to=0.27.0"}, Line: "morzer self-update --to=0.27.0"}
	review := tty.ConsoleReview{Action: a, Passed: true}
	require.NoError(t, voided(review, ops.Status{InstallationID: "inst_other"}, a))
	moved := a
	moved.Line = "sudo " + a.Line
	assert.ErrorContains(t, voided(review, ops.Status{}, moved), "not the one reviewed")
}

// Row 35: the console reads where it restarted from once, and unsets it, so
// no command it starts sees it.
func TestTheResumeIsReadOnceAndUnset(t *testing.T) {
	t.Setenv(restart.Env, "demo/rel")
	app := &App{}
	app.Flags.json = true
	_ = app.console(context.Background(), domain.FleetRoster{})
	_, set := os.LookupEnv(restart.Env)
	assert.False(t, set)
}
