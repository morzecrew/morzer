package cli

import (
	"context"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/test/fakes"
)

// The wizard is a first run: the moment somebody decides whether this tool can
// be trusted with their data. It is also the one place in the program that
// waits for a person, which is why nothing could drive it until now.
//
// It is driven here through huh's accessible renderer -- the line-oriented one
// it ships for screen readers -- which is what a stream that cannot be put in
// raw mode gets. No pseudo-terminal, and no test-only branch in the wizard:
// the same code path a screen-reader user takes.

// scriptedInput answers one line per Read.
//
// A single strings.Reader does not work, and the reason is worth writing down:
// huh's accessible renderer builds a fresh bufio.Scanner *per field*, so the
// first field's scanner buffers the whole reader and every later field sees
// EOF. Handing back one line at a time is also what a terminal does, so this
// is the faithful fixture rather than a workaround.
type scriptedInput struct{ lines []string }

func (s *scriptedInput) Read(p []byte) (int, error) {
	if len(s.lines) == 0 {
		return 0, io.EOF
	}
	line := s.lines[0] + "\n"
	s.lines = s.lines[1:]
	return copy(p, line), nil
}

// wizardApp builds an App whose forms read from a script.
//
// A select field in accessible mode asks for a number; an input field takes
// the line as typed.
func wizardApp(t *testing.T, answers ...string) (*App, *strings.Builder) {
	t.Helper()

	// A wizard question can write a file, and `go test` runs with the
	// working directory set to the package -- so an answer that reaches the
	// wrong prompt writes into the source tree. Both halves of that are
	// closed here rather than in the tests, because the tests are what get
	// added.
	//
	// A temporary home makes the *default* recovery path safe. The guard
	// below makes an *answered* one safe, which is the case that actually
	// happened: the answers are positional and the number of questions is
	// not fixed -- it depends on what the bundle declares -- so a skipped
	// question shifts every answer after it, and "3" stops being a menu
	// choice and becomes the path a private key is written to. Measured:
	// with the profile question skipped, this package grew a file named `3`
	// containing a real age identity.
	//
	// One test in this file already asserted its own key landed under its
	// own HOME, with a comment saying a test must never be able to write a
	// key into the repository. It was right, and it guarded the one test it
	// was written for; this is the same rule where every test gets it.
	t.Setenv("HOME", t.TempDir())
	guardTheSourceTree(t)

	var shown strings.Builder
	return &App{
		Stream: ui.Streams{
			Out: &shown,
			Err: &shown,
			In:  &scriptedInput{lines: answers},
		},
		// State, because the wizard asks whether an installation exists
		// before it offers to trust the key a release ships.
		Deps: &ops.Deps{
			Secrets: fakes.NewSecretStore(),
			State:   state.New(domain.PathsUnder(t.TempDir(), "demo")),
		},
	}, &shown
}

func TestFormsAreLineOrientedWhenTheInputIsNotATerminal(t *testing.T) {
	app, _ := wizardApp(t)

	if !app.accessibleForms() {
		t.Fatal("a stream that cannot be put in raw mode was given a terminal UI, " +
			"which has nothing to draw on and nothing to read from")
	}

	// And an operator who asked for it gets it regardless.
	t.Setenv("ACCESSIBLE", "1")
	if !app.accessibleForms() {
		t.Error("ACCESSIBLE was exported and ignored")
	}
}

// TestTheWizardFillsOnlyWhatTheFlagsLeftEmpty is the property that keeps `init`
// scriptable: a command line that means what it says runs untouched.
func TestTheWizardFillsOnlyWhatTheFlagsLeftEmpty(t *testing.T) {
	app, _ := wizardApp(t)

	// Nothing missing, so nothing is asked -- with an empty script, any
	// question at all would fail the read.
	given := ops.InitOptions{
		Product:           "demo",
		Domains:           []string{"demo.example"},
		RecoveryRecipient: "age1already-supplied",
	}

	got, err := runInitWizard(context.Background(), app, given)
	require.NoError(t, err)
	assert.Equal(t, given.Product, got.Product)
	assert.Equal(t, given.RecoveryRecipient, got.RecoveryRecipient)
	assert.Equal(t, given.Domains, got.Domains)
}

