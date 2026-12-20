package release

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// `.github/scripts/acceptance-record-matches-tag.sh` refuses to build an
// archive beside an acceptance record whose run tested another tree than the
// tag's. It is driven here against a fixture repository shaped as a release
// leaves one: the run's commit is on a squash-merged release PR whose branch
// is gone, reachable only from refs/pull/<n>/head, and the checkout the
// release workflow has does not hold it.

// git runs git with no system or user configuration, so a signing key or a
// hook on the machine running the tests does not reach the fixture.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), gitEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return strings.TrimSpace(string(out))
}

var gitEnv = []string{
	"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
	"GIT_AUTHOR_NAME=release", "GIT_AUTHOR_EMAIL=release@example.invalid",
	"GIT_COMMITTER_NAME=release", "GIT_COMMITTER_EMAIL=release@example.invalid",
}

func commitFile(t *testing.T, dir, name, content, message string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	git(t, dir, "add", name)
	git(t, dir, "commit", "-q", "-m", message)
	return git(t, dir, "rev-parse", "HEAD")
}

// release makes an origin whose main holds the squash merge of a release PR,
// tagged v1.0.0, and a clone of it checked out at the tag, as the release
// workflow's is. The PR commits the code the run tests, then the macOS record
// naming that commit, then the Windows record naming the one after it, as
// `just windows-acceptance-record` requires; afterRecord, when given, adds to
// the PR after both records. tested is the commit the macOS record names.
func release(t *testing.T, afterRecord func(dir string)) (clone, tested string) {
	t.Helper()
	origin := t.TempDir()
	git(t, origin, "init", "-q", "-b", "main")
	commitFile(t, origin, "code.txt", "0.9\n", "the last release")

	git(t, origin, "checkout", "-q", "-b", "release-1-0-0")
	tested = commitFile(t, origin, "code.txt", "1.0\n", "prepare 1.0.0")
	windows := commitFile(t, origin, ".github/macos-acceptance/v1.0.0.txt",
		"morzer 1.0.0, the acceptance run on macOS\ncommit "+tested+"\npassed\n",
		"the macOS acceptance record")
	commitFile(t, origin, ".github/windows-acceptance/v1.0.0.txt",
		"morzer 1.0.0, the acceptance run on Windows\ncommit "+windows+"\npassed\n",
		"the Windows acceptance record")
	if afterRecord != nil {
		afterRecord(origin)
	}
	git(t, origin, "update-ref", "refs/pull/1/head", "HEAD")

	git(t, origin, "checkout", "-q", "main")
	git(t, origin, "merge", "-q", "--squash", "release-1-0-0")
	git(t, origin, "commit", "-q", "-m", "prepare 1.0.0 (#1)")
	git(t, origin, "tag", "v1.0.0")
	git(t, origin, "branch", "-q", "-D", "release-1-0-0")

	clone = t.TempDir()
	git(t, clone, "clone", "-q", "file://"+origin, ".")
	git(t, clone, "checkout", "-q", "v1.0.0")

	// Otherwise the fetch the script depends on is never exercised.
	cmd := exec.Command("git", "cat-file", "-e", tested+"^{commit}")
	cmd.Dir = clone
	if cmd.Run() == nil {
		t.Fatalf("the clone already holds %s; the fixture tests no fetch", tested)
	}
	return clone, tested
}

func checkRecord(t *testing.T, clone, record string) (stdout, stderr string, code int) {
	t.Helper()
	cmd := exec.Command(script(t, "acceptance-record-matches-tag.sh"), record)
	cmd.Dir = clone
	cmd.Env = append(append(os.Environ(), gitEnv...), "GITHUB_REF_NAME=v1.0.0")

	var out, errb strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	if exit, ok := err.(*exec.ExitError); ok {
		code = exit.ExitCode()
	} else if err != nil {
		t.Fatalf("running the script: %v", err)
	}
	return out.String(), errb.String(), code
}

// The process RELEASING.md describes: the records are the only difference
// between the commit each run tested and the tag, so both archives build.
func TestATagThatIsTheTreeTheRunTestedPasses(t *testing.T) {
	clone, tested := release(t, nil)

	for _, record := range []string{
		".github/macos-acceptance/v1.0.0.txt",
		".github/windows-acceptance/v1.0.0.txt",
	} {
		out, errOut, code := checkRecord(t, clone, record)
		if code != 0 {
			t.Fatalf("%s: exit %d, want 0:\n%s", record, code, errOut)
		}
		if !strings.Contains(out, "v1.0.0 is the tree "+record+" ran at") {
			t.Errorf("%s: the pass does not say what it checked:\n%s", record, out)
		}
	}
	git(t, clone, "cat-file", "-e", tested+"^{commit}")
}

// A fixup squashed into the release PR after the run: the archive would ship
// code its record does not describe, so the release fails, naming the file.
func TestATagThatIsNotTheTreeTheRunTestedFailsNamingTheFiles(t *testing.T) {
	clone, _ := release(t, func(dir string) {
		commitFile(t, dir, "code.txt", "1.0, fixed\n", "a fixup after the run")
	})

	_, errOut, code := checkRecord(t, clone, ".github/macos-acceptance/v1.0.0.txt")
	if code == 0 {
		t.Fatal("a tag whose tree is not the one the run tested passed")
	}
	if !strings.Contains(errOut, "::error::v1.0.0 is not the tree .github/macos-acceptance/v1.0.0.txt ran at") {
		t.Errorf("the failure is not the tree comparison's:\n%s", errOut)
	}
	if !strings.Contains(errOut, "M\tcode.txt") {
		t.Errorf("the failure does not name the file that differs:\n%s", errOut)
	}
	if strings.Contains(errOut, "\t.github/") {
		t.Errorf("the failure names a record as a difference:\n%s", errOut)
	}
}

func TestARecordThatNamesNoCommitFails(t *testing.T) {
	clone, _ := release(t, nil)
	record := filepath.Join(t.TempDir(), "v1.0.0.txt")
	if err := os.WriteFile(record, []byte("morzer 1.0.0, the acceptance run on macOS\ncommit HEAD\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, errOut, code := checkRecord(t, clone, record)
	if code == 0 {
		t.Fatal("a record naming no commit passed")
	}
	if !strings.Contains(errOut, "names no commit") {
		t.Errorf("the failure is not the record's:\n%s", errOut)
	}
}

// A run at a commit that never reached origin, as one amended before the push
// leaves: there is nothing to compare the tag with.
func TestARecordNamingACommitOriginLacksFails(t *testing.T) {
	clone, _ := release(t, nil)
	const missing = "0123456789abcdef0123456789abcdef01234567"
	record := filepath.Join(t.TempDir(), "v1.0.0.txt")
	if err := os.WriteFile(record, []byte("morzer 1.0.0, the acceptance run on macOS\ncommit "+missing+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	_, errOut, code := checkRecord(t, clone, record)
	if code == 0 {
		t.Fatal("a record naming a commit origin does not have passed")
	}
	if !strings.Contains(errOut, "names commit "+missing+", which origin does not have") {
		t.Errorf("the failure is not the fetch's:\n%s", errOut)
	}
}
