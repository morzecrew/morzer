package tty

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Fewer keys to the same end (spec 0088).

// updatable is demo, on 1.2.0, whose channel has 1.3.0: what is offered follows what is
// on the machine, as the CLI's does.
type updatable struct {
	*fakeAct
	staged bool
}

func updatableConsole(t *testing.T) (*consoleModel, *updatable) {
	t.Helper()
	u := &updatable{fakeAct: &fakeAct{review: ConsoleReview{Plan: "would run", Passed: true}}}
	st := demoStatus()
	st.Following = &ops.Following{Channel: "oci://registry.example/demo/bundle:stable", Polled: true}
	st.LastBackup = &ops.BackupSummary{ID: "bkp_1", At: at(0)}
	st.Services = []ports.ServiceState{svcUp}
	m := overviewWith(t, u.fakeAct, st)
	m.act.Offer = func(context.Context, string) ([]ConsoleAction, error) {
		acts := []ConsoleAction{backup, checkAct, stageAct, verifyAct, demoAct("rollback to 1.1.0", "rollback", "--to=1.1.0"),
			{Label: "restart web", Service: "web", Args: []string{"restart", "--", "web"}, Line: "morzer restart -- web"}}
		if u.staged {
			acts = append(acts, demoAct("update to 1.3.0", "update", "--to=1.3.0"))
		}
		return acts, nil
	}
	m.reads.Releases = func(context.Context, string) ([]ops.ReleaseEntry, error) {
		return []ops.ReleaseEntry{{Version: domain.MustParseVersion("1.2.0"), Current: true}, {Version: domain.MustParseVersion("1.1.0"), Previous: true}}, nil
	}
	m.reads.Status = func(context.Context, string) (ops.Status, error) { return st, nil }
	answer(m, panelSync, ops.SyncStatusReport{}, nil)
	onlyDemo(m)
	m.goRow(overviewList, rowRelease)
	return m, u
}

// onlyDemo has the machine's list read as demo alone, as often as it is asked.
func onlyDemo(m *consoleModel) {
	m.reads.Inventory = func(context.Context) ([]ops.InstallationEntry, error) { return entries("demo"), nil }
}

// ran ends the command that runs with data.
func ran(t *testing.T, m *consoleModel, data string) {
	t.Helper()
	require.NotNil(t, m.run)
	clear(m.slots)
	landRead(m, ended(t, m, `{"ok":true,"data":`+data+`}`, nil))
}

// landRead lands what cmd asks for, a run's start among it, and no tick.
func landRead(m *consoleModel, cmd tea.Cmd) { land(m, cmd) }

const (
	found13  = `{"installed":"1.2.0","latest":"1.3.0","available":true}`
	staged13 = `{"ref":"stable","moved":true,"candidate":{"version":"1.3.0","root":"/opt/demo/releases/1.3.0"}}`
)

