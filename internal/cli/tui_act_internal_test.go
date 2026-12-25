package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

	got := actionsFor(status, services, releases, nil, scope)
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
		{"check for updates", "update", "--check"},
	}, labels)
	assert.Equal(t, `morzer --root=/srv/m --product=demo restart -- 'a b; rm -rf $HOME'`, got[2].Line,
		"shown as a shell would need it, though no shell runs it")
	assert.Equal(t, "re-creates web; -x, a b; rm -rf $HOME keep serving, unless one shares a network the restart must re-create",
		got[3].Does, "what keeps serving is not promised: a shared network the restart re-creates takes its services along")

	assert.Empty(t, actionsFor(ops.Status{}, services, releases, nil, scope), "nothing installed, nothing to do")
}

// Spec 0085 row 32: a check, a verify and a download run with no review; a download is
// offered by the channel's name only where one is followed; a restore of each
// listed backup carries --force with the installation id the operator types,
// and nothing else of theirs.
func TestTheChecksDownloadsAndRestoresTheConsoleOffers(t *testing.T) {
	status := ops.Status{
		InstallationID: "inst_1",
		CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0"), Digest: "sha256:aa"},
		Following:      &ops.Following{Channel: "oci://registry.example/demo/bundle:stable"},
	}
	at := func(s string) domain.Time {
		v, err := time.Parse(time.RFC3339, s)
		require.NoError(t, err)
		return domain.Time{Time: v}
	}
	backups := []ports.BackupRef{{ID: "bkp_old", At: at("2026-12-01T00:00:00Z")}, {ID: "-bkp new", At: at("2026-12-14T00:00:00Z")}}
	scope := []string{"--product=demo"}
	got := actionsFor(status, nil, nil, backups, scope)
	var rows [][]string
	for _, a := range got[1:] {
		rows = append(rows, []string{a.Label, strings.Join(a.Args, " "), fmt.Sprint(a.Direct), a.Backup, a.Confirm, a.Line})
	}
	assert.Equal(t, [][]string{
		{"check for updates", "update --check", "true", "", "", "morzer --product=demo update --check"},
		{"download stable", "update --stage", "true", "", "", "morzer --product=demo update --stage"},
		{"verify -bkp new", "backup verify -- -bkp new", "true", "-bkp new", "", "morzer --product=demo backup verify -- '-bkp new'"},
		{"restore -bkp new", "restore --backup=-bkp new --force", "false", "-bkp new", "inst_1",
			"morzer --product=demo restore '--backup=-bkp new' --force --confirm=<installation id>"},
		{"verify bkp_old", "backup verify -- bkp_old", "true", "bkp_old", "", "morzer --product=demo backup verify -- bkp_old"},
		{"restore bkp_old", "restore --backup=bkp_old --force", "false", "bkp_old", "inst_1",
			"morzer --product=demo restore --backup=bkp_old --force --confirm=<installation id>"},
	}, rows, "newest backup first")

	// What was typed goes to the command as it was typed, shell syntax
	// and all, as one argument; the console compares nothing.
	assert.Equal(t, got[4].Backup, got[4].Of.ID, "the backup as its engine lists it, for its date and size")
	assert.False(t, got[4].Of.At.IsZero())
	restore := typedInto(got[4], "inst_1; rm -rf /", scope)
	assert.Equal(t, []string{"restore", "--backup=-bkp new", "--force", "--confirm=inst_1; rm -rf /"}, argsOf(restore))
	assert.Equal(t, "morzer --product=demo restore '--backup=-bkp new' --force '--confirm=inst_1; rm -rf /'", restore.Line)
	assert.Equal(t, got[4].Args, restore.Args, "the offered argv is unchanged, so the allowlist still names it")

	status.Following = nil
	for _, a := range actionsFor(status, nil, nil, nil, scope) {
		assert.NotEqual(t, []string{"update", "--stage"}, a.Args, "no channel followed, nothing to download")
	}

	// No installation id to ask for, no restore: restore would refuse
	// whatever was typed.
	status.InstallationID = ""
	var labels []string
	for _, a := range actionsFor(status, nil, nil, backups[:1], scope) {
		labels = append(labels, a.Label)
	}
	assert.Equal(t, []string{"backup", "check for updates", "verify bkp_old"}, labels)
}

