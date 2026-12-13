package clitest_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/morzecrew/morzer/test/clitest"
)

// initUser runs `init` as a user other than root, with no flag naming a layout.
func initUser(t *testing.T) *clitest.Runner {
	t.Helper()
	r := clitest.NewUser(t)
	r.Run("init",
		"--release", r.Bundle,
		"--profile", "embedded",
		"--domain", "demo.example",
		"--no-recovery-recipient",
		"--install-units=false",
	).ExitCode(0)
	return r
}

// A user other than root who runs `init` gets an installation in their own
// tree, with its render directory on their tmpfs and never in the tree (RFC
// 0023 rows 30 and 31). Every later command that names no layout manages it.
func TestInitWithoutRootLandsInTheUsersTree(t *testing.T) {
	r := initUser(t)
	tree := r.Path("data", "morzer")

	if _, err := os.Stat(filepath.Join(tree, "etc", "demo", "installation.yaml")); err != nil {
		t.Fatalf("the installation is not in the user's tree: %v", err)
	}
	if _, err := os.Stat(r.Path("run", "morzer", "demo")); err != nil {
		t.Errorf("the render directory is not under XDG_RUNTIME_DIR: %v", err)
	}
	if _, err := os.Stat(filepath.Join(tree, "run")); !os.IsNotExist(err) {
		t.Errorf("the tree has a run directory, where secrets would land on disk: %v", err)
	}

	r.Run("--json", "ls").ExitCode(0).
		FieldEquals("data.0.product", "demo").
		FieldEquals("data.0.layout", "user").
		FieldEquals("data.0.path", filepath.Join(tree, "etc", "demo"))
	r.Run("ls").ExitCode(0).OutputContains("your own installations, in the user layout")

	// What the user's own units pass: the tree is the user layout, so its
	// render directory stays the user's tmpfs.
	r.Run("--json", "--config", filepath.Join(tree, "etc", "demo", "installation.yaml"), "ls").
		ExitCode(0).FieldEquals("data.0.layout", "user")
}

