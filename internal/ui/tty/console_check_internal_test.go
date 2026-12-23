package tty

import (
	"errors"
	"slices"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Spec 0085 P4: what the console checks, downloads, verifies and restores.

var (
	checkAct = ConsoleAction{Label: "check for updates", Args: []string{"update", "--check"},
		Line: "morzer --product=demo update --check", Direct: true}
	stageAct = ConsoleAction{Label: "download stable", Args: []string{"update", "--stage"},
		Line: "morzer --product=demo update --stage"}
	verifyAct = ConsoleAction{Label: "verify bkp_1", Args: []string{"backup", "verify", "--", "bkp_1"},
		Line: "morzer --product=demo backup verify -- bkp_1", Direct: true, Backup: "bkp_1"}
	restoreAct = ConsoleAction{Label: "restore bkp_1", Args: []string{"restore", "--backup=bkp_1", "--force"},
		Line: "morzer --product=demo restore --backup=bkp_1 --force --confirm=<installation id>", Backup: "bkp_1", Confirm: "inst_demo"}
)

// landRun lands what cmd started, as the program would, until the command
// runs or asks for nothing more of the console.
func landRun(m *consoleModel, cmd tea.Cmd) {
	for cmd != nil {
		switch msg := cmd().(type) {
		case offerMsg, reviewMsg, startedMsg, elevateMsg:
			_, cmd = m.Update(msg)
			if _, ok := msg.(startedMsg); ok {
				return
			}
		default:
			return
		}
	}
}

// demoReleases is demo's Releases tab, 1.2.0 running and 1.1.0 kept.
func demoReleases(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	st := demoStatus()
	st.Following = &ops.Following{Channel: "oci://registry.example/demo/bundle:stable"}
	m := overviewWith(t, f, st)
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"demo": {
		{Version: domain.MustParseVersion("1.2.0"), Current: true}, {Version: domain.MustParseVersion("1.1.0"), Previous: true}}}, nil)
	return m
}

// Rows 32, 33 and 38, and §5.7: c runs update --check with no review; its
// panel ends with what it found, which Releases then lists newest first, not
// here, with the channel's download on it.
func TestACheckRunsWithNoReviewAndItsFindIsListed(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct, stageAct}}
	m := demoReleases(t, f)
	assert.Contains(t, buttonsOf(m), "Check for updates  c")
	assert.Contains(t, shown(m), "not checked", "the footer, before a check")
	assert.NotContains(t, shown(m), "Download", "row 38: the download is the newest found row's")
	m.checks = map[string]checked{"other": {at: m.now()}}
	assert.Contains(t, shown(m), "not checked", "another installation's check is not this one's")
	m.checks = nil

	landRun(m, m.key("c"))
	assert.Empty(t, f.reviewed, "a check changes nothing: no review (row 32)")
	require.Len(t, f.handed, 1)
	assert.Equal(t, checkAct.Args, f.handed[0].Action.Args)
	assert.Empty(t, f.handed[0].Identity, "no review read the installation")
	require.NotNil(t, m.run)

	ended(t, m, `{"ok":true,"data":{"installed":"1.2.0","latest":"1.4.0","available":true,"considered":3}}`, nil)
	assert.Contains(t, shown(m), "Newest found: 1.4.0", "row 33: what it found ends its run")
	press(m, "enter")
	require.Nil(t, m.run)

	out := shown(m)
	assert.Contains(t, out, "newest found")
	assert.Contains(t, out, "not on this machine")
	assert.Contains(t, out, "checked just now")
	row, ok := m.currentRow(int(viewReleases))
	require.True(t, ok)
	assert.Equal(t, foundKey("demo"), row.key, "newest first (§5.7)")
	assert.Contains(t, buttonsOf(m), "Download stable  u", "row 38: by the channel's name")

	drain(m, m.key("u"))
	require.Len(t, f.reviewed, 1, "a download is reviewed")
	assert.Equal(t, stageAct.Args, f.reviewed[0].Args)
}