// TestTheWizardCollectsWhatIsMissing walks the path a first run actually takes.
func TestTheWizardCollectsWhatIsMissing(t *testing.T) {
	// Product, then domains, then the recovery choice: "3" is "proceed
	// without one", which is the only branch that writes nothing to disk.
	app, shown := wizardApp(t, "demo", "demo.example, www.demo.example", "3")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{})
	require.NoError(t, err)

	assert.Equal(t, "demo", got.Product)
	assert.Equal(t, []string{"demo.example", "www.demo.example"}, got.Domains,
		"the domain list was not split, so `init` would create one installation "+
			"whose canonical domain is a comma-separated string")
	assert.True(t, got.NoRecoveryKey)
	assert.Empty(t, got.RecoveryRecipient)

	assert.Contains(t, shown.String(), "Product name")

	// The consequence of declining has to survive into accessible mode,
	// where huh prints titles and drops descriptions. It is in the title
	// for exactly that reason.
	assert.Contains(t, shown.String(), "losing this machine loses its secrets",
		"the recovery question does not say what declining costs")
}

func TestTheWizardRefusesAProductNameThatIsAPath(t *testing.T) {
	// The first answer is rejected by the field's own validator, so the
	// second is the one that lands. Every managed path derives from this
	// name, and `../etc` would put the installation somewhere else entirely.
	app, shown := wizardApp(t, "../etc", "demo", "", "3")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{})
	require.NoError(t, err)
	assert.Equal(t, "demo", got.Product)
	assert.NotContains(t, shown.String(), "\n../etc\n")
}

// TestTheWizardTakesAnExistingRecoveryKey is the second of the three answers.
func TestTheWizardTakesAnExistingRecoveryKey(t *testing.T) {
	store := fakes.NewSecretStore()
	valid := "age1lggyhqrw2nlhcxprm67z43rta597azn8gknawjehu9d9dl0jq3yqqvfafg"

	// Choice 2, then the key. A bad key is refused by the field before the
	// wizard ever returns it, so the first answer here is the typo.
	app, _ := wizardApp(t, "demo", "", "2", "not-an-age-key", valid)
	app.Deps.Secrets = store

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{})
	require.NoError(t, err)
	assert.Equal(t, valid, got.RecoveryRecipient,
		"the pasted recovery key did not reach the options")
	assert.False(t, got.NoRecoveryKey)
}

// TestTheWizardGeneratesARecoveryKey is the recommended answer, and the only
// one that writes a private key to disk.
func TestTheWizardGeneratesARecoveryKey(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "demo-recovery.key")

	// Choice 1, then where to write it.
	app, shown := wizardApp(t, "demo", "", "1", path)

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{})
	require.NoError(t, err)

	require.NotEmpty(t, got.RecoveryRecipient)
	assert.True(t, strings.HasPrefix(got.RecoveryRecipient, "age1"),
		"the generated recipient is not an age public key: %q", got.RecoveryRecipient)
	assert.False(t, got.NoRecoveryKey)

	info, err := os.Stat(path)
	require.NoError(t, err, "the recovery key was not written")
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm(),
		"a private key readable by anyone but its owner is not a recovery key")

	// The warning is the whole point of generating it here rather than
	// telling the operator to run age-keygen. Asserted on the flattened
	// text: it is a callout now, so where the sentence breaks is the
	// terminal's business rather than this test's.
	out := shown.String()
	flat := strings.Join(strings.Fields(out), " ")
	assert.Contains(t, flat, "KEEP THIS")
	assert.Contains(t, flat, "Move the private half off this machine")
	assert.Contains(t, out, got.RecoveryRecipient,
		"the public half is not shown, so the operator cannot record it")
	// The path too, with its line breaks removed: the wrapper breaks at the
	// hyphen in demo-recovery.key whenever the temporary directory is long
	// enough to push it past the measure.
	assert.Contains(t, strings.Join(strings.Fields(out), ""), path)
}