// The user's tree is the user layout by any path that resolves to it, and with
// no HOME while $XDG_DATA_HOME names it. Read as a tree of its own, a --config
// into it would render its secrets inside it, on disk. With no home for its
// units either, the command is refused rather than writing them relative to
// wherever it ran.
func TestTheUsersTreeIsRecognisedByAnyPathToIt(t *testing.T) {
	r := clitest.NewUser(t)
	if err := os.MkdirAll(r.Path("real"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(r.Path("real"), r.Path("data")); err != nil {
		t.Fatal(err)
	}
	r.Run("init", "--release", r.Bundle, "--profile", "embedded",
		"--domain", "demo.example", "--no-recovery-recipient", "--install-units=false").ExitCode(0)

	config := r.Path("real", "morzer", "etc", "demo", "installation.yaml")
	r.Run("--json", "--config", config, "ls").ExitCode(0).FieldEquals("data.0.layout", "user")

	t.Setenv("HOME", "")
	r.Run("--json", "ls").ExitCode(0).FieldEquals("data.0.layout", "user")
	t.Setenv("XDG_CONFIG_HOME", "")
	r.Run("ls").ExitCode(3).StderrContains("HOME is not set")
}

// Without $XDG_RUNTIME_DIR a user installation has no tmpfs to render its
// secrets into, and the command is refused rather than given a directory on
// disk (.telltale/logs/quadlet-adapter.md, U1).
func TestAUserLayoutWithoutARuntimeDirectoryIsRefused(t *testing.T) {
	r := clitest.NewUser(t)
	t.Setenv("XDG_RUNTIME_DIR", "")

	r.Run("init", "--release", r.Bundle, "--profile", "embedded",
		"--domain", "demo.example", "--no-recovery-recipient", "--install-units=false").
		ExitCode(3).StderrContains("XDG_RUNTIME_DIR is not set")
	if _, err := os.Stat(r.Path("data", "morzer")); !os.IsNotExist(err) {
		t.Errorf("a refused init created the tree: %v", err)
	}
}

// `init` of a user installation is refused on the system's daemon, before it
// creates anything: the installation would share a Compose project with the
// system's (RFC 0023 row 32).
func TestInitOfAUserInstallationRefusesTheSystemsDaemon(t *testing.T) {
	r := clitest.NewUser(t)
	t.Setenv("MORZER_TEST_DOCKER_INFO", `["name=seccomp,profile=builtin","name=cgroupns"]`)

	r.Run("init", "--release", r.Bundle, "--profile", "embedded",
		"--domain", "demo.example", "--no-recovery-recipient", "--install-units=false").
		ExitCode(3).StderrContains("the Docker daemon is the system's", "docker context use rootless")
	if _, err := os.Stat(r.Path("data", "morzer", "etc", "demo", "installation.yaml")); !os.IsNotExist(err) {
		t.Errorf("a refused init wrote the installation: %v", err)
	}
}

// Named by --product, a remote release is still read before init creates
// anything, so a user's init is refused over the system's daemon as it is
// with a bundle on this machine. The one download serves the staging step too.
func TestInitOfAUserInstallationFromARegistryRefusesTheSystemsDaemonFirst(t *testing.T) {
	r := clitest.NewUser(t)
	archive := filepath.Join(t.TempDir(), "bundle.tar.zst")
	r.Run("release", "build", r.Bundle).ExitCode(0)
	r.Run("release", "archive", r.Bundle, "-o", archive).ExitCode(0)
	var downloads atomic.Int32
	ref := serveChannelCounting(t, archive, &downloads)
	args := []string{"init", "--release", ref, "--product", "demo", "--profile", "embedded",
		"--domain", "demo.example", "--no-recovery-recipient", "--install-units=false"}

	t.Setenv("MORZER_TEST_DOCKER_INFO", `["name=seccomp,profile=builtin","name=cgroupns"]`)
	r.Run(args...).ExitCode(3).StderrContains("the Docker daemon is the system's")
	if _, err := os.Stat(r.Path("data", "morzer", "etc", "demo", "age")); !os.IsNotExist(err) {
		t.Errorf("a refused init created the machine's identity: %v", err)
	}

	t.Setenv("MORZER_TEST_DOCKER_INFO", `["name=seccomp,profile=builtin","name=rootless","name=cgroupns"]`)
	r.Run(args...).ExitCode(0)
	if got := downloads.Load(); got != 2 {
		t.Errorf("two commands downloaded the bundle %d times, want once each", got)
	}
}

// A user whose tree holds no installation still manages the system layout, as
// before (RFC 0023 row 31): an empty tree selects nothing.
func TestAUserWithNoInstallationKeepsTheSystemLayout(t *testing.T) {
	r := clitest.NewUser(t)
	if err := os.MkdirAll(r.Path("data", "morzer", "etc"), 0o750); err != nil {
		t.Fatal(err)
	}
	rows, _ := r.Run("--json", "ls").ExitCode(0).Field("data").([]any)
	for _, row := range rows {
		if fields, _ := row.(map[string]any); fields["layout"] == "user" {
			t.Errorf("an empty tree was listed as the user layout: %v", row)
		}
	}
}

// --product completes the user's own installations, as `morzer ls` with no flag
// lists them.
func TestProductCompletesTheUsersOwnInstallations(t *testing.T) {
	r := initUser(t)
	r.Run("__complete", "--product", "").ExitCode(0).OutputContains("demo\t", ":4")
}

// A directory in the user's tree that cannot be read is listed with what to do
// about it, and that is not to re-run as root, which lists the system's
// installations instead.
func TestAnUnreadableUserInstallationIsNotSentToRoot(t *testing.T) {
	r := initUser(t)
	sealed := r.Path("data", "morzer", "etc", "sandbox")
	if err := os.MkdirAll(sealed, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sealed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o750) })

	rows, _ := r.Run("--json", "ls").ExitCode(0).Field("data").([]any)
	for _, row := range rows {
		if fields, _ := row.(map[string]any); fields["product"] == "sandbox" {
			problem, _ := fields["problem"].(string)
			if !strings.Contains(problem, "check that you can read its directory") || strings.Contains(problem, "root") {
				t.Errorf("an unreadable user installation is told: %q", problem)
			}
			return
		}
	}
	t.Fatalf("the unreadable directory was not listed: %v", rows)
}

