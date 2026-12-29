package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// asRoot runs a test as root, so no line it builds starts with sudo.
func asRoot(t *testing.T) {
	t.Helper()
	uid := effectiveUID
	t.Cleanup(func() { effectiveUID = uid })
	effectiveUID = func() int { return 0 }
}

// T7: for a table of answers, the setup's argv is the line the CLI wizard
// prints for the same InitOptions, after the console's --root: one token list
// (p4#2). It carries the new product and never --config. The lines are
// golden-filed, a selected runtime among them.
func TestSetupBuildsTheCommandTheWizardPrints(t *testing.T) {
	asRoot(t)
	defaults := func(o ops.InitOptions) ops.InitOptions {
		o.InstallUnits, o.GenerateSecrets = true, true
		return o
	}
	scope := []string{"--root=/srv/m"}
	var lines []string
	for _, o := range []ops.InitOptions{
		defaults(ops.InitOptions{Product: "demo", ReleasePath: "./bundle", Profiles: []string{"embedded"},
			Runtime: "quadlet", Domains: []string{"demo.example", "www.demo.example"}, RecoveryRecipient: "age1vm6ncva"}),
		defaults(ops.InitOptions{Product: "wiki", ReleasePath: "registry.example/wiki:1.2", Runtime: "docker", NoRecoveryKey: true}),
		defaults(ops.InitOptions{Product: "odd", ReleasePath: "/srv/bundles/it's here", Domains: []string{"-dash.example"}, NoRecoveryKey: true}),
	} {
		action, err := setupAction(tty.SetupAnswers{Kind: tty.SetupNew, Init: o}, scope, domain.PathsUnder("/srv/m", ""))
		require.NoError(t, err)
		printed := strings.ReplaceAll(EquivalentCommand(o), " \\\n    ", " ")
		assert.Equal(t, strings.Replace(printed, "morzer init", "morzer --root=/srv/m init", 1), action.Line,
			"the setup's line is not the wizard's for the same options")
		assert.Equal(t, append([]string{"init"}, initArgs(o)...), action.Args)
		assert.Contains(t, action.Args, "--product="+o.Product)
		assert.NotContains(t, action.Line, "--config")
		assert.True(t, action.Setup)
		lines = append(lines, action.Line)
	}

	join, err := setupAction(tty.SetupAnswers{Kind: tty.SetupJoin, Init: defaults(ops.InitOptions{
		Product: "edge", ReleasePath: "./bundle", Runtime: "quadlet", NoRecoveryKey: true,
		SyncTarget: "git+ssh://git@git.example/fleet.git", SyncRecipient: "age1authority",
	})}, scope, domain.PathsUnder("/srv/m", ""))
	require.NoError(t, err)
	exported, err := setupAction(tty.SetupAnswers{Kind: tty.SetupExport, Export: "/srv/wiki.export", Identity: "/root/recovery.key"},
		scope, domain.PathsUnder("/srv/m", ""))
	require.NoError(t, err)
	backedUp, err := setupAction(tty.SetupAnswers{Kind: tty.SetupBackup, Identity: "/root/recovery.key", Backup: "-01K2",
		Target: "s3://backups.example/wiki", CredentialsFile: "/root/s3.env"}, scope, domain.PathsUnder("/srv/m", ""))
	require.NoError(t, err)
	lines = append(lines, join.Line, exported.Line, backedUp.Line)
	assert.Equal(t, "-01K2", backedUp.Args[len(backedUp.Args)-1], "an id that starts with a dash stays an id")
	assert.Equal(t, "--", backedUp.Args[len(backedUp.Args)-2])

	got := strings.Join(lines, "\n") + "\n"
	assert.Contains(t, got, "--runtime=quadlet")
	path := filepath.Join("testdata", "console_setup.golden")
	if os.Getenv("MORZER_UPDATE_GOLDEN") != "" {
		require.NoError(t, os.MkdirAll("testdata", 0o755))
		require.NoError(t, os.WriteFile(path, []byte(got), 0o600))
	}
	want, err := os.ReadFile(path)
	require.NoError(t, err, "missing golden file; run with MORZER_UPDATE_GOLDEN=1")
	assert.Equal(t, string(want), got, "%s changed; review the diff and rerun with MORZER_UPDATE_GOLDEN=1", path)
}

// A name init would refuse is refused as it is typed, with init's reason.
func TestSetupRefusesAProductNameInitWould(t *testing.T) {
	asRoot(t)
	_, err := setupAction(tty.SetupAnswers{Kind: tty.SetupNew, Init: ops.InitOptions{Product: "../etc"}}, nil, domain.PathsUnder("/srv/m", ""))
	require.Error(t, err)
}

