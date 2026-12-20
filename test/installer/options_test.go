package installer

import (
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// The branches the sabotage sweep could not reach, because they are not guards
// on the happy path: the second downloader, the second hasher, the environment
// equivalents, and the argument errors. Each one is a promise the interface
// makes to somebody who is not the developer — a machine with wget and no curl,
// a runbook that sets variables rather than getting `sh -s --` right — and none
// of them was exercised by anything above.

func TestTheEnvironmentEquivalentsAreRead(t *testing.T) {
	// `curl … | sh -s -- --version X` is the incantation half the readers get
	// wrong, so MORZER_VERSION and MORZER_INSTALL_DIR exist for a runbook that
	// would rather set variables. They are documented, which makes them a
	// promise; nothing else here tested them.
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel, extra: []string{
			"MORZER_VERSION=" + fixtureVersion,
			"MORZER_INSTALL_DIR=" + into,
		}},
		"--no-verify-signature", "--no-completions").requireOK(t)

	assertInstalled(t, into)
}

func TestAFlagBeatsItsEnvironmentEquivalent(t *testing.T) {
	// Otherwise a variable left in a shell profile would quietly overrule the
	// version a runbook names on the command line, which is the direction that
	// loses an audit.
	rel := newRelease(t, fixtureOptions{})
	wanted := filepath.Join(t.TempDir(), "wanted")
	ignored := filepath.Join(t.TempDir(), "ignored")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel, extra: []string{
			"MORZER_INSTALL_DIR=" + ignored,
		}},
		"--version", fixtureVersion, "--dir", wanted,
		"--no-verify-signature", "--no-completions").requireOK(t)

	assertInstalled(t, wanted)
	assertNothingInstalled(t, ignored)
}

func TestWgetInstallsWhenThereIsNoCurl(t *testing.T) {
	// "curl (or wget)" is the documented dependency, and a machine with only
	// wget is a real machine -- Debian's minimal image is one. Nothing else
	// here takes this branch, because the developer's machine has curl.
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"curl"}, "wget")},
		"--version", fixtureVersion, "--dir", into,
		"--no-verify-signature", "--no-completions").requireOK(t)

	assertInstalled(t, into)
}

func TestShasumHashesWhenThereIsNoSha256sum(t *testing.T) {
	// The other half of the same claim. A wrong invocation here would not
	// fail: `shasum` without -a 256 computes SHA-1, which produces a digest
	// that never matches and an install that always refuses.
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")

	out := run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"sha256sum"}, "shasum")},
		"--version", fixtureVersion, "--dir", into,
		"--no-verify-signature", "--no-completions").requireOK(t)

	assertInstalled(t, into)
	// The same digest the fixture's SHA256SUMS carries, so this is SHA-256
	// and not whatever shasum defaults to.
	out.requireSays(t, rel.digest)
}

func TestAMachineWithNeitherDownloaderSaysSo(t *testing.T) {
	rel := newRelease(t, fixtureOptions{})

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"curl", "wget"})},
		"--version", fixtureVersion, "--dir", filepath.Join(t.TempDir(), "bin"),
	).requireFailed(t, "there is nothing to download with").
		requireSays(t, "curl", "wget")
}

func TestATarThatCannotReadZstdIsToldWhereToGetIt(t *testing.T) {
	// A Mac has none of the package managers a Linux machine would name,
	// so the refusal names Homebrew too. The stub tar refuses --zstd, as a
	// tar without zstd support does, whatever this machine's tar can do.
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")
	tar, err := exec.LookPath("tar")
	if err != nil {
		t.Fatal(err)
	}

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"zstd"}),
			stubs: stubDir(t, map[string]string{"tar": "#!/bin/sh\n" +
				"for a in \"$@\"; do [ \"$a\" = --zstd ] && exit 2; done\n" +
				"exec " + tar + " \"$@\"\n"})},
		"--version", fixtureVersion, "--dir", into,
		"--no-verify-signature", "--no-completions",
	).requireFailed(t, "neither tar nor a zstd binary can decompress the archive").
		requireSays(t, "apt install zstd", "brew install zstd")

	assertNothingInstalled(t, into)
}