// Row 10: how many keys each operation takes, pressed here one by one: what each does
// first is asserted, so a key that did nothing is not counted.
func TestHowManyKeysAnOperationTakes(t *testing.T) {
	count := 0
	key := func(m *consoleModel, k string) { count++; landRun(m, m.key(k)) }
	took := func(t *testing.T, want int) {
		t.Helper()
		assert.Equal(t, want, count)
		count = 0
	}

	t.Run("see a release that is out, and install it", func(t *testing.T) {
		m, u := updatableConsole(t)
		key(m, "c")
		ran(t, m, found13)
		assert.Regexp(t, `↑  Release +1\.2\.0 +1\.3\.0 is out`, tableLine(t, m, "Release"))
		assert.Equal(t, "Update to 1.3.0  u", buttonsOf(m)[0])
		took(t, 1)

		count = 1
		key(m, "u")
		assert.Equal(t, stageAct.Args, m.run.action.Args)
		u.staged = true
		ran(t, m, staged13)
		require.Equal(t, sceneReview, m.scene(), "the update's review, by itself")
		assert.Equal(t, []string{"update", "--to=1.3.0"}, m.acting.review.Action.Args)
		assert.Len(t, u.reviewed, 1, "of the update alone")
		key(m, "enter")
		assert.Equal(t, viewRun, m.nav.view, "it stops services, so it has a place")
		ran(t, m, `{}`)
		key(m, "enter")
		assert.Equal(t, viewOverview, m.nav.view)
		assert.Nil(t, m.run)
		took(t, 4)
	})
	t.Run("install one that is downloaded", func(t *testing.T) {
		m, u := updatableConsole(t)
		u.staged = true
		st, _ := m.status()
		st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
		m.reads.Status = func(context.Context, string) (ops.Status, error) { return st, nil }
		answer(m, panelStatus, st, nil)
		require.Equal(t, "Update to 1.3.0  u", buttonsOf(m)[0])
		key(m, "u")
		require.Equal(t, sceneReview, m.scene())
		key(m, "enter")
		assert.Equal(t, []string{"update", "--to=1.3.0"}, m.run.action.Args)
		ran(t, m, `{}`)
		key(m, "enter")
		assert.Equal(t, viewOverview, m.nav.view)
		took(t, 3)
	})
	for name, tc := range map[string]struct {
		do, button string
		args       string
	}{
		"roll back":                {"z", "Roll back to 1.1.0  z", "rollback --to=1.1.0"},
		"restart the only service": {"R", "", "restart -- web"},
	} {
		t.Run(name, func(t *testing.T) {
			m, _ := updatableConsole(t)
			key(m, tc.do)
			require.Equal(t, sceneReview, m.scene())
			key(m, "enter")
			assert.Equal(t, tc.args, strings.Join(m.run.action.Args, " "))
			assert.Equal(t, viewRun, m.nav.view)
			ran(t, m, `{}`)
			key(m, "enter")
			assert.Equal(t, viewOverview, m.nav.view)
			took(t, 3)
		})
	}
	t.Run("back up", func(t *testing.T) {
		m, _ := updatableConsole(t)
		key(m, "b")
		require.Equal(t, sceneReview, m.scene())
		key(m, "enter")
		ran(t, m, `{}`)
		assert.Contains(t, columnText(m, paneTable), "✓ Backed up in")
		took(t, 2)
	})
	t.Run("verify the newest backup, on its row", func(t *testing.T) {
		m, _ := updatableConsole(t)
		m.goRow(overviewList, rowBackup)
		key(m, "v")
		ran(t, m, `{}`)
		assert.Contains(t, columnText(m, paneTable), "✓ Verified in")
		took(t, 1)
	})
	t.Run("remove the old releases", func(t *testing.T) {
		m := goldenOld(t)
		onlyDemo(m)
		key(m, "x")
		require.Equal(t, sceneReview, m.scene())
		key(m, "enter")
		assert.Regexp(t, `[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]  0\.9\.0`, tableLine(t, m, "0.9.0"), "the row it was asked on")
		ran(t, m, `{"removed":["0.9.0"],"images":{}}`)
		assert.Contains(t, columnText(m, paneTable), "✓ Removed old releases in")
		took(t, 2)
	})
	t.Run("set a setting, its row open", func(t *testing.T) {
		m := goldenChange(t, "update.check")
		onlyDemo(m)
		land(m, m.key("enter"))
		count++
		require.Equal(t, sceneReview, m.scene())
		key(m, "enter")
		ran(t, m, `{}`)
		assert.Contains(t, columnText(m, paneTable), "✓ Changed update.check")
		assert.Equal(t, viewConfig, m.nav.view)
		assert.Equal(t, sceneNone, m.scene())
		took(t, 2)
	})
}