// Spec 0085 decision 2: an address with a login in it makes no command, the refusal
// quotes no part of it, and says where the login goes instead.
func TestSetupTakesNoLoginInAnAddress(t *testing.T) {
	asRoot(t)
	made := func(kind tty.SetupKind, release, repository, target string) (tty.ConsoleAction, error) {
		return setupAction(tty.SetupAnswers{Kind: kind, Target: target, Identity: "/root/recovery.key",
			Init: ops.InitOptions{Product: "demo", ReleasePath: release, SyncTarget: repository, NoRecoveryKey: true}},
			nil, domain.PathsUnder("/srv/m", ""))
	}
	for _, tc := range []struct {
		name                        string
		kind                        tty.SetupKind
		release, repository, target string
		says                        string
	}{
		{"a release's password", tty.SetupNew, "https://u:pw@downloads.example/demo.tar.zst", "", "", "carries a login, which the command would show: leave it out, and give it to `morzer init` with --source-secret-file"},
		{"a release's token", tty.SetupNew, "HTTPS://pw@downloads.example/demo.tar.zst", "", "", "with --source-secret-file"},
		{"a registry's password", tty.SetupNew, "oci://u:pw@registry.example/demo:1", "", "", "`docker login`"},
		{"a release that does not parse", tty.SetupNew, "https://u:pw%@downloads.example/demo", "", "", "may carry a login: write it without one, and give it to `morzer init` with --source-secret-file"},
		{"a release with no host", tty.SetupNew, "https:///u:pw@downloads.example/demo", "", "", "may carry a login"},
		{"a registry's token", tty.SetupNew, "oci://pw@registry.example/demo:1", "", "", "`docker login`"},
		{"a release with no slashes", tty.SetupNew, "https:u:pw@downloads.example/demo", "", "", "may carry a login: write it without one, and give it to `morzer init` with --source-secret-file"},
		{"a release with one slash", tty.SetupNew, "https:/u:pw@downloads.example/demo", "", "", "may carry a login"},
		{"a release with no scheme", tty.SetupNew, "u:pw@downloads.example/demo", "", "", "may carry a login"},
		{"a repository's token", tty.SetupJoin, "./bundle", "git+https://pw@git.example/fleet.git", "", "put it in the secret sync.credentials names"},
		{"a repository's password over ssh", tty.SetupJoin, "./bundle", "git+ssh://git:pw@git.example/fleet.git", "", "put the SSH private key and known_hosts in the secret sync.credentials names"},
		{"a target's keys", tty.SetupBackup, "", "", "s3://u:pw@backups.example/demo", "put it in the credentials file"},
		{"a target's password over ssh", tty.SetupBackup, "", "", "ssh://backup:pw@store.example/srv", "put the SSH private key and known_hosts in the credentials file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			action, err := made(tc.kind, tc.release, tc.repository, tc.target)
			require.ErrorContains(t, err, tc.says)
			assert.NotContains(t, err.Error(), "pw")
			assert.Empty(t, action.Line)
		})
	}
	for _, tc := range []struct {
		name                        string
		kind                        tty.SetupKind
		release, repository, target string
	}{
		{"a version in a file's name", tty.SetupNew, "https://downloads.example/demo@1.2.tar.zst", "", ""},
		{"a digest", tty.SetupNew, "oci://registry.example/demo@sha256:0a", "", ""},
		{"a path", tty.SetupNew, "bundles/demo@1.2", "", ""},
		{"a path like a login", tty.SetupNew, "./demo:1@2.tar.zst", "", ""},
		{"a repository's user", tty.SetupJoin, "./bundle", "git+ssh://git@git.example/fleet.git", ""},
		{"a target's user", tty.SetupBackup, "", "", "ssh://backup@store.example/srv"},
	} {
		t.Run(tc.name+" is taken", func(t *testing.T) {
			_, err := made(tc.kind, tc.release, tc.repository, tc.target)
			assert.NoError(t, err)
		})
	}
}

