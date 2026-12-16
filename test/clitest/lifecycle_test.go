package clitest_test

import (
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
)

// The commands that change a deployment. None of them can run to completion
// without Docker, so what is asserted here is everything up to that point:
// argument validation, the refusals, and the shape of what they print when
// they decline.

func TestBackupListOnAMachineWithNoBackups(t *testing.T) {
	r := clitest.NewInstalled(t)

	plain := r.Run("backup", "list").ExitCode(0)
	plain.OutputContains("no backups")

	// An empty list, not null: a consumer writing `.data | length` gets 0
	// rather than an error.
	r.Run("backup", "list", "--json").ExitCode(0).FieldLen("data", 0)
}

func TestBackupVerifyNeedsABackupThatExists(t *testing.T) {
	r := clitest.NewInstalled(t)

	// No argument and nothing to verify.
	r.Run("backup", "verify").Failed()

	// A named backup on a machine that has none at all. The message is
	// about the absence rather than about the id, which is the right order:
	// an operator who has taken no backups does not need to be told their
	// id was not found.
	out := r.Run("backup", "verify", "20260101T000000Z")
	out.Failed().OutputContains("no backups exist")
	out.OutputContains("morzer backup")
}

func TestBackupRefusesAComponentNobodyDefined(t *testing.T) {
	r := clitest.NewInstalled(t)

	out := r.Run("backup", "--component", "databsae")
	out.ExitCode(domain.ExitUsage)
	out.OutputContains("databsae")
	out.OutputContains("database")
}

func TestUpdateRefusesWhatItCannotResolve(t *testing.T) {
	r := clitest.NewInstalled(t)

	// No bundle and no --to.
	r.Run("update").Failed()

	// A path that is not there.
	r.Run("update", filepath.Join(t.TempDir(), "gone")).Failed().
		OutputContains("gone")

	// A version that is not in the store.
	r.Run("update", "--to", "9.9.9").Failed().OutputContains("9.9.9")

	// Both at once is ambiguous, and guessing which one the operator meant
	// is how the wrong release gets installed.
	both := r.Run("update", r.Bundle, "--to", "1.2.0")
	both.Failed()
}

func TestRollbackWithNothingToRollBackTo(t *testing.T) {
	r := clitest.NewInstalled(t)

	out := r.Run("rollback", "--force")
	out.Failed().OutputContains("previous")
}