func TestArgumentsThatCannotMeanAnythingAreRefused(t *testing.T) {
	rel := newRelease(t, fixtureOptions{})
	scriptPath := script(t, rel)

	t.Run("a flag with no value", func(t *testing.T) {
		// The failure this prevents is the quiet one: `--version` at the
		// end of a line consuming nothing and installing "latest"
		// instead of what the runbook meant.
		run(t, scriptPath, env{home: newHome(t), shell: "/bin/bash", release: rel},
			"--version").
			requireFailed(t, "the flag has no value").
			requireSays(t, "--version needs a value")

		if len(rel.hits.paths) != 0 {
			t.Errorf("it resolved a version anyway: %v", rel.hits.paths)
		}
	})

	t.Run("an option nobody defined", func(t *testing.T) {
		// Never ignored: a typo'd --no-verify-signature that was skipped
		// would verify when the caller believed it would not, or the
		// reverse.
		run(t, scriptPath, env{home: newHome(t), shell: "/bin/bash", release: rel},
			"--no-verify-signatures").
			requireFailed(t, "the option does not exist").
			requireSays(t, "unknown option", "--help")
	})

	t.Run("a digest that is not one", func(t *testing.T) {
		run(t, scriptPath, env{home: newHome(t), shell: "/bin/bash", release: rel},
			"--version", fixtureVersion, "--digest", "deadbeef").
			requireFailed(t, "the digest has no algorithm").
			requireSays(t, "sha256:")
	})
}

func TestHelpIsPrintedAndNothingHappens(t *testing.T) {
	rel := newRelease(t, fixtureOptions{})

	out := run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel}, "--help").requireOK(t)

	// Every flag the documentation promises. A help text that drifted from
	// the options is the first thing an operator reads and the last thing
	// anybody checks.
	out.requireSays(t,
		"--version", "--dir", "--digest", "--require-signature",
		"--no-verify-signature", "--no-modify-path", "--completions",
		"--shell", "--print-only", "MORZER_VERSION", "MORZER_INSTALL_DIR")
}

func TestTheShellCanBeNamedRatherThanDetected(t *testing.T) {
	// For an operator whose $SHELL is not the shell they use, and for the
	// install script of a system that has no $SHELL at all.
	rel := newRelease(t, fixtureOptions{})
	home := newHome(t)

	run(t, script(t, rel),
		env{home: home, shell: "/bin/bash", release: rel},
		"--version", fixtureVersion, "--dir", filepath.Join(t.TempDir(), "bin"),
		"--no-verify-signature", "--no-completions", "--shell", "fish").requireOK(t)

	// fish's file, not bash's, despite $SHELL saying bash.
	assertBlocks(t, filepath.Join(home, ".config", "fish", "conf.d", "morzer.fish"), 1)
	if _, err := os.Stat(filepath.Join(home, ".profile")); err == nil {
		t.Error("it wrote bash's file for a run that named fish")
	}
}

func TestNoSignaturePublishedIsWarnedAboutAndRequiredWhenAsked(t *testing.T) {
	// A release whose signing step did not run: the checksum file is there
	// and the .minisig is not. Warning is right by default -- the checksum
	// still verified -- and --require-signature is what a production runbook
	// sets to make it fatal.
	rel := newRelease(t, fixtureOptions{})
	if err := os.Remove(filepath.Join(rel.dir, "SHA256SUMS.minisig")); err != nil {
		t.Fatal(err)
	}
	into := filepath.Join(t.TempDir(), "bin")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			stubs: minisignThat(t, true)},
		"--version", fixtureVersion, "--dir", into, "--no-completions",
	).requireOK(t).requireSays(t, "no signature published")
	assertInstalled(t, into)

	strict := filepath.Join(t.TempDir(), "bin")
	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			stubs: minisignThat(t, true)},
		"--version", fixtureVersion, "--dir", strict, "--no-completions",
		"--require-signature",
	).requireFailed(t, "no signature and one was required").
		requireSays(t, "--require-signature")
	assertNothingInstalled(t, strict)
}