// A check that found nothing newer says so, and one that failed lists no
// newest found row.
func TestACheckThatFoundNothingOrFailedListsNoNewestFound(t *testing.T) {
	for _, tc := range []struct {
		name, envelope, says, cell string
		exit                       error
	}{
		{"up to date", `{"ok":true,"data":{"installed":"1.2.0","available":false}}`, "Up to date", "up to date", nil},
		{"failed", `{"ok":false,"error":{"message":"no release source recorded"}}`, "no release source recorded",
			"cannot check: no release source recorded", errors.New("exit status 1")},
		{"unreadable", `{"ok":true,"data":"not an object"}`, "", "cannot check: its result could not be read", nil},
		{"newer, kept here", `{"ok":true,"data":{"installed":"1.2.0","latest":"1.3.0","available":true}}`, "Newest found: 1.3.0",
			"newest found: 1.3.0", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAct{actions: []ConsoleAction{checkAct}}
			m := demoReleases(t, f)
			// 1.3.0 is kept after a rollback: it is listed already.
			machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"demo": {
				{Version: domain.MustParseVersion("1.3.0")}, {Version: domain.MustParseVersion("1.2.0"), Current: true}}}, nil)
			landRun(m, m.key("c"))
			require.NotNil(t, m.run)
			ended(t, m, tc.envelope, tc.exit)
			if tc.says != "" {
				assert.Contains(t, shown(m), tc.says)
			}
			assert.Equal(t, tc.cell, m.checks["demo"].said())
			_, found := m.newestFound("demo")
			assert.False(t, found)
		})
	}
}

// Row 33: a download's panel ends with what it staged, or that the channel
// had nothing new.
func TestADownloadSaysWhatItStaged(t *testing.T) {
	for _, tc := range []struct{ name, data, says string }{
		{"staged", `{"ref":"stable","moved":true,"candidate":{"version":"1.4.0","root":"/var/lib/morzer/releases/1.4.0"}}`, "Staged 1.4.0"},
		{"unchanged", `{"ref":"stable","moved":false}`, "Up to date"},
		{"refused", `{"ref":"stable","moved":true,"candidate":{"refused":"1.4.0 is not newer"}}`, "Refused: 1.4.0 is not newer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := &fakeAct{actions: []ConsoleAction{stageAct}, review: ConsoleReview{Plan: "would stage", Passed: true}}
			m := demoReleases(t, f)
			drain(m, m.openAct())
			i := 0
			drain(m, m.startReview(i))
			require.Equal(t, actReview, m.acting.stage)
			landRun(m, m.key("y"))
			require.NotNil(t, m.run)
			assert.Contains(t, shown(m), "Downloading", "no update: it installs nothing")
			ended(t, m, `{"ok":true,"data":`+tc.data+`}`, nil)
			assert.Contains(t, shown(m), tc.says)
			assert.Contains(t, shown(m), "Downloaded")
		})
	}
}

// demoBackups is demo's Backups tab, bkp_1 listed.
func demoBackups(t *testing.T, f *fakeAct) *consoleModel {
	t.Helper()
	m := overviewWith(t, f, demoStatus())
	press(m, "4")
	answer(m, panelBackups, []ports.BackupRef{{ID: "bkp_1", At: at(3 * time.Hour)}}, nil)
	return m
}