// Row 1: from a press to its review the commands are never drawn, the review's buttons
// stay where they are as it fills in, and Enter presses nothing until it has.
func TestAReviewOpensAtOnce(t *testing.T) {
	m, u := updatableConsole(t)
	cmd := m.key("z")
	var titles []string
	see := func() {
		require.Equal(t, sceneReview, m.scene())
		titles = append(titles, strings.TrimSpace(strings.Split(strings.TrimSpace(columnText(m, panePreview)), "\n")[0]))
		assert.Equal(t, "Roll back to 1.1.0", m.buttons()[0].label)
		assert.Equal(t, "Cancel", m.buttons()[1].label)
	}
	see()
	assert.True(t, m.buttons()[0].faint)
	assert.Contains(t, previewText(m), "running its dry run")
	assertFits(t, m)
	assert.Nil(t, m.key("enter"))
	assert.Nil(t, m.run)
	_, cmd = m.Update(cmd())
	see()
	assert.Nil(t, m.key("y"))
	_, _ = m.Update(cmd())
	see()
	assert.False(t, m.buttons()[0].faint)
	assert.Equal(t, []string{"Roll back demo to 1.1.0", "Roll back demo to 1.1.0", "Roll back demo to 1.1.0"}, titles)
	require.Len(t, u.reviewed, 1)

	press(m, "esc")
	cmd = m.key("z")
	press(m, "esc")
	assert.Nil(t, m.acting, "Esc cancels it while it is read")
	m.Update(cmd())
	assert.Equal(t, sceneNone, m.scene(), "and what lands late opens nothing")

	// Not offered after all, the commands are drawn, on what was asked for.
	m.act.Offer = func(context.Context, string) ([]ConsoleAction, error) { return []ConsoleAction{backup}, nil }
	drain(m, m.key("z"))
	assert.Equal(t, sceneCommands, m.scene())
	assert.Equal(t, "rollback to 1.1.0", m.acting.typed)
}

// A dry run that needs root reads the same while sudo is asked: its button faint, and
// nothing of the check a start makes.
func TestADryRunThatNeedsRootReadsTheSame(t *testing.T) {
	act := selfAct
	act.Sudo, act.SudoReview = true, true
	f := &fakeAct{actions: []ConsoleAction{act}, review: ConsoleReview{Passed: true}}
	m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	m.act.Elevate = func(context.Context) (HandOverCommand, error) { return nil, nil }
	cmd := m.key("u")
	for range 2 {
		require.Equal(t, sceneReview, m.scene())
		assert.Contains(t, previewText(m), "running its dry run")
		assert.Equal(t, "Update morzer to 0.27.0", m.buttons()[0].label)
		assert.True(t, m.buttons()[0].faint)
		_, cmd = m.Update(cmd())
	}
	require.True(t, cmd != nil)

	// sudo that has no password from the operator is why there is no dry run.
	for name, fails := range map[string]func(*consoleModel, tea.Cmd){
		"asked for": func(m *consoleModel, cmd tea.Cmd) {
			m.Update(elevatedMsg{gen: m.acting.gen, err: errors.New("sudo: 3 incorrect password attempts")})
		},
		"not there": func(m *consoleModel, cmd tea.Cmd) { m.Update(cmd()) },
	} {
		t.Run(name, func(t *testing.T) {
			m := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
			m.act.Elevate = func(context.Context) (HandOverCommand, error) {
				return nil, errors.New("sudo: 3 incorrect password attempts")
			}
			_, cmd := m.Update(m.key("u")())
			fails(m, cmd)
			assert.Contains(t, previewText(m), "✗ sudo: 3 incorrect password attempts")
			assert.NotContains(t, previewText(m), "running its dry run")
			assert.Equal(t, "Cancel", m.buttons()[0].label, "there is nothing to run")
		})
	}
}