// Only the server saying there is no signature means none was published. A
// download that fails any other way may be kept from this machine on purpose,
// so the install stops before the binary runs rather than going on with the
// checksum alone, which comes from the same place as the archive (#827).
func TestASignatureThatCannotBeDownloadedStopsTheInstall(t *testing.T) {
	for name, c := range map[string]struct {
		answer func(t *testing.T, rel *release) http.HandlerFunc
		says   string
	}{
		"a server error": {
			answer: func(*testing.T, *release) http.HandlerFunc {
				return func(w http.ResponseWriter, _ *http.Request) {
					http.Error(w, "unavailable", http.StatusInternalServerError)
				}
			},
			says: ": the server answered 500",
		},
		// curl refuses the hop, and says so itself.
		"a redirect off https": {
			answer: func(t *testing.T, rel *release) http.HandlerFunc {
				plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					http.ServeFile(w, r, filepath.Join(rel.dir, "SHA256SUMS.minisig"))
				}))
				t.Cleanup(plain.Close)
				return func(w http.ResponseWriter, r *http.Request) {
					http.Redirect(w, r, plain.URL+"/SHA256SUMS.minisig", http.StatusFound)
				}
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			rel := newRelease(t, fixtureOptions{})
			rel.answer("SHA256SUMS.minisig", c.answer(t, rel))
			into := filepath.Join(t.TempDir(), "bin")

			run(t, script(t, rel),
				env{home: newHome(t), shell: "/bin/bash", release: rel,
					stubs: minisignThat(t, true)},
				"--version", fixtureVersion, "--dir", into, "--no-completions",
			).requireFailed(t, "the signature could not be downloaded").
				requireSays(t, "cannot download "+rel.url+"/releases/download/"+fixtureTag+"/SHA256SUMS.minisig"+c.says).
				requireNotSays(t, "no signature published")

			if argv := rel.argvLog(t); argv != "" {
				t.Errorf("the downloaded binary ran before the install stopped:\n%s", argv)
			}
			assertNothingInstalled(t, into)
		})
	}
}

// wget exits 8 for every error status alike, so through it a signature that
// is not published cannot be told from one kept from this download: the
// install stops, and names curl, which can tell them apart.
func TestWgetStopsWhenTheSignatureCannotBeDownloaded(t *testing.T) {
	t.Run("published", func(t *testing.T) {
		rel := newRelease(t, fixtureOptions{})
		into := filepath.Join(t.TempDir(), "bin")

		run(t, script(t, rel),
			env{home: newHome(t), shell: "/bin/bash", release: rel,
				pathOnly: toolsExcept(t, []string{"curl"}, "wget"), stubs: minisignThat(t, true)},
			"--version", fixtureVersion, "--dir", into, "--no-completions",
		).requireOK(t).requireSays(t, "signature verifies")
		assertInstalled(t, into)
	})

	t.Run("not published", func(t *testing.T) {
		rel := newRelease(t, fixtureOptions{})
		if err := os.Remove(filepath.Join(rel.dir, "SHA256SUMS.minisig")); err != nil {
			t.Fatal(err)
		}
		into := filepath.Join(t.TempDir(), "bin")

		run(t, script(t, rel),
			env{home: newHome(t), shell: "/bin/bash", release: rel,
				pathOnly: toolsExcept(t, []string{"curl"}, "wget"), stubs: minisignThat(t, true)},
			"--version", fixtureVersion, "--dir", into, "--no-completions",
		).requireFailed(t, "wget cannot say the signature is not published").
			requireSays(t, "cannot download", "install curl", "--no-verify-signature").
			requireNotSays(t, "no signature published")

		if argv := rel.argvLog(t); argv != "" {
			t.Errorf("the downloaded binary ran before the install stopped:\n%s", argv)
		}
		assertNothingInstalled(t, into)
	})

	// The signature is downloaded apart from the other files, and through
	// wget it is held to https as they are (#853).
	t.Run("redirected off https", func(t *testing.T) {
		rel := newRelease(t, fixtureOptions{})
		plain := plainServer(t, rel)
		rel.answer("SHA256SUMS.minisig", redirectTo(plain.URL+"/SHA256SUMS.minisig"))
		into := filepath.Join(t.TempDir(), "bin")
		sigURL := rel.url + "/releases/download/" + fixtureTag + "/SHA256SUMS.minisig"

		run(t, script(t, rel),
			env{home: newHome(t), shell: "/bin/bash", release: rel,
				pathOnly: toolsExcept(t, []string{"curl"}, "wget"), stubs: minisignThat(t, true)},
			"--version", fixtureVersion, "--dir", into, "--no-completions",
		).requireFailed(t, "the signature left https").
			requireSays(t, sigURL+" was redirected to "+plain.URL+"/SHA256SUMS.minisig, which is not https").
			requireNotSays(t, "signature verifies")

		if argv := rel.argvLog(t); argv != "" {
			t.Errorf("the downloaded binary ran before the install stopped:\n%s", argv)
		}
		assertNothingInstalled(t, into)
	})
}