// Spec 0087 row 31: the removal of the old releases is offered where there are any, names
// them, and is voided when another is old by the time it would run.
func TestTheRemovalTheConsoleOffers(t *testing.T) {
	status := ops.Status{InstallationID: "inst_1", CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0")}}
	releases := []ops.ReleaseEntry{{Version: version(t, "1.2.0"), Current: true}, {Version: version(t, "1.1.0")},
		{Version: version(t, "0.9.0"), Old: true}, {Version: version(t, "1.0.0"), Old: true}}
	removal := func(releases []ops.ReleaseEntry) []tty.ConsoleAction {
		return slices.DeleteFunc(actionsFor(status, nil, releases, nil, []string{"--product=demo"}), func(a tty.ConsoleAction) bool { return a.Args[0] != "release" })
	}
	got := removal(releases)
	require.Len(t, got, 1)
	assert.Equal(t, "remove 2 old releases", got[0].Label)
	assert.Equal(t, []string{"release", "prune", "--keep=1"}, got[0].Args, "how many are kept is part of what is reviewed")
	assert.Equal(t, "morzer --product=demo release prune --keep=1", got[0].Line)
	assert.Equal(t, []string{"1.0.0", "0.9.0"}, got[0].Removes)
	assert.False(t, got[0].Direct, "it is reviewed")
	var kept []string
	for _, e := range got[0].Keeps {
		kept = append(kept, e.Version.String())
	}
	assert.Equal(t, []string{"1.2.0", "1.1.0"}, kept)
	one := removal(releases[:3])
	assert.Equal(t, "remove 1 old release", one[0].Label)
	assert.Empty(t, removal(releases[:2]))

	review := tty.ConsoleReview{Action: got[0], Identity: identityOf(status)}
	require.NoError(t, voided(review, status, got[0]))
	assert.EqualError(t, voided(review, status, one[0]), "not run: which releases are old changed since the review")

	review.Prune = &ops.PruneResult{Removed: []string{"1.0.0", "0.9.0"}}
	require.NoError(t, voided(review, status, got[0]))
	review.Prune.Removed = []string{"1.0.0"}
	assert.EqualError(t, voided(review, status, got[0]), "not run: which releases are old changed since the review", "nor what its dry run would remove")
}

// A prune prints no event: its result is its plan, and its text what the command typed
// prints. No other result is taken for one.
func TestAPrunesDryRunIsRead(t *testing.T) {
	r, ok := reviewOf([]byte(`{"ok":true,"data":{"dry_run":true,"removed":["1.0.0"],"retained":2,"images":{"removed":["a@b"],"kept":[],"skipped":""}}}`))
	require.True(t, ok)
	assert.Equal(t, &ops.PruneResult{DryRun: true, Removed: []string{"1.0.0"}, Retained: 2,
		Images: ops.ImagesPrune{Removed: []string{"a@b"}, Kept: []ops.KeptImage{}}}, r.Prune)
	assert.Equal(t, "would remove 1 release(s): [1.0.0]\nwould remove 1 image(s):\n  a@b\n", r.Plan)
	for _, other := range []string{`{"removed":["a"]}`, `{"images":{}}`, `["wiki"]`} {
		t.Run(other, func(t *testing.T) {
			r, ok := reviewOf([]byte(`{"ok":true,"data":` + other + `}`))
			require.True(t, ok)
			assert.Nil(t, r.Prune)
			assert.Empty(t, r.Plan)
		})
	}
}

// What a change of the domains re-creates is what runs, as the command has it: not a
// one-off, nor a service that is down, and each once.
func TestWhatADomainsChangeRecreates(t *testing.T) {
	assert.Equal(t, []string{"db", "web"}, recreated([]ports.ServiceState{{Name: "web", State: "running"}, {Name: "migrate", State: "running", OneOff: true},
		{Name: "worker", State: "exited"}, {Name: "db", State: "running", Health: ports.HealthUnhealthy}, {Name: "web", State: "running"}}))
}

// A check and a verify had no review to read the installation, so a change
// since does not void them; the line that runs must still be the one offered.
func TestACommandWithNoReviewIsVoidedOnlyByItsLine(t *testing.T) {
	status := ops.Status{InstallationID: "inst_2", CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0")}}
	check := tty.ConsoleAction{Args: []string{"update", "--check"}, Line: "morzer update --check", Direct: true}
	require.NoError(t, voided(tty.ConsoleReview{Action: check}, status, check))
	assert.ErrorContains(t, voided(tty.ConsoleReview{Action: check}, status, tty.ConsoleAction{Line: "sudo morzer update --check", Direct: true}),
		"not the one reviewed")
	backup := tty.ConsoleAction{Args: []string{"backup"}, Line: "morzer backup"}
	assert.ErrorContains(t, voided(tty.ConsoleReview{Action: backup}, status, backup), "changed since the review",
		"a reviewed command still is")
}

// The command is the running executable, by its path, with the scope and the
// action's arguments as its argv: no shell is between.
func TestTheDelegatedCommandIsThisExecutableWithNoShell(t *testing.T) {
	cmd := delegated("/opt/morzer/bin/morzer", []string{"--product=demo"}, []string{"restart", "--", "a b;c"}, false)
	assert.Equal(t, "/opt/morzer/bin/morzer", cmd.Path)
	assert.Equal(t, []string{"/opt/morzer/bin/morzer", "--product=demo", "restart", "--", "a b;c"}, cmd.Args)

	// Decision 12: root the console does not have is asked for by sudo,
	// never by the console: by sudo -v before, so the command is sudo -n
	// (spec 0085 row 2).
	cmd = delegated("/opt/morzer/bin/morzer", []string{"--product=demo"}, []string{"backup"}, true)
	assert.Equal(t, []string{"sudo", "-n", "/opt/morzer/bin/morzer", "--product=demo", "backup"}, cmd.Args)
}

// Decision 12: sudo is added only where the console is not root and the
// installation is in the system tree.
func TestSudoIsAddedOnlyForTheSystemTreeWithoutRoot(t *testing.T) {
	uid, w := effectiveUID, writable
	t.Cleanup(func() { effectiveUID, writable = uid, w })
	system := domain.PathsUnder("/", "demo")
	user := domain.UserPaths("/home/op/.local/share", "/run/user/1000", "demo")
	for _, tc := range []struct {
		name     string
		uid      int
		paths    domain.Paths
		writable bool
		want     bool
	}{
		{"root on the system tree", 0, system, false, false},
		{"a user on the system tree", 1000, system, false, true},
		{"a user on a --root they own", 1000, system, true, false},
		{"a user in their own tree", 1000, user, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			effectiveUID = func() int { return tc.uid }
			writable = func(string) bool { return tc.writable }
			assert.Equal(t, tc.want, needsSudo(tc.paths))
		})
	}
}

// T5: a command off the allowlist is offered only to copy: never reviewed,
// never run.
func TestACommandOffTheAllowlistIsOnlyCopied(t *testing.T) {
	status := ops.Status{
		InstallationID: "inst_1",
		CurrentRelease: &domain.ReleaseRecord{Version: version(t, "1.2.0"), Digest: "sha256:aa"},
		LastBackup:     &ops.BackupSummary{ID: "20261030T065625Z"},
	}
	services := []ports.ServiceState{{Name: "web"}, {Name: "api"}, {Name: "migrate", OneOff: true}}
	scope := []string{"--product=demo"}
	copies := copyOnly(status, services, scope)
	var lines []string
	for _, a := range copies {
		assert.True(t, a.CopyOnly, a.Label)
		lines = append(lines, a.Line)
		_, err := offeredAction(append(actionsFor(status, services, nil, nil, scope), copies...), "demo", a)
		assert.ErrorContains(t, err, "is not an action the console offers", "%s runs from the console", a.Label)
	}
	assert.Equal(t, []string{
		"morzer --product=demo restart -- api web",
		"morzer --product=demo stop",
	}, lines)
}

// T12: an action the allowlist does not name now is refused, whatever the
// console was told.
func TestAnActionTheAllowlistDoesNotNameIsRefused(t *testing.T) {
	offered := []tty.ConsoleAction{{Args: []string{"backup"}}}
	_, err := offeredAction(offered, "demo", tty.ConsoleAction{Args: []string{"backup"}})
	assert.NoError(t, err)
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
			_, err := offeredAction(offered, "demo", tty.ConsoleAction{Args: tc.args})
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

// Decision 12: the line run is the line reviewed. One that gained or lost
// sudo since voids the review.
func TestAReviewIsVoidedByALineThatChanged(t *testing.T) {
	status := ops.Status{InstallationID: "inst_1"}
	review := tty.ConsoleReview{Identity: identityOf(status), Action: tty.ConsoleAction{Args: []string{"backup"}, Line: "morzer backup"}}
	assert.NoError(t, voided(review, status, review.Action))
	sudo := review.Action
	sudo.Sudo, sudo.Line = true, "sudo morzer backup"
	assert.EqualError(t, voided(review, status, sudo), "not run: the command is now `sudo morzer backup`, not the one reviewed")
}

// The review is the command's own run with --dry-run after the scope: what it
// prints is the plan, a non-zero exit a refusal, and one that cannot start an
// error. A shell stands in for the executable, taking the scope as its script.
func TestTheReviewIsTheCommandsOwnDryRun(t *testing.T) {
	review, err := dryRun(t.Context(), "/bin/sh", []string{"-c", `echo "planned $0 $1 $2"`}, nil, false)
	require.NoError(t, err)
	assert.True(t, review.Passed)
	assert.Equal(t, "planned --dry-run --json --verbose\n", review.Plan, "output that is no envelope is shown as printed")

	review, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "echo refused >&2; exit 4"}, nil, false)
	require.NoError(t, err, "a refusal is a review, not an error")
	assert.False(t, review.Passed)
	assert.Equal(t, "refused\n", review.Plan)

	// Not the console's terminal, which holds the operator's keys: a prompt
	// finds nothing to read and does not wait.
	r, w, err := os.Pipe()
	require.NoError(t, err)
	_, _ = w.WriteString("y\n")
	require.NoError(t, w.Close())
	stdin := os.Stdin
	os.Stdin = r
	t.Cleanup(func() { os.Stdin = stdin; _ = r.Close() })
	review, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "read line && echo answered || echo nothing to read"}, nil, false)
	require.NoError(t, err)
	assert.Equal(t, "nothing to read\n", review.Plan)

	_, err = dryRun(t.Context(), "/nonexistent/morzer", nil, nil, false)
	assert.ErrorContains(t, err, "the dry run did not start")

	review, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "head -c 70000 /dev/zero | tr '\\0' x"}, nil, false)
	require.NoError(t, err)
	assert.Equal(t, consolePlanLimit, strings.Count(review.Plan, "x"))
	assert.True(t, strings.HasSuffix(review.Plan, "x\n… (cut at 64 KiB)\n"), "the note on a line of its own")
}

