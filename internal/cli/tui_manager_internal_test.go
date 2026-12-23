package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	managerfeed "github.com/morzecrew/morzer/internal/adapters/managerfeed/github"
	"github.com/morzecrew/morzer/internal/cli/restart"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// standinEnv makes this test binary the console's child: the console runs
// os.Executable, which under test is this binary.
const standinEnv = "MORZER_TEST_STANDIN"

func TestMain(m *testing.M) {
	if os.Getenv(standinEnv) != "" {
		// What it was given, on stderr as a command's narration, and an
		// envelope that passes.
		fmt.Fprintln(os.Stderr, strings.Join(os.Args[1:], " "))
		fmt.Println(`{"ok":true}`)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// feed is a release feed that answers Newest and counts the asking.
type feed struct {
	newest string
	err    error
	asked  int
}

func (f *feed) Newest(context.Context, string, string) (newest, installable ports.ManagerRelease, err error) {
	f.asked++
	if f.err != nil {
		return newest, installable, f.err
	}
	r := ports.ManagerRelease{Version: domain.MustParseVersion(f.newest)}
	return r, r, nil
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
	// Pasted into a shell, it turns it on where the console looked: this root, and one
	// installation where there are several.
	turnOn := func(product string) string {
		return "morzer " + domain.ShellQuote("--root="+c.app.Flags.root) + " --product=" + product + " config set manager.check=true"
	}
	addWiki := func() {
		wiki := domain.PathsUnder(c.app.Flags.root, "wiki")
		require.NoError(t, os.MkdirAll(wiki.EtcDir, 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(wiki.EtcDir, domain.InstallationFileName), []byte("product: wiki\n"), 0o600))
		require.NoError(t, state.New(wiki).SaveInstallation(ctx, domain.Installation{Product: "wiki", ID: "inst_wiki"}))
	}
	found, err := c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{NotAsked: true, TurnOn: turnOn("demo")}, found)
	assert.Zero(t, f.asked, "GitHub was asked unprompted")

	found, err = c.checkManager(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{Newer: "0.27.0", TurnOn: turnOn("demo")}, found, "asked, it is still nobody's setting")
	assert.Equal(t, 1, f.asked)

	f = &feed{newest: "0.27.0"}
	c = managerScopes(t, true, f)
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{Newer: "0.27.0", AskedBy: []string{"demo"}}, found)

	f = &feed{err: errors.New("no network")}
	c = managerScopes(t, true, f)
	found, err = c.checkManager(ctx, false)
	require.Error(t, err)
	assert.Equal(t, tty.ManagerFound{AskedBy: []string{"demo"}}, found, "who has it on is known all the same")

	f = &feed{newest: "0.27.0"}
	c = managerScopes(t, true, f)
	require.NoError(t, os.WriteFile(domain.PathsUnder(c.app.Flags.root, "demo").InstallationState(), []byte("{"), 0o600))
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{NotAsked: true, Unread: []string{"demo"}, TurnOn: turnOn("demo")}, found, "a setting not read is not one that is off")
	assert.Zero(t, f.asked)
	addWiki()
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, turnOn("wiki"), found.TurnOn, "one this user can read, where there is one")

	// What cannot be looked into may be an installation, or none: said, never named.
	require.NoError(t, os.RemoveAll(filepath.Join(c.app.Flags.root, "etc")))
	require.NoError(t, os.WriteFile(filepath.Join(c.app.Flags.root, "etc"), nil, 0o600))
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{NotAsked: true, Partial: true}, found)

	f = &feed{newest: "0.26.0"}
	c = managerScopes(t, true, f)
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Empty(t, found.Newer, "up to date")
	addWiki()
	found, err = c.checkManager(ctx, false)
	require.NoError(t, err)
	assert.Equal(t, tty.ManagerFound{AskedBy: []string{"demo"}}, found, "on for one is on: there is nothing to turn on")
}