// downloaders are the two machines install.sh downloads on: one with curl,
// which it prefers, and one with wget and no curl.
func downloaders(t *testing.T) map[string]string {
	t.Helper()
	return map[string]string{
		"curl": toolsExcept(t, nil),
		"wget": toolsExcept(t, []string{"curl"}, "wget"),
	}
}

// plainServer serves the release's files over plain http, as whatever a
// redirect off https lands on would.
func plainServer(t *testing.T, rel *release) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.FileServer(http.Dir(rel.dir)))
	t.Cleanup(srv.Close)
	return srv
}

func redirectTo(url string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, url, http.StatusFound)
	}
}

// A download redirected off https stops the install before the binary runs,
// through either downloader: SHA256SUMS served beside the archive vouches for
// nothing once either can come from anywhere (#853). curl refuses the hop
// itself. wget follows it, so the script reads every Location wget was given
// and throws the download away -- which also catches a chain that leaves
// https and comes back, where the hop off it is where the download could have
// been sent anywhere.
func TestARedirectOffHttpsStopsTheInstall(t *testing.T) {
	for downloader, path := range downloaders(t) {
		for name, back := range map[string]bool{"to http": false, "through http and back": true} {
			t.Run(downloader+"/"+name, func(t *testing.T) {
				rel := newRelease(t, fixtureOptions{})
				hop := plainServer(t, rel).URL + "/" + rel.archive
				if back {
					moved := "moved-" + rel.archive
					copyFile(t, filepath.Join(rel.dir, rel.archive), filepath.Join(rel.dir, moved))
					plain := httptest.NewServer(redirectTo(rel.url + "/releases/download/" + fixtureTag + "/" + moved))
					t.Cleanup(plain.Close)
					hop = plain.URL + "/back"
				}
				rel.answer(rel.archive, redirectTo(hop))
				into := filepath.Join(t.TempDir(), "bin")
				archiveURL := rel.url + "/releases/download/" + fixtureTag + "/" + rel.archive

				out := run(t, script(t, rel),
					env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: path},
					"--version", fixtureVersion, "--dir", into,
					"--no-verify-signature", "--no-completions",
				).requireFailed(t, "the archive left https")
				if downloader == "curl" {
					out.requireSays(t, "cannot download "+archiveURL)
				} else {
					out.requireSays(t, archiveURL+" was redirected to "+hop+", which is not https")
				}

				if argv := rel.argvLog(t); argv != "" {
					t.Errorf("the downloaded binary ran before the install stopped:\n%s", argv)
				}
				assertNothingInstalled(t, into)
			})
		}
	}
}