// Row 37: e opens a field for the installation id before any review; what
// was typed is reviewed, every letter of it, and esc closes the field. v
// verifies with no review (row 32).
func TestARestoreAsksForTheInstallationIdFirst(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup, verifyAct, restoreAct}, review: ConsoleReview{Plan: "would restore", Passed: true}}
	m := demoBackups(t, f)
	assert.Contains(t, buttonsOf(m), "Restore it  e")
	assert.Contains(t, buttonsOf(m), "Verify it  v")

	drain(m, m.key("e"))
	require.NotNil(t, m.acting)
	require.Equal(t, actTyping, m.acting.stage)
	assert.Empty(t, f.reviewed, "nothing is reviewed before the id is typed")
	out := previewText(m)
	assert.Contains(t, out, "Type the installation's id to go on:")
	assert.Contains(t, out, "inst_demo")
	assert.Regexp(t, `--force -- ?confirm=<installation id>`, out)
	assert.Empty(t, litOff(m), "nothing typed, nothing to review")
	press(m, "enter")
	assert.Empty(t, f.reviewed)

	for _, k := range []string{"q", "x", "backspace", "space", "c"} {
		press(m, k)
	}
	require.NotNil(t, m.acting, "q is a letter here, not quit")
	assert.Equal(t, "q c", m.acting.field)
	assert.Equal(t, "Review it enter", litOff(m)[0].text)
	assert.Contains(t, previewText(m), "[q c▏", "what is typed")
	press(m, "esc")
	assert.Nil(t, m.acting, "esc cancels")

	drain(m, m.key("e"))
	for _, k := range []string{"i", "n", "s", "t"} {
		press(m, k)
	}
	drain(m, m.key("enter"))
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, "inst", f.reviewed[0].Typed, "given to restore as typed: the console compares nothing")
	assert.Equal(t, restoreAct.Args, f.reviewed[0].Args, "the offered argv, so the allowlist still names it")
	assert.Equal(t, actReview, m.acting.stage)
	press(m, "esc")

	landRun(m, m.key("v"))
	require.Len(t, f.reviewed, 1, "a verify changes nothing: no review")
	require.NotEmpty(t, f.handed)
	assert.Equal(t, verifyAct.Args, f.handed[len(f.handed)-1].Action.Args)
}

// Row 29: c under All installations checks every installation with a
// release, one after another; one that fails does not stop the rest, and
// NEWEST FOUND shows what each found.
func TestCheckingEveryInstallationChecksEachInTurn(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}}
	m := everyConsole(t, f)
	gamma := summary("gamma", "1.0.0", "")
	gamma.Current = nil
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", ""), "gamma": gamma}, nil)
	press(m, "3")
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{
		"alpha": {{Version: domain.MustParseVersion("1.0.0"), Current: true}},
		"beta":  {{Version: domain.MustParseVersion("2.0.0"), Current: true}},
		"gamma": {}}, nil)
	assert.Contains(t, buttonsOf(m), "Check every one  c")

	landRun(m, m.key("c"))
	require.NotNil(t, m.run)
	assert.Equal(t, "alpha", m.run.product)
	ended(t, m, `{"ok":false,"error":{"message":"no release source recorded"}}`, errors.New("exit status 1"))

	require.NotNil(t, m.acting, "beta is checked next, alpha's failure notwithstanding")
	assert.Equal(t, "beta", m.acting.product)
	landRun(m, func() tea.Msg { return offerMsg{gen: m.acting.gen, actions: f.actions} })
	require.NotNil(t, m.run)
	assert.Equal(t, "beta", m.run.product)
	ended(t, m, `{"ok":true,"data":{"installed":"2.0.0","latest":"2.1.0","available":true}}`, nil)
	assert.Nil(t, m.acting, "gamma has no release to check")
	assert.Empty(t, m.toCheck)
	press(m, "enter")

	assert.Equal(t, "cannot check: no release source recorded", m.checks["alpha"].said())
	assert.Equal(t, "newest found: 2.1.0", m.checks["beta"].said())
	_, checked := m.checks["gamma"]
	assert.False(t, checked)
	out := shown(m)
	assert.Contains(t, out, "cannot check")
	assert.Contains(t, out, "2.1.0")
	assert.Contains(t, out, "checked just now")
}