// Row 2: what has no review leaves the screen and the keys, and starts wherever the
// operator went; a restore's question is asked in the place it was asked for in.
func TestWhatHasNothingToDrawLeavesTheScreen(t *testing.T) {
	m, _ := updatableConsole(t)
	cmd := m.key("c")
	assert.Equal(t, sceneNone, m.scene())
	assert.Contains(t, columnText(m, paneTable), "Checking for updates")
	assert.Regexp(t, `[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]  Release`, tableLine(t, m, "Release"))
	press(m, "2")
	assert.Equal(t, viewServices, m.nav.view, "the keys are the place's")
	landRun(m, cmd)
	require.NotNil(t, m.run, "it runs all the same")
	assert.Equal(t, viewServices, m.nav.view)
	assert.Equal(t, place{product: "demo", view: viewOverview}, m.run.from)

	m = demoBackups(t, &fakeAct{actions: []ConsoleAction{restoreAct}})
	cmd = m.key("e")
	assert.Equal(t, sceneNone, m.scene())
	press(m, "2")
	drain(m, cmd)
	assert.Nil(t, m.acting, "its question is not asked over another place")
	press(m, "4")
	drain(m, m.key("e"))
	assert.Equal(t, sceneField, m.scene())
}

// Row 2: what could not be asked for, or did not start, is said beside what was opened
// since, and over the place it was asked in where the operator still is.
func TestWhatDidNotStartIsSaidWhereTheOperatorIs(t *testing.T) {
	refused := errors.New("not run: the lock is held")
	for name, fails := range map[string]func(*consoleModel){
		"its reading": func(m *consoleModel) {
			m.act.Offer = func(context.Context, string) ([]ConsoleAction, error) { return nil, refused }
		},
		"its start": func(m *consoleModel) {
			m.act.Run = func(context.Context, string, ConsoleReview) (ConsoleRun, error) { return ConsoleRun{}, refused }
		},
	} {
		m, _ := updatableConsole(t)
		fails(m)
		cmd := m.key("c")
		press(m, "2")
		land(m, cmd)
		assert.Equal(t, sceneNone, m.scene(), name)
		assert.Nil(t, m.acting, name)
		assert.Contains(t, columnText(m, paneTable), "✗ Check failed: not run: the lock is held", name)
		press(m, "1")
		land(m, m.key("c"))
		assert.NotEqual(t, sceneNone, m.scene(), name)
		assert.Contains(t, shown(m), "the lock is held", name)
	}
	m, _ := updatableConsole(t)
	m.act.Offer = func(context.Context, string) ([]ConsoleAction, error) { return []ConsoleAction{backup}, nil }
	cmd := m.key("c")
	press(m, "2")
	drain(m, cmd)
	assert.Contains(t, columnText(m, paneTable), "✗ Check failed: it is not offered now")

	// A restore's question does not take the keys from what was opened in its place.
	for _, over := range []string{"?", "/"} {
		m := demoBackups(t, &fakeAct{actions: []ConsoleAction{restoreAct}})
		cmd := m.key("e")
		press(m, over)
		scene := m.scene()
		drain(m, cmd)
		assert.Equal(t, scene, m.scene(), over)
		assert.Nil(t, m.acting, over)
	}

	// Chosen among the commands, it holds nothing while it starts either.
	m, _ = updatableConsole(t)
	drain(m, m.openAct())
	for i, a := range m.acting.actions {
		if isCheck(a) {
			m.acting.cursor = i
			cmd = m.startReview(i)
		}
	}
	assert.Equal(t, sceneNone, m.scene())
	press(m, "2")
	assert.Equal(t, viewServices, m.nav.view)
	landRun(m, cmd)
	assert.NotNil(t, m.run)
}