// A release download redirects before it is served, as GitHub's goes from
// github.com to another https host, so a chain that stays on https installs
// through either downloader: here a Location naming a path on the same
// server, then one naming another server.
func TestARedirectThatStaysOnHttpsInstalls(t *testing.T) {
	for downloader, path := range downloaders(t) {
		t.Run(downloader, func(t *testing.T) {
			rel := newRelease(t, fixtureOptions{})
			// httptest gives every TLS server the same certificate, so
			// the one the harness trusts covers this one too.
			other := httptest.NewTLSServer(http.FileServer(http.Dir(rel.dir)))
			t.Cleanup(other.Close)
			hop := "/releases/download/" + fixtureTag + "/hop"
			rel.answer(rel.archive, redirectTo(hop))
			rel.answer("hop", redirectTo(other.URL+"/"+rel.archive))
			into := filepath.Join(t.TempDir(), "bin")

			run(t, script(t, rel),
				env{home: newHome(t), shell: "/bin/bash", release: rel, pathOnly: path},
				"--version", fixtureVersion, "--dir", into,
				"--no-verify-signature", "--no-completions",
			).requireOK(t)
			assertInstalled(t, into)
			if !slices.Contains(rel.hits.paths, hop) {
				t.Errorf("the download did not go through %s, so this proves no redirect: %v", hop, rel.hits.paths)
			}
		})
	}
}

// A wget whose responses cannot be read, as wget2's cannot under -q, cannot
// show that a download stayed on https, so the install stops at the first
// download, the lookup of the newest release, names curl rather than trusting
// it, and leaves nothing of what it downloaded behind.
func TestAWgetThatHidesItsResponsesIsNotTrusted(t *testing.T) {
	wget, err := exec.LookPath("wget")
	if err != nil {
		t.Fatal(err)
	}
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")
	tmp := t.TempDir()

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"curl"}),
			stubs:    stubDir(t, map[string]string{"wget": "#!/bin/sh\nexec " + wget + " \"$@\" 2>/dev/null\n"}),
			extra:    []string{"TMPDIR=" + tmp}},
		"--dir", into, "--no-verify-signature", "--no-completions",
	).requireFailed(t, "nothing shows the download stayed on https").
		requireSays(t, "wget printed no response headers for "+rel.url+"/repos/morzecrew/morzer/releases/latest", "Install curl")

	if !slices.Equal(rel.hits.paths, []string{"/repos/morzecrew/morzer/releases/latest"}) {
		t.Errorf("the install went on past the lookup: %v", rel.hits.paths)
	}
	assertEmptyDir(t, tmp)
	assertNothingInstalled(t, into)
}