// A check the next installation is not offered drops the rest: no palette
// opens on its own mid-way, and no later run picks the queue up.
func TestAnInstallationNotOfferedACheckEndsTheQueue(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "1.0.0", ""), "gamma": summary("gamma", "1.0.0", "")}, nil)
	landRun(m, m.checkEvery())
	require.NotNil(t, m.run)
	ended(t, m, `{"ok":true,"data":{"installed":"1.0.0"}}`, nil)
	require.NotNil(t, m.acting)
	m.Update(offerMsg{gen: m.acting.gen, err: errors.New("cannot read beta")})
	assert.Empty(t, m.toCheck, "gamma waits for the next c")
}

// Row 8: ctrl+p under All installations has every installation's group.
func TestThePaletteChecksEveryInstallation(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	drain(m, m.key("ctrl+p"))
	assert.Contains(t, shown(m), "Every installation")
	assert.Contains(t, shown(m), "Check every installation for updates")

	one := overviewWith(t, &fakeAct{actions: []ConsoleAction{checkAct}}, demoStatus())
	drain(one, one.key("ctrl+p"))
	assert.NotContains(t, shown(one), "Check every installation")
}

// Rows 14 and 16: a check, a download and a verify are named for what they
// do, never as the update or backup their first word is; Activity's chips
// file none of them, as none is an operation of that type.
func TestARunIsNamedForWhatItDoes(t *testing.T) {
	m := demoReleases(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	landRun(m, m.key("c"))
	require.NotNil(t, m.run)
	assert.Contains(t, shown(m), "Checking for updates")
	assert.Contains(t, m.runChip(), "Check")
	assert.NotContains(t, m.runChip(), "pdate")
	assert.NotContains(t, columnText(m, paneRail), "Update ")

	m = demoBackups(t, &fakeAct{actions: []ConsoleAction{verifyAct}})
	landRun(m, m.key("v"))
	require.NotNil(t, m.run)
	assert.Contains(t, shown(m), "Verifying")
	for i, c := range activityChips {
		if c == "backups" {
			m.nav.chip = i
		}
	}
	assert.False(t, m.inChip(opTypeOf(verifyAct.Args), levelRunning), "a verify is no backup")
	ended(t, m, `{"ok":true,"data":{}}`, nil)
	out := shown(m)
	assert.Contains(t, out, "Verified bkp_1", "row 41: one step, then its result")
	assert.NotContains(t, out, "Backed up")
}

// Row 29: a check of every installation's that does not start says why on
// its row, and the round ends there.
func TestACheckThatDoesNotStartEndsTheRound(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}, voided: errors.New("the installation changed")}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "")}, nil)
	press(m, "3")
	landRun(m, m.key("c"))
	assert.Nil(t, m.run)
	assert.Equal(t, "cannot check: the installation changed", m.checks["alpha"].said())
	assert.Empty(t, m.toCheck, "beta waits for the next c")
	_, checked := m.checks["beta"]
	assert.False(t, checked)
}

// Row 17: while a run goes, checking every installation is drawn faint as
// every button that would start one is.
func TestCheckingEveryInstallationIsFaintWhileARunGoes(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	press(m, "3")
	faint := func() bool {
		i := slices.IndexFunc(m.buttons(), func(b button) bool { return b.key == "c" })
		require.GreaterOrEqual(t, i, 0)
		return m.buttons()[i].faint
	}
	assert.False(t, faint())
	landRun(m, m.key("c"))
	require.NotNil(t, m.run)
	assert.True(t, faint())
}