// The review reads as the dry run typed: its events as the command prints
// them off a terminal, its refusal as printError writes it, then its standard
// error. The plan's step ids come with it, for the console to time. The
// envelope is written with printf: a Mac's sh echo turns its \n into a newline.
func TestTheReviewReadsTheDryRunsEnvelope(t *testing.T) {
	planned := `{"ok": true, "events": [
		{"kind": "message", "level": "warn", "message": "the release notes name a breaking change"},
		{"kind": "message", "level": "debug", "message": "read the manifest"},
		{"kind": "plan", "plan": [
		{"id": "pre-update-backup", "description": "back up first", "will_run": true},
		{"id": "render-configuration", "description": "render", "will_run": true, "diff": "-a=1\n+a=2"},
		{"id": "pull-images", "description": "pull", "will_run": false, "reason": "already present"}]}]}`
	// --verbose streams each event to standard error as JSONL, beside its
	// log line: the envelope carries them, and they are not shown twice.
	streamed := `level=INFO msg=check kind=check check_id=tools.docker check_status=ok` + "\n" +
		`{"kind":"check","level":"info","check":{"id":"tools.docker","status":"ok"}}`
	review, err := dryRun(t.Context(), "/bin/sh", []string{"-c", "printf '%s\\n' '" + planned + "'; " +
		"printf '%s\\n' '" + streamed + "' >&2; echo 'noticed' >&2"}, nil, false)
	require.NoError(t, err)
	assert.True(t, review.Passed)
	assert.Equal(t, "warning: the release notes name a breaking change\n"+
		"  + [1/3] back up first\n"+
		"  + [2/3] render\n"+
		"      -a=1\n"+
		"      +a=2\n"+
		"  = [3/3] pull  (already present)\n"+
		"\n"+
		"this is a plan; nothing was changed\n"+
		"noticed\n", review.Plan)
	assert.Equal(t, []tty.ReviewStep{
		{ID: "pre-update-backup", Description: "back up first", WillRun: true},
		{ID: "render-configuration", Description: "render", WillRun: true},
		{ID: "pull-images", Description: "pull"},
	}, review.Steps)

	refused := `{"ok": false, "error": {"code": "LOCK_HELD", "message": "the deployment lock is held", "hint": "wait for update op_1"}}`
	review, err = dryRun(t.Context(), "/bin/sh", []string{"-c", "printf '%s\\n' '" + refused + "'; exit 1"}, nil, false)
	require.NoError(t, err)
	assert.False(t, review.Passed)
	assert.Equal(t, "\nerror: the deployment lock is held\nhint:  wait for update op_1\n", review.Plan)
}