// While every installation is checked, the title says so in every place, and the one
// being checked has the spinner in Releases alone.
func TestACheckOfEveryInstallationIsToldOf(t *testing.T) {
	m := everyConsole(t, &fakeAct{actions: []ConsoleAction{checkAct}})
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "")}, nil)
	press(m, "3")
	press(m, "1")
	landRun(m, m.checkEvery())
	require.NotNil(t, m.run)
	require.True(t, m.run.queued)
	assert.Contains(t, columnText(m, paneTable), "Checking for updates")
	busy := func() (on []string) {
		for _, r := range m.listRows(m.listID()) {
			if m.busy(r) {
				on = append(on, r.key)
			}
		}
		return on
	}
	assert.Empty(t, busy(), "the Overview's row of it says nothing of a check")
	press(m, "3")
	scopedReleases(m)
	assert.Equal(t, []string{m.run.product}, busy())
}

// A release found that is newer than the one downloaded is the one said and gone on to.
func TestAReleaseNewerThanTheOneDownloadedIsGoneOnTo(t *testing.T) {
	m, _ := updatableConsole(t)
	st, _ := m.status()
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
	m.reads.Status = func(context.Context, string) (ops.Status, error) { return st, nil }
	landRun(m, m.key("c"))
	ran(t, m, `{"installed":"1.2.0","latest":"1.4.0","available":true}`)
	answer(m, panelStatus, st, nil)
	assert.Regexp(t, `1\.4\.0 is out`, tableLine(t, m, "Release"))
	assert.Equal(t, "Update to 1.4.0  u", buttonsOf(m)[0])
	assert.Contains(t, previewText(m), "Ready 1.3.0 Newest 1.4.0 not downloaded")
	m.goScope("")
	press(m, "3")
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo", InstallationID: "inst_demo", Current: release("1.2.0"),
		Staged: st.StagedRelease}}, nil)
	clear(m.slots)
	m.readMachine(panelAllStatus)
	machine(m, panelAllStatus, map[string]ops.Status{"demo": st}, nil)
	clear(m.slots)
	m.readMachine(panelAllReleases)
	machine(m, panelAllReleases, map[string][]ops.ReleaseEntry{"demo": {{Version: domain.MustParseVersion("1.3.0"), Staged: true},
		{Version: domain.MustParseVersion("1.2.0"), Current: true}}}, nil)
	assert.Equal(t, "Update to 1.4.0  u", buttonsOf(m)[0], "with every installation chosen too")
	// One staged from the channel may be newer than what a check of its source found.
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.5.0")}
	machine(m, panelSummaries, map[string]ops.Summary{"demo": {Product: "demo", InstallationID: "inst_demo", Current: release("1.2.0"),
		Staged: st.StagedRelease}}, nil)
	assert.Equal(t, "Update to 1.5.0  u", buttonsOf(m)[0])
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}

	m.selectProduct("demo")
	press(m, "1")
	st.Following = nil
	clear(m.slots)
	m.readPanel(panelStatus)
	answer(m, panelStatus, st, nil)
	m.goRow(overviewList, rowRelease)
	assert.Equal(t, "Update to 1.3.0  u", buttonsOf(m)[0], "with no channel to fetch it from, the one that is here")
}