// Row 7: the palette shows c beside checking every installation only where
// c does it, on Releases.
func TestThePalettesCheckKeyIsShownWhereItWorks(t *testing.T) {
	m := everyConsole(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	key := func() string {
		i := slices.IndexFunc(m.paletteRows(), func(r paletteRow) bool { return r.label == "check every installation for updates" })
		require.GreaterOrEqual(t, i, 0)
		return m.paletteRows()[i].key
	}
	assert.Empty(t, key(), "c does nothing on the Overview")
	press(m, "3")
	assert.Equal(t, "c", key())
}

// §5.7: what a check found belongs to the installation it checked; another
// installation under the name starts unchecked.
func TestAReplacedInstallationIsNotChecked(t *testing.T) {
	m := demoReleases(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	landRun(m, m.key("c"))
	ended(t, m, `{"ok":true,"data":{"installed":"1.2.0","latest":"1.3.0","available":true}}`, nil)
	_, found := m.newestFound("demo")
	require.True(t, found)
	m.name(&observation{names: m.names}, "demo", "inst_demo")
	_, found = m.newestFound("demo")
	assert.True(t, found, "the same installation keeps it")
	m.name(&observation{names: m.names}, "demo", "inst_other")
	_, checked := m.checks["demo"]
	assert.False(t, checked)
}

// Row 37: the installation id, pasted, is typed into the field, on one line.
func TestTheRestoreFieldTakesAPaste(t *testing.T) {
	m := demoBackups(t, &fakeAct{actions: []ConsoleAction{verifyAct, restoreAct}})
	drain(m, m.key("e"))
	require.Equal(t, actTyping, m.acting.stage)
	m.Update(tea.PasteMsg{Content: "inst_\x1b[2Jdemo\n"})
	assert.Equal(t, "inst_demo", m.acting.field)
}

// Row 29: a check of every installation's that the console is not offered,
// or whose offer fails, says why on its row.
func TestACheckNotOfferedSaysWhy(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{checkAct}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{
		"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "1.0.0", "")}, nil)
	m.checks = map[string]checked{"beta": {at: m.now()}}
	landRun(m, m.checkEvery())
	ended(t, m, `{"ok":true,"data":{"installed":"1.0.0"}}`, nil)
	require.NotNil(t, m.acting)
	m.Update(offerMsg{gen: m.acting.gen, err: errors.New("cannot read beta")})
	assert.Equal(t, "cannot check: cannot read beta", m.checks["beta"].said(), "not the up to date of before")
}

// Row 7: checking every installation is drawn, and named in the palette,
// only once a summary names one with a release to check.
func TestCheckingEveryInstallationWaitsForOneToCheck(t *testing.T) {
	m := everyConsole(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	press(m, "3")
	drawn := func() bool { return slices.ContainsFunc(m.buttons(), func(b button) bool { return b.key == "c" }) }
	listed := func() bool {
		return slices.ContainsFunc(m.paletteRows(), func(r paletteRow) bool { return r.label == "check every installation for updates" })
	}
	assert.False(t, drawn(), "no summary read yet")
	assert.False(t, listed())
	gamma := summary("gamma", "1.0.0", "")
	gamma.Current = nil
	machine(m, panelSummaries, map[string]ops.Summary{"gamma": gamma}, nil)
	assert.False(t, drawn(), "none has a release")
	machine(m, panelSummaries, map[string]ops.Summary{"gamma": gamma, "alpha": summary("alpha", "1.0.0", "")}, nil)
	assert.True(t, drawn())
	assert.True(t, listed())
}

// What a download says it was refused for is cleaned as every line is.
func TestARefusalIsCleaned(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{stageAct}, review: ConsoleReview{Plan: "would stage", Passed: true}}
	m := demoReleases(t, f)
	drain(m, m.openAct())
	drain(m, m.startReview(0))
	landRun(m, m.key("y"))
	ended(t, m, `{"ok":true,"data":{"ref":"stable","moved":true,"candidate":{"refused":"no\u001b]0;owned\u0007\u001b[2J"}}}`, nil)
	out := m.View().Content
	assert.Contains(t, out, "Refused: no")
	assert.NotContains(t, out, "\x1b]0;owned")
	assert.NotContains(t, out, "\x1b[2J")
}

// §5.7: a release is not on this machine only by a list that was read.
func TestANewestFoundIsNotClaimedAbsentByAFailedRead(t *testing.T) {
	m := demoReleases(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	// The list read before fails, keeping 1.2.0 and 1.1.0 on screen.
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{}, map[string]error{"demo": errors.New("cannot read the releases")})
	landRun(m, m.key("c"))
	ended(t, m, `{"ok":true,"data":{"installed":"1.2.0","latest":"1.3.0","available":true}}`, nil)
	_, found := m.newestFound("demo")
	assert.False(t, found)
	assert.Equal(t, "1.3.0", ansi.Strip(m.foundCell("demo")), "what the check found is still said")
}

// Row 37: the field's question names the whole installation id, wrapped
// where the box is narrow.
func TestTheRestoreQuestionWraps(t *testing.T) {
	long := restoreAct
	long.Confirm = "inst_0123456789abcdef0123456789abcdef0123456789"
	m := demoBackups(t, &fakeAct{actions: []ConsoleAction{verifyAct, long}})
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	drain(m, m.key("e"))
	require.Equal(t, actTyping, m.acting.stage)
	assert.Contains(t, shown(m), long.Confirm)
	assertFits(t, m)
}

// §5.7: a check belongs to the installation it checked. One replaced while
// every installation is chosen, which no status read notices, or while its
// check still runs, starts unchecked.
func TestACheckBelongsToTheInstallationItChecked(t *testing.T) {
	t.Run("replaced under all of them", func(t *testing.T) {
		f := &fakeAct{actions: []ConsoleAction{checkAct}}
		m := everyConsole(t, f)
		machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
		press(m, "3")
		landRun(m, m.key("c"))
		ended(t, m, `{"ok":true,"data":{"installed":"1.0.0","latest":"1.1.0","available":true}}`, nil)
		press(m, "enter")
		assert.Equal(t, "1.1.0", ansi.Strip(m.foundCell("alpha")))
		other := summary("alpha", "1.0.0", "")
		other.InstallationID = "inst_other"
		machine(m, panelSummaries, map[string]ops.Summary{"alpha": other}, nil)
		assert.Equal(t, m.none(), m.foundCell("alpha"))
		_, found := m.newestFound("alpha")
		assert.False(t, found)
		assert.Contains(t, shown(m), "not checked")
	})
	t.Run("replaced while it runs", func(t *testing.T) {
		m := demoReleases(t, &fakeAct{actions: []ConsoleAction{checkAct}})
		landRun(m, m.key("c"))
		require.NotNil(t, m.run)
		m.name(&observation{names: m.names}, "demo", "inst_other")
		ended(t, m, `{"ok":true,"data":{"installed":"1.2.0","latest":"1.3.0","available":true}}`, nil)
		_, found := m.newestFound("demo")
		assert.False(t, found, "inst_demo's find is not inst_other's")
		assert.Equal(t, m.none(), m.foundCell("demo"))
	})
}

// Row 29: a check that could not be made says why where it is listed: one
// installation's footer, every installation's row detail.
func TestACheckThatFailedSaysWhy(t *testing.T) {
	failed := `{"ok":false,"error":{"message":"no release source recorded"}}`
	m := demoReleases(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	landRun(m, m.key("c"))
	ended(t, m, failed, errors.New("exit status 1"))
	press(m, "esc")
	assert.Equal(t, "cannot check: no release source recorded, checked just now", ansi.Strip(m.tableKeys()))

	every := everyConsole(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	machine(every, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", "")}, nil)
	press(every, "3")
	machine(every, panelAllReleases, map[string][]ops.ReleaseEntry{"alpha": {{Version: domain.MustParseVersion("1.0.0"), Current: true}}}, nil)
	landRun(every, every.key("c"))
	ended(t, every, failed, errors.New("exit status 1"))
	assert.Contains(t, previewText(every), "cannot check: no release source recorded")
}