// The console's check offers morzer's update to the newest release this
// platform has an archive for, past a newer one built without it (#825): its
// review would refuse that one.
func TestTheConsoleOffersTheNewestReleaseForThisPlatform(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = fmt.Fprintf(w, `[{"tag_name":"v0.28.0","assets":[{"name":%q}]},{"tag_name":"v0.27.0","assets":[{"name":%q}]}]`,
			ports.ManagerArchiveFor(domain.MustParseVersion("0.28.0"), runtime.GOOS, "nonesuch"),
			ports.ManagerArchive(domain.MustParseVersion("0.27.0")))
	}))
	t.Cleanup(srv.Close)
	ctx := context.Background()
	c := managerScopes(t, false, nil)
	c.machine.ManagerFeed = managerfeed.At(srv.URL, srv.URL, srv.Client())
	asRoot(t)

	found, err := c.checkManager(ctx, true)
	require.NoError(t, err)
	assert.Equal(t, "0.27.0", found.Newer)
	assert.Equal(t, []string{"self-update", "--to=0.27.0"}, c.managerActions(ctx)[0].Args)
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
			effectiveUID = func() int { return fakeUser }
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

// Rows 1, 12 and 39: morzer's update is reviewed by its own dry run and run
// as the console's child, both as this executable with --root alone, under
// sudo -n where the binary's directory is root's; an update the allowlist
// does not offer is neither.
func TestMorzersUpdateIsReviewedAndRunAsOffered(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	ctx := context.Background()
	c := managerScopes(t, false, &feed{newest: "0.27.0"})
	_, err := c.checkManager(ctx, true)
	require.NoError(t, err)
	effectiveUID = func() int { return fakeUser }
	writable = func(dir string) bool { return dir != filepath.Dir(c.machine.ManagerPath) }

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sudo"), []byte(fakeSudo), 0o700)) //nolint:gosec // a stand-in
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cached"), nil, 0o600))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_SUDO", dir)
	t.Setenv(standinEnv, "1")
	exe, err := os.Executable()
	require.NoError(t, err)
	calls := func() string {
		b, _ := os.ReadFile(filepath.Join(dir, "calls")) //nolint:gosec // the stand-in's
		return string(b)
	}
	// Opened with --config, whose tree the update locks.
	c.app.Flags.configDir = domain.PathsUnder(c.app.Flags.root, "demo").InstallationFile()
	root := "--root=" + c.app.Flags.root + " --config=" + c.app.Flags.configDir
	act := c.act()

	_, err = act.Review(ctx, "", tty.ConsoleAction{Args: []string{"self-update", "--to=0.28.0"}})
	require.ErrorContains(t, err, "not an action the console offers")
	assert.Empty(t, calls(), "nothing ran")

	review, err := act.Review(ctx, "", tty.ConsoleAction{Args: []string{"self-update", "--to=0.27.0"}})
	require.NoError(t, err)
	assert.True(t, review.Passed, review.Plan)
	assert.Equal(t, "-n "+exe+" "+root+" --dry-run --json --verbose self-update --to=0.27.0\n", calls(), "the dry run is sudo -n too")

	run, err := act.Run(ctx, "", review)
	require.NoError(t, err)
	require.NoError(t, run.Wait())
	t.Cleanup(func() { _ = os.Remove(run.Result); _ = os.Remove(run.Stream) })
	assert.Contains(t, calls(), "-n "+exe+" "+root+" --json --verbose self-update --to=0.27.0\n", "the run is sudo -n")
}