// TestTheWizardWritesTheRecoveryKeyInTheMachineKeysSuite. The recovery key is
// written in the suite of the machine key init will keep, and a --suite that
// the identity already there contradicts is refused before any key is written,
// as init would refuse it after (RFC 0077 log, E4).
func TestTheWizardWritesTheRecoveryKeyInTheMachineKeysSuite(t *testing.T) {
	for name, tc := range map[string]struct {
		identity agecrypt.Suite
		asked    agecrypt.Suite
		want     agecrypt.Suite // empty: refused
	}{
		"a hybrid identity, no --suite":      {agecrypt.SuiteHybrid, "", agecrypt.SuiteHybrid},
		"no identity, --suite hybrid":        {"", agecrypt.SuiteHybrid, agecrypt.SuiteHybrid},
		"an X25519 identity, --suite hybrid": {agecrypt.SuiteX25519, agecrypt.SuiteHybrid, ""},
	} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "demo-recovery.key")
			app, _ := wizardApp(t, path)
			app.Deps.Paths = domain.PathsUnder(t.TempDir(), "demo")
			if tc.identity != "" {
				_, err := sopsage.GenerateSuiteIdentity(app.Deps.Paths.AgeIdentityFile(), tc.identity)
				require.NoError(t, err)
			}

			got, err := generateRecoveryKey(context.Background(), app,
				ops.InitOptions{Product: "demo", Suite: tc.asked})
			if tc.want == "" {
				require.Error(t, err)
				assert.Contains(t, domain.AsError(err).Message, "--suite hybrid")
				assert.NoFileExists(t, path, "a recovery key was written for an init that will be refused")
				return
			}
			require.NoError(t, err)
			_, suite, err := agecrypt.ParseRecipient(got.RecoveryRecipient)
			require.NoError(t, err)
			assert.Equal(t, tc.want, suite)
		})
	}
}

// TestGeneratingIntoSomewhereUnwritableIsReported. An operator who typed a
// path they cannot write must be told, not left with an installation that
// believes it has a recovery key.
func TestGeneratingIntoSomewhereUnwritableIsReported(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}

	parent := t.TempDir()
	require.NoError(t, os.Chmod(parent, 0o500))
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	app, _ := wizardApp(t, filepath.Join(parent, "keys", "recovery.key"))

	_, err := generateRecoveryKey(context.Background(), app,
		ops.InitOptions{Product: "demo"})
	require.Error(t, err, "a recovery key that could not be written was reported written")
}

func TestResolveRecoveryChoiceTakesEachAnswer(t *testing.T) {
	t.Run("declining", func(t *testing.T) {
		app, _ := wizardApp(t)

		got, err := resolveRecoveryChoice(context.Background(), app,
			ops.InitOptions{Product: "demo"}, recoveryChoiceNone)
		require.NoError(t, err)
		assert.True(t, got.NoRecoveryKey)
		assert.Empty(t, got.RecoveryRecipient)
	})

	t.Run("an unknown answer generates, because that is the safe default", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "recovery.key")
		app, _ := wizardApp(t, path)

		got, err := resolveRecoveryChoice(context.Background(), app,
			ops.InitOptions{Product: "demo"}, "something-nobody-defined")
		require.NoError(t, err)
		assert.NotEmpty(t, got.RecoveryRecipient,
			"an answer nobody recognised must fall to generating a key, not to "+
				"proceeding without one")
	})
}

// TestEndOfInputDoesNotCancelInAccessibleMode records a limitation rather than
// a behaviour anyone chose.
//
// huh's accessible renderer ignores the context entirely and swallows each
// field's error -- its own source says "no way to bubble up errors or signal
// cancellation" -- so ctrl-D during the wizard completes the form with
// defaults instead of aborting it. The `Interrupted` branches in this file are
// therefore reachable only at a real terminal, and are the one part of P6 no
// test drives.
//
// What makes that survivable is what the defaults are, which is what this
// asserts: an operator who walks away gets a generated recovery key rather
// than an installation quietly created without one.
func TestEndOfInputDoesNotCancelInAccessibleMode(t *testing.T) {
	// Only the product name is answered; everything after it hits EOF.
	//
	// The temporary home comes from wizardApp, which sets one for every
	// wizard test rather than leaving each to remember. This test used to
	// set its own, and two owners of the same isolation is how one of them
	// comes to be overridden.
	app, _ := wizardApp(t, "demo")
	dir := os.Getenv("HOME")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{})
	require.NoError(t, err, "if this now fails, huh has learned to signal "+
		"cancellation -- delete this test and assert CodeInterrupted instead")

	assert.Equal(t, "demo", got.Product)
	assert.False(t, got.NoRecoveryKey,
		"walking away from the recovery question waived the recovery key, which "+
			"is the one default that must never be reached by silence")
	assert.NotEmpty(t, got.RecoveryRecipient,
		"the safe default is to generate a key, and it was not generated")

	// And it landed under the temporary home rather than wherever the
	// process happened to be. An earlier draft of this file wrote a real
	// age private key into the repository, which is a thing a test must
	// never be able to do -- so the location is asserted, not assumed.
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	var found bool
	for _, e := range entries {
		if strings.Contains(e.Name(), "recovery") {
			found = true
		}
	}
	assert.True(t, found, "the generated key is not under the test's own HOME: %v", entries)
}

