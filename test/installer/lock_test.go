package installer

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/lock"
)

// The script takes the lock self-update takes on the folder it replaces the
// binary in (#824): flock(2) on the folder, through flock(1) where there is
// one and through perl where there is not, as on a Mac.
var lockers = map[string]func(t *testing.T) string{
	"flock": func(t *testing.T) string { return toolsPATH(t, installScriptTools) },
	"perl":  func(t *testing.T) string { return toolsExcept(t, []string{"flock"}, "perl") },
}

// A folder whose lock is held, as by a self-update replacing the binary in
// it, refuses the install before anything in it changes; once it is free the
// same run installs.
func TestAHeldLockRefusesTheInstall(t *testing.T) {
	for name, path := range lockers {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, fixtureOptions{})
			into := filepath.Join(t.TempDir(), "bin")
			if err := os.MkdirAll(into, 0o700); err != nil {
				t.Fatal(err)
			}
			release, err := lock.Directory(into)
			if err != nil {
				t.Fatal(err)
			}
			e := env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: path(t)}
			args := []string{"--version", fixtureVersion, "--dir", into, "--no-verify-signature", "--no-completions"}

			run(t, script(t, rel), e, args...).
				requireFailed(t, "the folder's lock is held").
				requireSays(t, "another install or self-update is replacing "+filepath.Join(into, "morzer"))
			if got := entries(t, into); len(got) != 0 {
				t.Errorf("the refused install wrote %v into the folder", got)
			}

			if err := release(); err != nil {
				t.Fatal(err)
			}
			run(t, script(t, rel), e, args...).requireOK(t)
			assertInstalled(t, into)
		})
	}
}

// While the script replaces the binary, the folder's lock is held, so a
// self-update, which takes it before its swap, refuses, and so does a second
// install. A stub mv holds the script at its rename until the test lets go.
func TestTheLockIsHeldWhileTheBinaryIsReplaced(t *testing.T) {
	realMv, err := exec.LookPath("mv")
	if err != nil {
		t.Fatal(err)
	}
	sleep, err := exec.LookPath("sleep")
	if err != nil {
		t.Fatal(err)
	}
	for name, path := range lockers {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, fixtureOptions{})
			into := filepath.Join(t.TempDir(), "bin")
			gate := t.TempDir()
			ready, proceed := filepath.Join(gate, "ready"), filepath.Join(gate, "go")
			paused := stubDir(t, map[string]string{"mv": "#!/bin/sh\n" +
				": >'" + ready + "'\n" +
				"while [ ! -e '" + proceed + "' ]; do '" + sleep + "' 0.05; done\n" +
				"exec '" + realMv + "' \"$@\"\n"})
			args := []string{"--version", fixtureVersion, "--dir", into, "--no-verify-signature", "--no-completions"}

			first := start(t, script(t, rel),
				env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: path(t), stubs: paused}, args...)
			// A test that fails before letting go must not leave mv waiting.
			t.Cleanup(func() { _ = os.WriteFile(proceed, nil, 0o600) })
			waitFor(t, ready)

			if release, err := lock.Directory(into); !errors.Is(err, domain.ErrLocked) {
				t.Errorf("self-update's lock on the folder was not refused while the script held it: %v", err)
				if err == nil {
					_ = release()
				}
			}
			run(t, script(t, rel),
				env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: path(t)}, args...).
				requireFailed(t, "another install holds the folder's lock").
				requireSays(t, "another install or self-update is replacing")

			if err := os.WriteFile(proceed, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			first.wait(t).requireOK(t)
			assertInstalled(t, into)
		})
	}
}

// A machine with neither flock nor perl cannot take the lock, and is told
// what to install rather than installed on without it.
func TestAMachineThatCannotLockSaysSo(t *testing.T) {
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: toolsExcept(t, []string{"flock"})},
		"--version", fixtureVersion, "--dir", into, "--no-verify-signature", "--no-completions",
	).requireFailed(t, "nothing can take the lock").
		requireSays(t, "neither flock nor perl is on PATH")
	assertNothingInstalled(t, into)
}

// waitFor waits for the file at path to appear.
func waitFor(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return
		}
	}
	t.Fatalf("%s did not appear", path)
}