// Decision 12 for setup (p4#9): sudo where the console is not root and cannot
// write the nearest directory on the way to the new installation's var
// directory; never in the user's own tree.
func TestSetupAddsSudoWhereTheNewInstallationNeedsRoot(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	root := t.TempDir()
	system := domain.PathsUnder(root, "demo")
	var asked []string
	writable = func(dir string) bool { asked = append(asked, dir); return false }

	effectiveUID = func() int { return fakeUser }
	assert.True(t, setupNeedsSudo(system))
	assert.Equal(t, []string{root}, asked, "the nearest directory that exists is the one asked about")

	writable = func(string) bool { return true }
	assert.False(t, setupNeedsSudo(system), "a --root the user can write needs none")
	user := domain.UserPaths(root+"/data", root+"/run", "morzer")
	assert.False(t, setupNeedsSudo(user.For("demo")), "the user's own tree needs none")
	own, err := setupAction(tty.SetupAnswers{Kind: tty.SetupNew, Init: ops.InitOptions{Product: "demo", NoRecoveryKey: true}}, nil, user)
	require.NoError(t, err)
	assert.False(t, own.Sudo)
	assert.Contains(t, own.Does, "in your own tree, "+user.Root(), "the review names the user's tree")
	effectiveUID = func() int { return 0 }
	writable = func(string) bool { return false }
	assert.False(t, setupNeedsSudo(system), "root needs none")

	effectiveUID = func() int { return fakeUser }
	action, err := setupAction(tty.SetupAnswers{Kind: tty.SetupNew, Init: ops.InitOptions{Product: "demo", NoRecoveryKey: true}},
		[]string{"--root=" + root}, domain.PathsUnder(root, "morzer"))
	require.NoError(t, err)
	assert.True(t, action.Sudo)
	assert.True(t, strings.HasPrefix(action.Line, "sudo morzer --root="+root+" init"))
}

// Row 11: setup runs init and installation import only, and nothing that
// names another installation's --config or another --root.
func TestSetupRunsOnlyInitAndImport(t *testing.T) {
	for _, args := range [][]string{
		{"init", "--product=demo"},
		{"installation", "import", "--identity=/k", "--", "/srv/x.export"},
		{"installation", "import", "--identity=/k", "--", "--config=/etc/not-a-flag"},
	} {
		assert.NoError(t, setupAllowed(args), args)
	}
	for _, args := range [][]string{
		{"backup"},
		{"installation", "remove"},
		{"init", "--config=/srv/other"},
		{"init", "--root=/"},
		nil,
	} {
		assert.Error(t, setupAllowed(args), args)
	}
	assert.Equal(t, "demo", productOf([]string{"init", "--release=./b", "--product=demo"}))
	assert.Empty(t, productOf([]string{"installation", "import", "--", "--product=x"}))
}

// A setup reviewed against the machine is not run on a machine that changed
// since: another installation set up in between voids it.
func TestASetupIsVoidedByAMachineThatChanged(t *testing.T) {
	asRoot(t)
	root := t.TempDir()
	machine := &ops.Deps{
		Paths:    domain.PathsUnder(root, "morzer"),
		StateFor: func(p domain.Paths) ports.StateStore { return state.New(p) },
	}
	app := &App{}
	app.Flags.root = root
	c := &consoleScopes{app: app, machine: machine}
	ctx := context.Background()

	identity, err := c.machineIdentity(ctx)
	require.NoError(t, err)
	action, err := setupAction(tty.SetupAnswers{Kind: tty.SetupNew, Init: ops.InitOptions{Product: "demo", NoRecoveryKey: true}},
		c.rootArgs(), machine.Paths)
	require.NoError(t, err)
	review := tty.ConsoleReview{Action: action, Identity: identity, Passed: true}

	cmd, err := c.handOverSetup(ctx, "/opt/morzer", review)
	require.NoError(t, err)
	handed, ok := cmd.(*handOver)
	require.True(t, ok)
	assert.Equal(t, append([]string{"/opt/morzer", "--root=" + root}, action.Args...), handed.cmd.Args)

	// Another installation, as init leaves its configuration.
	paths := domain.PathsUnder(root, "blog")
	require.NoError(t, os.MkdirAll(paths.EtcDir, 0o750))
	require.NoError(t, os.WriteFile(paths.InstallationFile(), []byte("product: blog\n"), 0o600))
	_, err = c.handOverSetup(ctx, "/opt/morzer", review)
	assert.ErrorContains(t, err, "the installations on this machine changed since the review")

	tampered := review
	tampered.Action.Args = []string{"backup"}
	_, err = c.handOverSetup(ctx, "/opt/morzer", tampered)
	assert.ErrorContains(t, err, "is not a setup the console offers")
}