// Rows 4 to 6: a quiet command is told of in every place while it goes, says what came of
// it, and its place goes with it; one that warned keeps its place, and one that failed
// opens it where the operator still is.
func TestAQuietCommandsEnd(t *testing.T) {
	start := func(t *testing.T) *consoleModel {
		m, _ := updatableConsole(t)
		landRun(m, m.key("b"))
		landRun(m, m.key("enter"))
		require.NotNil(t, m.run)
		require.True(t, m.run.quiet)
		return m
	}
	m := start(t)
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Regexp(t, `[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏]  Backup`, tableLine(t, m, "Backup "), "the row it is of, whichever b was pressed on")
	assert.Regexp(t, `✓  Release`, tableLine(t, m, "Release"))
	assert.Contains(t, columnText(m, paneRail), "Backup", "its place is there for its log")
	m.jumpTo(viewConfig)
	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "update.channel", Type: domain.ParamString, Value: "x"}), nil)
	m.nav.edit = &editing{key: "update.channel"}
	require.Equal(t, sceneValue, m.scene())
	assert.Contains(t, columnText(m, paneTable), "Backing up", "over a value open in its row too")
	m.nav.edit = nil
	for _, k := range []string{"2", "4", "1"} {
		press(m, k)
		assert.Contains(t, columnText(m, paneTable), "Backing up")
		assertFits(t, m)
	}
	press(m, "4")
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, columnText(m, paneTable), "✓ Backed up in")
	assert.Nil(t, m.run)
	press(m, "2")
	assert.NotContains(t, columnText(m, paneTable), "Backed up", "until another place is shown")

	m = start(t)
	m.run.warned = []string{"a volume was skipped"}
	ended(t, m, `{"ok":true}`, nil)
	assert.Contains(t, columnText(m, paneTable), "✓ Backed up in")
	assert.Regexp(t, `✓ Backup +done`, columnText(m, paneRail), "there to be read")

	m = start(t)
	ended(t, m, `{"ok":false,"error":{"message":"the disk is full"}}`, errors.New("exit status 1"))
	assert.Equal(t, viewRun, m.nav.view)
	assert.Contains(t, columnText(m, panePreview), "the disk is full")
	press(m, "esc")
	assert.Equal(t, viewOverview, m.nav.view)

	for name, away := range map[string]func(*consoleModel){
		"another place":  func(m *consoleModel) { press(m, "2") },
		"the commands":   func(m *consoleModel) { drain(m, m.key("ctrl+p")) },
		"a filter typed": func(m *consoleModel) { press(m, "/") },
		"the keys":       func(m *consoleModel) { press(m, "?") },
	} {
		m = start(t)
		away(m)
		view := m.nav.view
		ended(t, m, `{"ok":false,"error":{"message":"the disk is full"}}`, errors.New("exit status 1"))
		assert.Equal(t, view, m.nav.view, name)
		assert.Regexp(t, `✗ Backup +failed`, strings.Join(railText(m), "\n"), name)
		presses(m, "esc", "esc")
		if name == "another place" {
			continue
		}
		assert.Contains(t, columnText(m, paneTable), "✗ Backup failed", name)
	}
}

// railText is the places as they are, whatever is over them.
func railText(m *consoleModel) []string {
	var out []string
	for _, l := range placeText(m) {
		out = append(out, stripped(l))
	}
	return out
}