// A user tree whose only installation cannot be read is still the user's: the
// command lists that row rather than managing the system's installations.
func TestAUserTreeHoldingOnlyAnUnreadableInstallationIsTheUsers(t *testing.T) {
	r := clitest.NewUser(t)
	sealed := r.Path("data", "morzer", "etc", "sandbox")
	if err := os.MkdirAll(sealed, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sealed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o750) })

	r.Run("--json", "ls").ExitCode(0).
		FieldEquals("data.0.product", "sandbox").
		FieldEquals("data.0.layout", "user")
}

// Completion falls back to the units the manager wrote for an installation it
// cannot read, and for the user's tree those are the user's own units.
func TestProductCompletionFallsBackToTheUsersOwnUnits(t *testing.T) {
	r := initUser(t)
	sealed := r.Path("data", "morzer", "etc", "sandbox")
	if err := os.MkdirAll(sealed, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(sealed, 0); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o750) })
	units := r.Path("config", "systemd", "user")
	if err := os.MkdirAll(units, 0o755); err != nil {
		t.Fatal(err)
	}
	unit := "[Service]\nExecStart=/usr/local/bin/morzer apply --startup --plain --log-format json --config " +
		filepath.Join(r.Path("data", "morzer"), "etc", "sandbox", "installation.yaml") + "\n"
	if err := os.WriteFile(filepath.Join(units, "sandbox.service"), []byte(unit), 0o600); err != nil {
		t.Fatal(err)
	}

	r.Run("__complete", "--product", "").ExitCode(0).
		OutputContains("demo\t", "sandbox\tnot readable as this user", ":4")
}

// A release declaring Compose and Quadlet installs, for a user, with the one
// named, and the system's Docker daemon refuses only the Compose one: the
// Quadlet runtime has no daemon of its own to ask about. With none named,
// `init` asks for one before it creates anything (RFC 0023 row 32, G5).
func TestInitOfAUserInstallationAsksTheEngineOfItsRuntime(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the Quadlet adapter is wired on Linux only")
	}
	r := clitest.NewUser(t)
	t.Setenv("MORZER_TEST_DOCKER_INFO", `["name=seccomp,profile=builtin","name=cgroupns"]`)
	// init holds the Quadlet runtime to its tools before it creates anything
	// (#486), and the host's podman cannot answer from this test's runtime
	// directory: a stand-in reports a version above the runtime's floor.
	real, _ := exec.LookPath("podman")
	rest := "exit 1\n"
	if real != "" {
		rest = "exec '" + real + "' \"$@\"\n"
	}
	podman := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo 'podman version 5.7.0'; exit 0; fi\n" + rest
	if err := os.WriteFile(r.Path("bin", "podman"), []byte(podman), 0o755); err != nil { //nolint:gosec // a stand-in podman
		t.Fatal(err)
	}
	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	both := strings.Replace(string(raw), "runtimes:\n", "runtimes:\n  quadlet:\n    files: [compose/compose.yaml]\n", 1)
	if err := os.WriteFile(manifest, []byte(both), 0o600); err != nil {
		t.Fatal(err)
	}
	installation := r.Path("data", "morzer", "etc", "demo", "installation.yaml")
	initWith := func(extra ...string) clitest.Result {
		return r.Run(append([]string{"init", "--release", r.Bundle, "--domain", "demo.example",
			"--no-recovery-recipient", "--install-units=false"}, extra...)...)
	}

	initWith().ExitCode(2).StderrContains("choose one with --runtime")
	initWith("--runtime", "compose", "--profile", "embedded").ExitCode(3).StderrContains("the Docker daemon is the system's")
	if _, err := os.Stat(installation); !os.IsNotExist(err) {
		t.Fatalf("a refused init wrote the installation: %v", err)
	}
	initWith("--runtime", "quadlet").ExitCode(0)
	if _, err := os.Stat(installation); err != nil {
		t.Errorf("init on the Quadlet runtime wrote no installation: %v", err)
	}
}