// An envelope longer than the console shows is read whole: its steps come
// with it and its text is cut where it is drawn. One longer than it reads is
// not a review that passes.
func TestALongDryRunIsReadWholeOrNotPassed(t *testing.T) {
	diff := strings.Repeat(`+line of a long configuration diff\n`, 4000) // ~140 KiB
	long := `{"ok": true, "events": [{"kind": "plan", "plan": [` +
		`{"id": "render-configuration", "description": "render", "will_run": true, "diff": "` + diff + `"}]}]}`
	path := filepath.Join(t.TempDir(), "envelope.json")
	require.NoError(t, os.WriteFile(path, []byte(long+"\n"), 0o600))

	review, err := dryRun(t.Context(), "/bin/sh", []string{"-c", `cat "$1"`, "sh", path}, nil, false)
	require.NoError(t, err)
	assert.True(t, review.Passed)
	assert.Equal(t, []tty.ReviewStep{{ID: "render-configuration", Description: "render", WillRun: true}}, review.Steps,
		"the steps of an envelope longer than the console shows")
	assert.NotContains(t, review.Plan, `"ok"`, "the envelope is read, not shown")
	assert.LessOrEqual(t, len(review.Plan), consolePlanLimit+200)
	assert.Contains(t, review.Plan, "cut at 64 KiB")

	huge := filepath.Join(t.TempDir(), "huge.json")
	require.NoError(t, os.WriteFile(huge, []byte(strings.Repeat(" ", consoleEnvelopeLimit)+long), 0o600))
	review, err = dryRun(t.Context(), "/bin/sh", []string{"-c", `cat "$1"`, "sh", huge}, nil, false)
	require.NoError(t, err)
	assert.False(t, review.Passed, "a dry run the console could not read whole does not pass")
	assert.Contains(t, review.Plan, "run it typed")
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

// A download fetches what the followed channel points at: one reviewed on
// another channel does not run.
func TestAnotherChannelVoidsTheReview(t *testing.T) {
	stage := tty.ConsoleAction{Args: []string{"update", "--stage"}, Line: "morzer update --stage"}
	was := ops.Status{InstallationID: "inst_demo", Following: &ops.Following{Channel: "oci://registry.example/demo/bundle:stable"}}
	review := tty.ConsoleReview{Identity: identityOf(was), Action: stage}
	require.NoError(t, voided(review, was, stage))
	now := was
	now.Following = &ops.Following{Channel: "oci://registry.example/demo/bundle:beta"}
	err := voided(review, now, stage)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the channel it follows")

	// As the console offers it, with no review: what it says it fetches is what it is of.
	offered := func(st ops.Status) tty.ConsoleAction {
		acts := actionsFor(st, nil, nil, nil, nil)
		i := slices.IndexFunc(acts, func(a tty.ConsoleAction) bool { return slices.Contains(a.Args, "--stage") })
		require.GreaterOrEqual(t, i, 0)
		require.True(t, acts[i].Direct)
		return acts[i]
	}
	was.CurrentRelease = &domain.ReleaseRecord{Version: version(t, "1.2.0")}
	now.CurrentRelease = was.CurrentRelease
	started := tty.ConsoleReview{Action: offered(was), Passed: true}
	require.NoError(t, voided(started, was, offered(was)))
	assert.EqualError(t, voided(started, now, offered(now)), "not run: the channel it follows changed since")
	other := was
	other.Following = &ops.Following{Channel: "oci://elsewhere.example/demo/bundle:stable"}
	assert.EqualError(t, voided(started, other, offered(other)), "not run: the channel it follows changed since", "of one name in another place")
}