// Row 9: the review a download goes on to never opens over another place, or over what
// is open; there the title says the release is ready, and u reviews it.
func TestAnUpdatesReviewDoesNotPopUp(t *testing.T) {
	downloading := func(t *testing.T) *consoleModel {
		m, u := updatableConsole(t)
		landRun(m, m.key("c"))
		ran(t, m, found13)
		landRun(m, m.key("u"))
		require.True(t, m.run.goesOn)
		u.staged = true
		return m
	}
	for name, away := range map[string]func(*consoleModel){
		"another place": func(m *consoleModel) { press(m, "2") },
		"the commands":  func(m *consoleModel) { drain(m, m.key("ctrl+p")) },
		"the keys":      func(m *consoleModel) { press(m, "?") },
		"a log":         func(m *consoleModel) { press(m, "l") },
		"a filter":      func(m *consoleModel) { press(m, "/") },
	} {
		m := downloading(t)
		away(m)
		scene, view := m.scene(), m.nav.view
		ran(t, m, staged13)
		assert.Equal(t, scene, m.scene(), name)
		assert.Equal(t, view, m.nav.view, name)
		assert.Equal(t, "1.3.0 is ready", m.aside.text, name)
		assert.Nil(t, m.run, name)
		if name == "another place" {
			// u reviews it from there, until another place is shown, and the title says so.
			assert.Contains(t, columnText(m, paneTable), "✓ 1.3.0 is ready  u review")
			drain(m, m.key("u"))
			require.Equal(t, sceneReview, m.scene())
			assert.Equal(t, []string{"update", "--to=1.3.0"}, m.acting.review.Action.Args)
			press(m, "esc")
			press(m, "4")
			assert.Empty(t, m.readyButton())
		}
	}
	// Where a value is typed u is a letter of it.
	m := goldenChange(t, "http_port")
	m.aside = aside{text: "1.3.0 is ready", ok: true, product: "demo", ready: "1.3.0"}
	assert.NotContains(t, m.quietRight(), "review")
	m.nav.edit = nil
	assert.Contains(t, stripped(m.quietRight()), "1.3.0 is ready  u review")

	// Where a button drawn has u, it does what it says, and the title names no key.
	m = downloading(t)
	press(m, "3")
	m.goRow(int(viewReleases), "demo/1.1.0")
	require.Contains(t, buttonsOf(m), "Roll back to 1.1.0  u")
	ran(t, m, staged13)
	assert.Contains(t, columnText(m, paneTable), "✓ 1.3.0 is ready")
	assert.NotContains(t, columnText(m, paneTable), "u review")
	drain(m, m.key("u"))
	assert.Equal(t, []string{"rollback", "--to=1.1.0"}, m.acting.review.Action.Args)

	m = downloading(t)
	drain(m, m.goScope(""))
	ran(t, m, staged13)
	assert.Contains(t, columnText(m, paneTable), "✓ demo 1.3.0 is ready", "of which installation, where it is not the one shown")
	m.selectProduct("demo")
	assert.Empty(t, m.aside)

	// Among the commands it is the same, and with no check it is the download alone,
	// which stops there.
	pick := func(m *consoleModel, name string) {
		drain(m, m.openAct())
		typed(m, strings.ToLower(name))
		rows := m.paletteShown()
		require.Equal(t, name, rows[0].name)
		landRun(m, m.key("enter"))
	}
	m, _ = updatableConsole(t)
	pick(m, "Download stable")
	ran(t, m, staged13)
	assert.Equal(t, sceneNone, m.scene())
	assert.Contains(t, columnText(m, paneTable), "✓ 1.3.0 is ready")

	m, u := updatableConsole(t)
	landRun(m, m.key("c"))
	ran(t, m, found13)
	pick(m, "Update to 1.3.0")
	u.staged = true
	ran(t, m, staged13)
	assert.Equal(t, sceneReview, m.scene())
}

// Row 7: a command with a place that ended well is closed by going elsewhere; one that
// failed, warned, or still goes is not.
func TestGoingElsewhereClosesWhatEndedWell(t *testing.T) {
	for name, tc := range map[string]struct {
		envelope string
		exit     error
		warned   []string
		kept     bool
	}{
		"well":   {`{"ok":true}`, nil, nil, false},
		"warned": {`{"ok":true}`, nil, []string{"a check was slow"}, true},
		"failed": {`{"ok":false}`, errors.New("exit status 1"), nil, true},
	} {
		m, _ := runningConsole(t, backupPlan)
		press(m, "2")
		assert.NotNil(t, m.run, "it goes on")
		m.openRun()
		m.run.warned = tc.warned
		ended(t, m, tc.envelope, tc.exit)
		press(m, "2")
		assert.Equal(t, tc.kept, m.run != nil, name)
		assert.Equal(t, viewServices, m.nav.view)
	}
	// A self-update's has the restart into what it installed, so it stays.
	f := &fakeAct{actions: []ConsoleAction{selfAct}, review: ConsoleReview{Passed: true}}
	own := managerConsole(t, f, &fakeManager{consent: true, newer: "0.27.0"})
	drain(own, own.key("u"))
	landRun(own, own.key("y"))
	ended(t, own, `{"ok":true,"data":{"from":"0.26.0","to":"0.27.0","updated":true}}`, nil)
	press(own, "1")
	assert.NotNil(t, own.run)

	// By the arrows too: the place under it is the next one, not one past it.
	m, _ := runningConsole(t, backupPlan)
	ended(t, m, `{"ok":true}`, nil)
	m.nav.focus = paneRail
	drain(m, m.key("down"))
	assert.Equal(t, viewMorzer, m.nav.view)
	assert.Nil(t, m.run)
}