// Bare `--restore` parses as the newest backup taken on the release returned to,
// and reaches the rollback, which has nothing to return to here.
//
// And it reads a backup back, so a configuration that will not assemble refuses
// it, as it refuses `restore`, where plain `rollback` only loses its hint: the
// engine left without a runtime would put back no volume, with the product
// already stopped (#806).
func TestRollbackRestoreNeedsTheBackupEngineWhole(t *testing.T) {
	r := clitest.NewInstalled(t)
	id, ok := r.Run("--json", "status").Field("data.installation_id").(string)
	require.True(t, ok)

	r.Run("rollback", "--restore", "--force", "--confirm", id).Failed().
		StderrContains("no previous release to roll back to")

	// The release loads, and its configuration no longer does: the profile
	// the installation records is gone from it.
	manifest := r.Path("opt", "demo", "releases", "1.2.0", "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	renamed := strings.Replace(string(raw), "      embedded: [", "      bundled: [", 1)
	require.NotEqual(t, string(raw), renamed)
	require.NoError(t, os.WriteFile(manifest, []byte(renamed), 0o644))

	r.Run("rollback", "--force").Failed().StderrContains("no previous release to roll back to")
	out := r.Run("rollback", "--restore", "--force", "--confirm", id).Failed()
	out.StderrContains("embedded")
	assert.NotContains(t, out.Stderr, "no previous release")
}

func TestRollbackToAVersionThatIsNotInstalled(t *testing.T) {
	r := clitest.NewInstalled(t)

	r.Run("rollback", "--force", "--to", "9.9.9").Failed().
		OutputContains("9.9.9")
}

// TestInitRefusesASecondInstallation. Silently reconfiguring an existing
// deployment is how an operator loses one.
func TestInitRefusesASecondInstallation(t *testing.T) {
	r := clitest.NewInstalled(t)

	out := r.Run("init", "--product", "demo", "--no-recovery-recipient")
	out.Failed().OutputContains("already")
}

func TestInitRefusesAParameterTheReleaseDoesNotDeclare(t *testing.T) {
	r := clitest.New(t)

	out := r.Run("init", "--release", r.Bundle, "--no-recovery-recipient",
		"--set", "not_a_parameter=1")
	out.Failed().OutputContains("not_a_parameter")
}

// TestInitRefusesAParameterWithNoDefaultAndNoValue.
//
// A declaration without a default is the only way a manifest can say "the
// operator must choose this", and `init` is the one command that can be told --
// so it is the one command that refuses. Everything later resolves it as
// present-and-empty, because an `apply` reading months-old state cannot supply
// a value and taking the deployment down over a knob nobody touched would be
// worse than an empty string.
func TestInitRefusesAParameterWithNoDefaultAndNoValue(t *testing.T) {
	r := clitest.New(t)

	// The vendor declares a knob and no default for it.
	declareParameterWithoutADefault(t, r, "admin_email")

	out := r.Run("init", "--release", r.Bundle, "--no-recovery-recipient",
		"--install-units=false")
	out.Failed().OutputContains("admin_email")
	out.OutputContains("--set admin_email=")

	// Given a value, the same install proceeds.
	r.Run("init", "--release", r.Bundle, "--no-recovery-recipient",
		"--install-units=false", "--set", "admin_email=ops@example").ExitCode(0)
}

func TestInitTakesTheProductNameFromTheBundle(t *testing.T) {
	r := clitest.New(t)

	// No --product: the manifest names it, and asking an operator to
	// repeat what the bundle already says is how the two disagree.
	out := r.Run("init", "--release", r.Bundle, "--no-recovery-recipient",
		"--install-units=false")
	out.ExitCode(0)

	r.Run("status").ExitCode(0).OutputContains("demo")
}

// A reference names the product as a bundle path does, read through the
// release source and downloaded once for the name and the staging both. Read as
// a path, `oci://` was `oci:/…/manifest.yaml`, and `--product` was required
// (#297).
func TestInitTakesTheProductNameFromARegistryReference(t *testing.T) {
	r := clitest.New(t)
	archive := filepath.Join(t.TempDir(), "bundle.tar.zst")
	r.Run("release", "build", r.Bundle).ExitCode(0)
	r.Run("release", "archive", r.Bundle, "-o", archive).ExitCode(0)
	var downloads atomic.Int32
	ref := serveChannelCounting(t, archive, &downloads)

	r.Run("init", "--release", ref, "--no-recovery-recipient", "--install-units=false").ExitCode(0)

	r.Run("status").ExitCode(0).OutputContains("demo")
	assert.Equal(t, int32(1), downloads.Load(), "the bundle was downloaded more than once")
}

// `file:///abs/bundle` is a path written as a URL, and is read at the path it
// parses to: passed on as typed, it was not a directory or an archive.
func TestInitTakesTheProductNameFromAFileURL(t *testing.T) {
	r := clitest.New(t)

	r.Run("init", "--release", "file://"+r.Bundle, "--no-recovery-recipient", "--install-units=false").ExitCode(0)

	r.Run("status").ExitCode(0).OutputContains("demo")
}

func TestInitWithoutAProductNameAndWithoutABundle(t *testing.T) {
	r := clitest.New(t)

	// Nothing to infer from, and no terminal to ask at.
	out := r.Run("init", "--no-recovery-recipient")
	out.ExitCode(domain.ExitUsage)
	out.OutputContains("--product")
}

// TestInitRepairRestoresTheLayout, which is what an operator runs after
// something removed a managed directory.
func TestInitRepairRestoresTheLayout(t *testing.T) {
	r := clitest.NewInstalled(t)

	// The second init refuses; with --repair it restores instead.
	// --install-units=false for the same reason NewInstalled uses it: the
	// unit steps need systemd and root, and neither is available to a test.
	r.Run("init", "--product", "demo", "--no-recovery-recipient", "--repair",
		"--install-units=false").ExitCode(0)
}

// `doctor` prints `morzer init --repair` as the remedy for several of its
// warnings, and a remedy has to run as printed. It refused twice over: `init`
// did not find the installation every other command finds on its own, and it
// asked again for a recovery recipient the secret state already has (#135).
func TestInitRepairRunsAsDoctorPrintsIt(t *testing.T) {
	r := clitest.NewInstalled(t)
	withRecoveryKey(t, r)

	// --install-units=false only because the unit steps need systemd and
	// root; it is not part of the remedy.
	r.Run("init", "--repair", "--install-units=false").
		ExitCode(0).OutputContains("repaired for demo")
}

func TestConfigCommands(t *testing.T) {
	r := clitest.NewInstalled(t)

	list := r.Run("config", "list").ExitCode(0)
	list.OutputContains("http_port", "log_level")

	r.Run("config", "list", "--json").ExitCode(0).Field("data")

	get := r.Run("config", "get", "http_port").ExitCode(0)
	get.OutputContains("18080")

	r.Run("config", "get", "not_a_parameter").Failed().
		OutputContains("not_a_parameter")

	// Setting is an engine operation and needs a runtime; the refusal for
	// an undeclared name happens before any of that.
	r.Run("config", "set", "not_a_parameter=1").Failed().
		OutputContains("not_a_parameter")
}

func TestStatusAndDoctorOnAFreshMachine(t *testing.T) {
	r := clitest.New(t)

	// Both have to work before anything is installed: they are what an
	// operator runs when they are not sure what state they are in.
	r.Run("status").Failed().OutputContains("init")
	r.Run("doctor").Failed().OutputContains("init")
}

func TestVersionAndHelpNeedNoInstallation(t *testing.T) {
	r := clitest.New(t)

	r.Run("version").ExitCode(0).StdoutContains("test")
	r.Run("version", "--json").ExitCode(0).Field("data")
	r.Run("--help").ExitCode(0).StdoutContains("morzer")
}

// TestUnsettingAParameterWithNoDefaultIsRefused.
//
// `config unset` is the other command that can be told a value, so it is the
// other command that refuses to leave a required one without one. Resolution
// treats an absent value as present-and-empty -- which is what keeps `apply`
// working on months-old state -- so nothing downstream would have objected.
func TestUnsettingAParameterWithNoDefaultIsRefused(t *testing.T) {
	r := clitest.New(t)

	declareParameterWithoutADefault(t, r, "admin_email")

	r.Run("init", "--release", r.Bundle, "--no-recovery-recipient",
		"--install-units=false", "--set", "admin_email=ops@example").ExitCode(0)

	out := r.Run("config", "unset", "admin_email")
	out.Failed().OutputContains("admin_email")
	out.OutputContains("config set")
}

// declareParameterWithoutADefault adds a parameter with no default to the
// fixture's manifest, which is the only way a release can say "the operator
// must choose this". Two tests need one and neither owns it, so the edit lives
// here rather than in both -- including the guard, which is the part that would
// otherwise drift: a silent no-op sends the failure to an exit-code assertion
// that points nowhere near the manifest that changed.
func declareParameterWithoutADefault(t *testing.T, r *clitest.Runner, name string) {
	t.Helper()

	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	data, err := os.ReadFile(manifest)
	require.NoError(t, err)

	edited := strings.Replace(string(data), "parameters:\n",
		"parameters:\n  "+name+":\n    type: string\n    description: Where alerts go\n", 1)
	require.NotEqual(t, string(data), edited,
		"the fixture no longer contains a `parameters:` block to add to")
	require.NoError(t, os.WriteFile(manifest, []byte(edited), 0o644))
}