// TestTheWizardOffersTheProfilesTheBundleDeclares rather than asking an
// operator to remember them.
func TestTheWizardOffersTheProfilesTheBundleDeclares(t *testing.T) {
	bundle := testdataBundle(t)

	// Product supplied, so the first question is the profile: "2" selects
	// the first of the manifest's profiles in sorted order, after none.
	app, shown := wizardApp(t, "2", "", "3")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{
		Product: "demo", ReleasePath: bundle,
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"embedded"}, got.Profiles)
	assert.Contains(t, shown.String(), "Deployment profile")
	assert.Contains(t, shown.String(), "external-db")
}

// TestTheWizardOffersNoProfileFirst, because a profile can be an optional extra
// that opens a host port, and the first option is the one enter chooses.
func TestTheWizardOffersNoProfileFirst(t *testing.T) {
	app, shown := wizardApp(t, "1", "", "3")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{
		Product: "demo", ReleasePath: testdataBundle(t),
	})
	require.NoError(t, err)

	assert.Empty(t, got.Profiles, "the first option chose a profile")
	assert.Contains(t, shown.String(), "1. none, the base files")
}

func TestDefaultRecoveryKeyPath(t *testing.T) {
	t.Setenv("HOME", "/home/operator")
	assert.Equal(t, "/home/operator/demo-recovery.key", defaultRecoveryKeyPath("demo"))

	// No home to write into. Falling back to the working directory is
	// better than an empty path, which would write to "/demo-recovery.key".
	t.Setenv("HOME", "")
	got := defaultRecoveryKeyPath("demo")
	assert.Equal(t, "./demo-recovery.key", got,
		"with no home directory the default is not relative to anything")
}

// testdataBundle locates the example bundle from internal/cli.
func testdataBundle(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	require.NoError(t, err)
	return filepath.Join(wd, "..", "..", "testdata", "bundle")
}

// guardTheSourceTree fails the test if it created a file in the package
// directory.
//
// Not a cleanup that deletes what appeared: a test that writes a private key
// into the source tree has already done the thing worth knowing about, and
// quietly removing the evidence would leave the next one free to do it again.
// It reports and leaves the file, so the failure names both what appeared and
// which test produced it.
func guardTheSourceTree(t *testing.T) {
	t.Helper()

	before := filesUnder(t, ".")
	t.Cleanup(func() {
		for name := range filesUnder(t, ".") {
			if !before[name] {
				t.Errorf("this test created %q under the package directory; "+
					"a wizard answer reached a prompt that writes a file, and "+
					"the working directory of a test is the source tree", name)
			}
		}
	})
}

// filesUnder records every **file** beneath root, at any depth. Directories are
// not entries: only a file can be the thing a prompt wrote.
//
// Recursive because the shallow version had a hole review found: a key written
// *below* an existing directory leaves the root entry set unchanged, so the
// guard would have reported nothing for exactly the kind of path a prompt is
// most likely to be handed -- `hooks/3`, or anything with a slash in it.
//
// Takes a root rather than assuming ".", so the walk itself is testable. It was
// not, which is how it shipped shallow.
func filesUnder(t *testing.T, root string) map[string]bool {
	t.Helper()
	names := map[string]bool{}
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			names[filepath.ToSlash(path)] = true
		}
		return nil
	})
	if err != nil {
		t.Fatalf("cannot read the package directory: %v", err)
	}
	return names
}