// self-update locks every installation under the console's tree, so the
// update is run in that tree, and under sudo where any of them is root's:
// one --config does not name, or one this user cannot read. Never in a
// user's tree, which root does not have.
func TestMorzersUpdateRunsInTheConsolesTree(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	ctx := context.Background()
	effectiveUID = func() int { return fakeUser }
	checked := func(t *testing.T) *consoleScopes {
		t.Helper()
		c := managerScopes(t, false, &feed{newest: "0.27.0"})
		_, err := c.checkManager(ctx, true)
		require.NoError(t, err)
		return c
	}

	t.Run("one --config names, beside one that is root's", func(t *testing.T) {
		c := checked(t)
		root := c.app.Flags.root
		wiki := domain.PathsUnder(root, "wiki")
		require.NoError(t, os.MkdirAll(wiki.EtcDir, 0o750))
		require.NoError(t, os.WriteFile(wiki.InstallationFile(), []byte("product: wiki\n"), 0o600))
		c.app.Flags.configDir = domain.PathsUnder(root, "demo").InstallationFile()
		c.machine.Paths, c.only = domain.PathsUnder(root, "demo"), "demo"
		writable = func(dir string) bool { return dir != wiki.VarDir }
		a := c.managerActions(ctx)[0]
		assert.True(t, a.Sudo, "wiki's locks are root's")
		assert.False(t, a.SudoReview, "the dry run takes no lock")
		assert.Contains(t, a.Line, " --config="+c.app.Flags.configDir+" self-update", "the tree --config names")
	})
	t.Run("one this user cannot read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads every directory")
		}
		c := checked(t)
		locked := domain.PathsUnder(c.app.Flags.root, "locked")
		require.NoError(t, os.MkdirAll(locked.EtcDir, 0o750))
		require.NoError(t, os.Chmod(locked.EtcDir, 0))
		t.Cleanup(func() { _ = os.Chmod(locked.EtcDir, 0o750) })
		writable = func(string) bool { return true }
		assert.True(t, c.managerActions(ctx)[0].Sudo)
	})
	t.Run("a tree this user cannot list", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads every directory")
		}
		c := checked(t)
		etc := filepath.Join(c.app.Flags.root, "etc")
		require.NoError(t, os.Chmod(etc, 0))
		t.Cleanup(func() { _ = os.Chmod(etc, 0o750) })
		writable = func(string) bool { return true }
		assert.True(t, c.managerActions(ctx)[0].Sudo, "root can list what this user cannot")
	})
	t.Run("a user's tree", func(t *testing.T) {
		c := checked(t)
		c.machine.Paths = domain.UserPaths(t.TempDir(), t.TempDir(), "morzer")
		writable = func(string) bool { return false }
		a := c.managerActions(ctx)[0]
		assert.False(t, a.Sudo, "root would hold none of this user's locks")
		assert.False(t, a.SudoReview)
	})
}

// The console never runs, as root, a binary someone other than root and its
// own user could replace: they would choose what runs as root.
func TestAReplaceableBinaryIsNotRunWithSudo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root owns what it checks against")
	}
	dir := t.TempDir()
	require.NoError(t, os.Chmod(dir, 0o777)) //nolint:gosec // the layout under test
	exe := filepath.Join(dir, "morzer")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\n"), 0o755)) //nolint:gosec // as above
	ctx := context.Background()
	_, err := dryRun(ctx, exe, nil, []string{"update"}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not run with sudo, since")
	_, err = started(ctx, exe, nil, []string{"update"}, true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not run with sudo, since")
}

// A directory under etc that this user cannot open may hold an installation: the
// console does not say none has manager.check on.
func TestADirectoryNotLookedIntoLeavesTheConsentOpen(t *testing.T) {
	c := managerScopes(t, false, &feed{newest: "0.27.0"})
	closed := domain.PathsUnder(c.app.Flags.root, "closed").EtcDir
	require.NoError(t, os.MkdirAll(closed, 0o750))
	// Its marker cannot be looked at, whoever runs the test: a link to itself.
	marker := filepath.Join(closed, domain.InstallationFileName)
	if err := os.Symlink(marker, marker); err != nil {
		t.Skipf("no symbolic links here: %v", err)
	}
	found, err := c.checkManager(context.Background(), false)
	require.NoError(t, err)
	assert.True(t, found.NotAsked)
	assert.True(t, found.Partial)
	assert.Empty(t, found.Unread)
}