// The lookup of the newest release is held to https through wget too: the
// version it names is what every download after it fetches. What the lookup
// downloaded is not left behind.
func TestWgetRefusesALookupRedirectedOffHttps(t *testing.T) {
	rel := newRelease(t, fixtureOptions{})
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"tag_name": "` + fixtureTag + `"}`))
	}))
	t.Cleanup(plain.Close)
	rel.answer("latest", redirectTo(plain.URL+"/latest"))
	into := filepath.Join(t.TempDir(), "bin")
	tmp := t.TempDir()

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: toolsExcept(t, []string{"curl"}, "wget"),
			extra:    []string{"TMPDIR=" + tmp}},
		"--dir", into, "--no-verify-signature", "--no-completions",
	).requireFailed(t, "the lookup left https").
		requireSays(t, rel.url+"/repos/morzecrew/morzer/releases/latest was redirected to "+plain.URL+"/latest, which is not https")

	if !slices.Equal(rel.hits.paths, []string{"/repos/morzecrew/morzer/releases/latest"}) {
		t.Errorf("the install went on past the lookup: %v", rel.hits.paths)
	}
	assertEmptyDir(t, tmp)
	assertNothingInstalled(t, into)
}

// assertEmptyDir fails when dir, the TMPDIR a run was given, holds anything.
func assertEmptyDir(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		t.Errorf("the run left %s behind", filepath.Join(dir, e.Name()))
	}
}

func copyFile(t *testing.T, from, to string) {
	t.Helper()
	body, err := os.ReadFile(from) //nolint:gosec // the fixture's own file
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(to, body, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnreachableReleaseAPISaysWhichFlagFixesIt(t *testing.T) {
	// The machine behind a proxy that blocks api.github.com but not the
	// release download. Naming --version turns a dead end into a workaround.
	rel := newRelease(t, fixtureOptions{})
	rel.breakAPI()

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel},
		"--dir", filepath.Join(t.TempDir(), "bin"), "--no-verify-signature",
	).requireFailed(t, "latest cannot be resolved").
		requireSays(t, "--version")
}

// toolsExcept is a PATH holding the documented dependency set, minus `drop` and
// plus `add` — a machine that has the alternative tool rather than the usual
// one. Dropping and adding are separate arguments on purpose: an earlier
// version inferred the alternative from the dropped name, so the test that
// meant "neither curl nor wget" got wget back and passed for the wrong reason.
func toolsExcept(t *testing.T, drop []string, add ...string) string {
	t.Helper()

	dropped := map[string]bool{}
	for _, d := range drop {
		dropped[d] = true
	}
	kept := []string{}
	for _, tool := range installScriptTools {
		if !dropped[tool] {
			kept = append(kept, tool)
		}
	}
	return toolsPATH(t, append(kept, add...))
}

func TestTheScriptNamesEveryToolItNeeds(t *testing.T) {
	// installScriptTools is a hand-written list, and a list that drifted from
	// the script would make every "this machine has only X" test above run on
	// a machine that also happens to have Y. The proof is that an ordinary
	// install works with exactly the list and nothing else.
	rel := newRelease(t, fixtureOptions{})
	into := filepath.Join(t.TempDir(), "bin")

	run(t, script(t, rel),
		env{home: newHome(t), shell: "/bin/bash", release: rel,
			pathOnly: minimalPATH(t)},
		"--version", fixtureVersion, "--dir", into,
		"--no-verify-signature", "--no-completions").requireOK(t)

	assertInstalled(t, into)
	if strings.Contains(minimalPATH(t), ":") {
		t.Error("the minimal PATH is more than one directory, so this proves less than it claims")
	}
}

func TestNoHomeAndNoPrefixIsARefusalRatherThanARelativePath(t *testing.T) {
	// `$HOME/.local/bin` with an empty $HOME is `/.local/bin`, and under a
	// user who can write / that is a successful install nobody can find.
	// The systemd unit and the container build are where $HOME goes missing.
	//
	// --print-only, and not as a detail: without it, a machine that *can*
	// write /usr/local/bin -- which is most CI runners -- takes the other
	// arm of the default and this test installs a fixture binary into the
	// real system prefix before failing its own assertion. A test that
	// writes outside its temporary directory to prove a refusal has already
	// done the thing the refusal exists to prevent.
	rel := newRelease(t, fixtureOptions{})

	out := run(t, script(t, rel),
		env{home: "", shell: "/bin/bash", release: rel},
		"--version", fixtureVersion, "--print-only")

	if systemPrefixIsWritable(t) {
		// There is a prefix to fall back to, so there is nothing to
		// refuse: the documented default resolves and says so.
		out.requireOK(t).requireSays(t, "/usr/local/bin/morzer")
		return
	}
	out.requireFailed(t, "there is no home directory and no --dir").
		requireSays(t, "--dir")
}

// systemPrefixIsWritable answers the question install.sh asks, by asking it the
// same way: `[ -d /usr/local/bin ] && [ -w /usr/local/bin ]`. Which arm of the
// default runs is a property of the machine, and both are asserted rather than
// one being assumed.
func systemPrefixIsWritable(t *testing.T) bool {
	t.Helper()
	return exec.Command("sh", "-c",
		"[ -d /usr/local/bin ] && [ -w /usr/local/bin ]").Run() == nil
}

func TestThePrefixDefaultsToWhatThisMachineAllows(t *testing.T) {
	// Documented as "/usr/local/bin when writable, otherwise
	// $HOME/.local/bin", and which arm runs is a property of the machine:
	// a CI runner can usually write /usr/local/bin and a developer cannot.
	// Both arms are asserted, so neither passes by never running.
	rel := newRelease(t, fixtureOptions{})
	home := newHome(t)

	out := run(t, script(t, rel),
		env{home: home, shell: "/bin/bash", release: rel},
		"--version", fixtureVersion, "--print-only").requireOK(t)

	systemWritable := systemPrefixIsWritable(t)
	want := filepath.Join(home, ".local", "bin", "morzer")
	if systemWritable {
		want = "/usr/local/bin/morzer"
	}
	if !strings.Contains(out.stdout, want) {
		t.Errorf("with /usr/local/bin writable=%v the prefix should be %s:\n%s",
			systemWritable, want, out.stdout)
	}
}