// Esc goes back to where doctor or a service's operation was opened from, but not to the
// place of a run that has gone since.
func TestBackIsNeverToARunThatIsGone(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	ended(t, m, `{"ok":true}`, nil)
	require.Equal(t, viewRun, m.nav.view)
	drain(m, m.key("d"))
	require.Equal(t, viewOverview, m.nav.view)
	require.Nil(t, m.run)
	press(m, "esc")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.NotEmpty(t, shown(m))
	assert.Empty(t, m.nav.crumbs)

	// One that stays is gone back to.
	m, _ = runningConsole(t, backupPlan)
	drain(m, m.key("d"))
	press(m, "esc")
	assert.Equal(t, viewRun, m.nav.view)
}

// What is typed in a row stays there while a command asked for before starts.
func TestACommandThatStartsLeavesAnotherRowsText(t *testing.T) {
	m := goldenConfig(t)
	m.act = changing(t)
	offer := m.act.Offer
	m.act.Offer = func(ctx context.Context, product string) ([]ConsoleAction, error) {
		acts, err := offer(ctx, product)
		return append(acts, checkAct), err
	}
	m.nav.view = viewOverview
	m.goRow(overviewList, rowRelease)
	check := m.key("c")
	press(m, "7")
	m.goRow(int(viewConfig), "http_port")
	m.key("enter")
	require.Equal(t, sceneValue, m.scene())
	press(m, "9")
	text := m.nav.edit.input.Value()
	landRun(m, check)
	require.NotNil(t, m.run)
	require.True(t, m.run.quiet)
	require.NotNil(t, m.nav.edit)
	assert.Equal(t, text, m.nav.edit.input.Value())

	// A change's own row closes as it starts.
	m = goldenChange(t, "update.check")
	land(m, m.key("enter"))
	require.Equal(t, sceneReview, m.scene())
	require.NotNil(t, m.nav.edit, "Esc goes back to it")
	landRun(m, m.key("enter"))
	require.NotNil(t, m.run)
	require.True(t, m.run.quiet)
	assert.Nil(t, m.nav.edit)
	assert.Equal(t, sceneNone, m.scene())
}

// Row 3: which commands have no place: a change that re-creates a service has one.
func TestWhichCommandsAreQuiet(t *testing.T) {
	for want, acts := range map[bool][]ConsoleAction{
		true: {backup, checkAct, stageAct, verifyAct, demoAct("remove 1 old release", "release", "prune"),
			{Args: []string{"config", "set", "--", "a=b"}, Change: &ConfigChange{Name: "a"}}},
		false: {restoreAct, selfAct, demoAct("update to 1.3.0", "update", "--to=1.3.0"), demoAct("rollback to 1.1.0", "rollback", "--to=1.1.0"),
			demoAct("restart web", "restart", "--", "web"),
			{Args: []string{"config", "set", "--", "a=b"}, Change: &ConfigChange{Name: "a", Services: []string{"web"}}},
			{Args: []string{"init"}, Setup: true}, {Args: []string{"installation", "import"}, Setup: true}},
	} {
		for _, a := range acts {
			assert.Equal(t, want, a.quiet(), "%v", a.Args)
		}
	}
	// What is drawn before a command is known is drawn of its label.
	for _, a := range []ConsoleAction{backup, checkAct, stageAct, verifyAct, restoreAct, demoAct("remove 1 old release", "release", "prune")} {
		g := actionOf(a.Label)
		assert.Equal(t, a.Direct, g.Direct, a.Label)
		assert.Equal(t, a.Confirm != "", g.Confirm != "", a.Label)
		assert.Equal(t, a.words(), g.words(), a.Label)
	}
}