// The guard is a test harness, so nothing tests it -- which is how its first
// version shipped shallow. This is the assertion that it walks.
func TestFilesUnderRecordsNestedPaths(t *testing.T) {
	root := t.TempDir()
	nested := filepath.Join(root, "hooks", "deep")
	if err := os.MkdirAll(nested, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(nested, "3"), []byte("key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "top"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	got := filesUnder(t, root)

	if !got[filepath.ToSlash(filepath.Join(root, "hooks", "deep", "3"))] {
		t.Errorf("a file below an existing directory was not recorded, so the "+
			"guard would report nothing for it: %v", got)
	}
	if !got[filepath.ToSlash(filepath.Join(root, "top"))] {
		t.Errorf("a top-level file was not recorded: %v", got)
	}
	// Directories are not entries; only a file can be the thing written.
	if got[filepath.ToSlash(filepath.Join(root, "hooks"))] {
		t.Errorf("a directory was recorded as a file: %v", got)
	}
}

// TestTheWizardDoesNotAskTheProfileOnARepair, where an empty answer keeps the
// recorded profile rather than choosing the base files. `config set
// installation.profile` changes it.
func TestTheWizardDoesNotAskTheProfileOnARepair(t *testing.T) {
	app, shown := wizardApp(t, "", "3")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{
		Product: "demo", ReleasePath: testdataBundle(t), Repair: true,
	})
	require.NoError(t, err)

	assert.Empty(t, got.Profiles)
	assert.NotContains(t, shown.String(), "Deployment profile")
}

// resolvingSource is a release source that answers Resolve alone, with the
// manifest the test hands it. Embedding the interface leaves every other
// method nil, so a test that reached one would panic rather than pass.
type resolvingSource struct {
	ports.ReleaseSource
	manifest domain.Manifest
}

func (s resolvingSource) Resolve(context.Context, ports.Ref) (ports.ResolvedRelease, error) {
	return ports.ResolvedRelease{Manifest: s.manifest}, nil
}

// TestTheWizardOffersTheProfilesOfARegistryReference, read through the release
// source: read as a path, a reference offered none, and the release was staged
// with its base files (#297).
func TestTheWizardOffersTheProfilesOfARegistryReference(t *testing.T) {
	// The last answer trusts a key the release ships: a registry
	// reference is not fetched, so the question is asked without one.
	app, shown := wizardApp(t, "2", "", "3", "y")
	app.Deps.Source = resolvingSource{manifest: domain.Manifest{Runtimes: domain.Runtimes{"compose": {
		Files:    []domain.RuntimeFile{{File: "compose.yaml"}},
		Profiles: map[string][]domain.RuntimeFile{"xdns": {{File: "xdns.yaml"}}},
	}}}}

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{
		Product: "dotdash", ReleasePath: "oci://registry.example/dotdash:stable",
	})
	require.NoError(t, err)

	assert.Equal(t, []string{"xdns"}, got.Profiles)
	assert.Contains(t, shown.String(), "Deployment profile")
}

// On a disk FileVault does not encrypt, the wizard refuses before it asks
// anything, so no recovery key is written for an init that would be refused.
func TestTheWizardRefusesAnUnencryptedDiskBeforeItWritesAKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "demo-recovery.key")
	app, _ := wizardApp(t, "demo", "", "1", path)
	app.Deps.DiskEncrypted = func(context.Context) (bool, error) { return false, nil }

	_, err := runInitWizard(context.Background(), app, ops.InitOptions{})

	require.ErrorContains(t, err, "FileVault is off")
	assert.NoFileExists(t, path, "a refused init left a recovery key")

	got, err := runInitWizard(context.Background(), app, ops.InitOptions{AllowUnencryptedDisk: true})
	require.NoError(t, err)
	assert.NotEmpty(t, got.RecoveryRecipient)
}

// The gate is asked again right before the key is written: of the
// installation for the product the wizard chose, which is not always the one
// the command was wired to, and after whatever changed while it waited.
func TestTheWizardAsksTheGateAgainBeforeItWritesAKey(t *testing.T) {
	t.Run("another product than the one wired", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "demo-recovery.key")
		app, _ := wizardApp(t, "demo", "", "1", path)
		app.Flags.root = t.TempDir()
		// alpha allows an unencrypted disk; demo, which the wizard is
		// told to make, has no installation to allow it.
		alpha := domain.PathsUnder(app.Flags.root, "alpha")
		app.Deps.Paths, app.Deps.State = alpha, state.New(alpha)
		inst := domain.Installation{SchemaVersion: domain.InstallationSchemaVersion, Product: "alpha",
			ID: "inst-alpha", Policy: domain.DefaultPolicy()}
		inst.Policy.AllowUnencryptedDisk = true
		require.NoError(t, app.Deps.State.SaveInstallation(context.Background(), inst))
		app.Deps.DiskEncrypted = func(context.Context) (bool, error) { return false, nil }

		_, err := runInitWizard(context.Background(), app, ops.InitOptions{})

		require.ErrorContains(t, err, "FileVault is off")
		assert.NoFileExists(t, path, "a key was written for a product the disk is refused for")
	})
	t.Run("the disk changed while it waited", func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "demo-recovery.key")
		app, _ := wizardApp(t, "demo", "", "1", path)
		asked := 0
		app.Deps.DiskEncrypted = func(context.Context) (bool, error) { asked++; return asked == 1, nil }

		_, err := runInitWizard(context.Background(), app, ops.InitOptions{})

		require.ErrorContains(t, err, "FileVault is off")
		assert.NoFileExists(t, path)
	})
}