// #777: an import's answers do not name its product, its dry run does. Where
// the shared var directory is the console user's but the imported product's
// is root's, the review's line starts with sudo, and the hand-over runs it so;
// a product directory that became writable since voids the review (row 68).
func TestAnImportsSudoIsHeldToTheProductItsReviewNames(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	root := t.TempDir()
	machine := &ops.Deps{
		Paths:    domain.PathsUnder(root, "morzer"),
		StateFor: func(p domain.Paths) ports.StateStore { return state.New(p) },
	}
	app := &App{}
	app.Flags.root = root
	c := &consoleScopes{app: app, machine: machine}
	left := machine.Paths.For("wiki").VarDir
	require.NoError(t, os.MkdirAll(left, 0o750))
	effectiveUID = func() int { return fakeUser }
	writable = func(dir string) bool { return dir != left }

	action, err := setupAction(tty.SetupAnswers{Kind: tty.SetupExport, Export: "/srv/wiki.export", Identity: "/root/recovery.key"},
		c.rootArgs(), machine.Paths)
	require.NoError(t, err)
	require.False(t, action.Sudo, "the shared var directory is the console user's")

	envelope := filepath.Join(root, "envelope.json")
	require.NoError(t, os.WriteFile(envelope, []byte(`{"ok":true,"command":"installation import",`+
		`"data":{"installation_id":"inst_1","product":"wiki"},"exit_code":0}`), 0o600))
	exe := filepath.Join(root, "morzer")
	require.NoError(t, os.WriteFile(exe, []byte("#!/bin/sh\ncat '"+envelope+"'\n"), 0o700)) // a stand-in executable
	review, err := c.reviewSetup(context.Background(), exe, action)
	require.NoError(t, err)
	require.True(t, review.Passed)
	assert.Equal(t, "wiki", review.Product)
	assert.True(t, review.Action.Sudo, "wiki's var directory is root's")
	assert.Equal(t, "sudo "+action.Line, review.Action.Line)

	cmd, err := c.handOverSetup(context.Background(), exe, review)
	require.NoError(t, err)
	handed, ok := cmd.(*handOver)
	require.True(t, ok)
	assert.Equal(t, append([]string{"sudo", "-n", exe, "--root=" + root}, action.Args...), handed.cmd.Args,
		"sudo -v asked for the password first (spec 0085 row 2)")

	writable = func(string) bool { return true }
	_, err = c.handOverSetup(context.Background(), exe, review)
	assert.ErrorContains(t, err, "not the one reviewed")

	// A result that is not an object, or a name init would refuse, names
	// no product: the check stays on the shared var directory.
	listed, ok := reviewOf([]byte(`{"ok":true,"data":["wiki"]}`))
	require.True(t, ok)
	assert.Empty(t, listed.Product)
	assert.Empty(t, setupProduct(action.Args, "../etc"))
	assert.Equal(t, "demo", setupProduct([]string{"init", "--product=demo"}, "wiki"), "init's own product wins")
}

// The runtime step offers the runtimes the release runs on this machine's
// platform (RFC 0084 runs_on), and every one it declares where none does,
// for init's review to say why.
func TestSetupOffersTheRuntimesTheReleaseRunsHere(t *testing.T) {
	m := domain.Manifest{Runtimes: domain.Runtimes{
		"compose": {RunsOn: []domain.Platform{domain.PlatformDarwin}},
		"quadlet": {RunsOn: []domain.Platform{domain.PlatformLinux}},
		"launchd": {},
	}}
	assert.Equal(t, []string{"launchd", "quadlet"}, runtimesHere(m, "linux"))
	assert.Equal(t, []string{"compose", "launchd"}, runtimesHere(m, "darwin"))

	only := domain.Manifest{Runtimes: domain.Runtimes{"compose": {RunsOn: []domain.Platform{domain.PlatformDarwin}}}}
	assert.Equal(t, []string{"compose"}, runtimesHere(only, "linux"))
}

// A profile name init has loaded since before names were held to a pattern
// may hold a comma; --profile splits on commas, so the word quotes it as the
// flag reads it back, one name.
func TestAProfileNameWithACommaIsOneProfile(t *testing.T) {
	opts := ops.InitOptions{Profiles: []string{"Edge Case,1", `say "hi"`, "embedded"}}
	fs := pflag.NewFlagSet("init", pflag.ContinueOnError)
	fs.ParseErrorsAllowlist.UnknownFlags = true
	var profiles []string
	fs.StringSliceVar(&profiles, "profile", nil, "")
	require.NoError(t, fs.Parse(initArgs(opts)))
	assert.Equal(t, opts.Profiles, profiles)
	assert.Contains(t, initArgs(opts), "--profile=embedded", "a plain name as it is")
}

// fakeUser is a console's user that is not root, and not the uid the tests
// run as: a check of real files that asked the seam would fail on every
// machine, not only on one whose uid differs from the one written here.
const fakeUser = 4242
