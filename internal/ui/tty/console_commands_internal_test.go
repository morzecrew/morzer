package tty

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/colorprofile"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// demoAct is a command of demo's, as the allowlist offers it.
func demoAct(label string, args ...string) ConsoleAction {
	return ConsoleAction{Label: label, Args: args, Line: "morzer --product=demo " + strings.Join(args, " ")}
}

// manyActions are an installation's with several targets of most commands: two
// services, two older releases, a newer one, and five backups.
func manyActions() []ConsoleAction {
	acts := []ConsoleAction{backup}
	for _, s := range []string{"web", "worker"} {
		a := demoAct("restart "+s, "restart", "--", s)
		a.Service, a.Does = s, "re-creates "+s
		acts = append(acts, a)
	}
	acts = append(acts, demoAct("update to 1.3.0", "update", "--to=1.3.0"),
		demoAct("rollback to 1.1.0", "rollback", "--to=1.1.0"), demoAct("rollback to 1.0.0", "rollback", "--to=1.0.0"), checkAct)
	for i := range 5 {
		id := fmt.Sprintf("bkp_%d", 5-i)
		v := demoAct("verify "+id, "backup", "verify", "--", id)
		v.Direct, v.Backup = true, id
		r := demoAct("restore "+id, "restore", "--backup="+id, "--force")
		r.Backup, r.Confirm = id, "inst_demo"
		r.Of = ports.BackupRef{ID: id, At: at(time.Duration(3+24*i) * time.Hour), Size: int64(12-i) << 20}
		r.Does = "restores " + id + " over the installation; what was written since is gone"
		acts = append(acts, v, r)
	}
	every := demoAct("restart every service", "restart", "--", "web", "worker")
	every.CopyOnly = true
	return append(acts, every, stopAll)
}

// rowsOf are the commands drawn, their groups in brackets over them, with what is
// beside each.
func rowsOf(m *consoleModel) []string {
	var out []string
	group := ""
	for _, r := range m.paletteShown() {
		if m.acting.command == "" && m.acting.typed == "" && r.group != group {
			group = r.group
			out = append(out, "["+group+"]")
		}
		out = append(out, strings.TrimSpace(r.name+"  "+r.note))
	}
	return out
}

func commandsOf(t *testing.T, st ops.Status, actions ...ConsoleAction) *consoleModel {
	t.Helper()
	m := overviewWith(t, &fakeAct{actions: actions, review: ConsoleReview{Passed: true, Plan: "would run", Steps: backupPlan}}, st)
	drain(m, m.key("ctrl+p"))
	return m
}

// Spec 0087 rows 9, 10 and 12: before anything is typed, what needs a look is first,
// a command with several targets is one row, and no backup's verify is listed.
func TestTheCommandsAreOneRowForEachThingToDo(t *testing.T) {
	st := demoStatus()
	st.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
	m := commandsOf(t, st, manyActions()...)
	assert.Equal(t, []string{
		"[Needs you]", "Update to 1.3.0",
		"[demo]", "Back up now", "Restart ...  2 services", "Roll back ...  2 releases", "Restore ...  5 backups",
		"Check for updates", "Run doctor", "Read logs", "Read fleet rows", "Stop, start ...  copied, not run",
		"[morzer]", "Settings",
	}, rowsOf(m))
	assert.Contains(t, shown(m), "Places and installations come up as you type.")
	assert.Zero(t, m.acting.cursor, "the light is on what needs a look")
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	assert.NotContains(t, shown(m), "come up as you type", "they take the list")
	for range m.paletteShown() {
		m.key("down")
	}
	assert.Contains(t, shown(m), "come up as you type", "under the last row, once the light is there")
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	typed(m, "verify")
	assert.Empty(t, m.paletteShown())
	assert.Contains(t, shown(m), "nothing matches")
}

// A target that needs a look is above and in its command's list too; what is only
// copied but settles what needs a look is above as well.
func TestWhatNeedsALookIsFirstAmongTheCommands(t *testing.T) {
	st := demoStatus()
	st.Services = []ports.ServiceState{svcUp, svcDown}
	secret := func(name string) ConsoleAction {
		a := demoAct("set the secret "+name, "secret", "set", "--", name)
		a.CopyOnly = true
		return a
	}
	start := demoAct("start", "start")
	start.CopyOnly = true

	m := commandsOf(t, st, manyActions()...)
	rows := rowsOf(m)
	assert.Equal(t, []string{"[Needs you]", "Restart worker", "[demo]"}, rows[:3])
	assert.Contains(t, rows, "Restart ...  2 services", "with the ones that are fine")

	one := commandsOf(t, st, backup, slices.DeleteFunc(manyActions(), func(a ConsoleAction) bool { return a.Service != "worker" })[0])
	assert.NotContains(t, strings.Join(rowsOf(one), "\n"), "Restart ...", "its one target stands above")
	assert.Equal(t, 1, strings.Count(strings.Join(rowsOf(one), "\n"), "Restart"))

	held := demoStatus()
	held.NeedsAttention = []ops.Attention{{OperationRecord: domain.OperationRecord{ID: "op_9", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted},
		Remedy: "resume it with `morzer restore --resume`"}}
	m = commandsOf(t, held, backup)
	assert.Equal(t, []string{"[Needs you]", "Show the held restore", "[demo]"}, rowsOf(m)[:3])
	assert.Contains(t, previewText(m), "Resume it with `morzer restore --resume`")
	assert.Contains(t, stripped(m.hints()), "enter open")
	m.key("enter")
	assert.Equal(t, viewActivity, m.nav.view)

	stopped := demoStatus()
	stopped.Stopped = &domain.Stop{At: at(time.Hour)}
	m = overviewWith(t, &fakeAct{actions: []ConsoleAction{backup, start, secret("db"), secret("smtp")}}, stopped)
	answer(m, panelUnset, []string{"db", "smtp"}, nil)
	drain(m, m.key("ctrl+p"))
	assert.Equal(t, []string{"[Needs you]", "Start  copied, not run", "Set the secret ...  2 not set", "[demo]", "Back up now"}, rowsOf(m)[:5])
	m.key("down")
	assert.Contains(t, previewText(m), "You pick the secret next, and enter copies its command.")
	m.key("enter")
	assert.Equal(t, []string{"Set the secret db  copied, not run", "Set the secret smtp  copied, not run"}, rowsOf(m))
	assert.Equal(t, tea.SetClipboard("morzer --product=demo secret set -- smtp")(), func() tea.Msg { m.key("down"); return m.key("enter")() }())
}

// Row 10: Enter on a command with several targets lists them, in their own columns,
// and Esc goes back to where the commands were.
func TestACommandsTargetsAreASecondList(t *testing.T) {
	m := commandsOf(t, demoStatus(), manyActions()...)
	for m.paletteShown()[m.acting.cursor].command != "Restore" {
		m.key("down")
	}
	at := m.acting.cursor
	assert.Contains(t, stripped(m.hints()), "enter pick a backup")
	detail := previewText(m)
	assert.Contains(t, detail, "Puts a backup back over what is there now.")
	assert.Regexp(t, `Backups +5 +the newest from today`, detail)
	assert.Contains(t, detail, "You pick the backup next, then see the plan.")

	m.key("enter")
	list := columnText(m, paneTable)
	assert.Contains(t, list, "Restore   / type a date or an id")
	assert.Regexp(t, `Taken +Age +Backup +Size`, list)
	assert.Regexp(t, `› +today \d\d:\d\d +3 h +bkp_5 +12 MiB`, list)
	assert.Contains(t, stripped(m.hints()), "esc all commands")
	typed(m, "bkp_2")
	require.Len(t, m.paletteShown(), 1)
	assert.Contains(t, columnText(m, paneTable), "1 found")
	assert.Contains(t, previewText(m), "data back 3 d", "the age of the one chosen")

	m.key("esc")
	assert.Equal(t, sceneCommands, m.scene(), "back to the commands")
	assert.Empty(t, m.acting.typed)
	assert.Equal(t, at, m.acting.cursor, "on the row it was opened from")
	m.key("enter")
	m.key("enter")
	assert.Equal(t, sceneField, m.scene(), "a target is asked for as before")
	assert.Equal(t, "bkp_5", m.acting.review.Action.Backup)
	m.key("esc")

	drain(m, m.key("ctrl+p"))
	m.key("esc")
	assert.Equal(t, sceneNone, m.scene(), "esc in the commands closes them")
}

// Row 11: typing finds the targets, three of one command at most and then the rest in
// one row, which opens them as they were found.
func TestTypingFindsTheTargetsInsideACommand(t *testing.T) {
	m := commandsOf(t, demoStatus(), manyActions()...)
	typed(m, "res")
	rows := rowsOf(m)
	require.Len(t, rows, 7)
	assert.Equal(t, []string{"Restart web", "Restart worker"}, rows[:2])
	for _, r := range rows[2:5] {
		assert.Regexp(t, `^Restore (today|yesterday|\w+ \d+) \d\d:\d\d  \d+ MiB$`, r)
	}
	assert.Equal(t, []string{"Restore ...  2 more", "Restart every service  copied, not run"}, rows[5:])
	list := columnText(m, paneTable)
	assert.Contains(t, list, "8 found")
	assert.NotContains(t, list, "Needs you", "what is found has no groups")
	assert.Regexp(t, `Restart web +demo`, list, "and says where each is from")

	for range 5 {
		m.key("down")
	}
	m.key("enter")
	assert.Empty(t, m.acting.typed, "'res' is the command's own name")
	assert.Len(t, m.paletteShown(), 5)
	m.key("esc")
	assert.Equal(t, "res", m.acting.typed)
	assert.Equal(t, 5, m.acting.cursor)

	for name, tc := range map[string]struct{ typed, left string }{
		"its name and a target": {"restore bkp_4", "bkp_4"},
		"a target":              {"bkp_4", "bkp_4"},
		"its name":              {"restore", ""},
	} {
		t.Run(name, func(t *testing.T) {
			m := goldenCommands(t)
			m.acting.typed = tc.typed
			m.acting.openCommand(m.opening("Restore", "demo", 5))
			assert.Equal(t, tc.left, m.acting.typed)
			assert.NotEmpty(t, m.paletteShown())
			m.key("esc")
			assert.Equal(t, tc.typed, m.acting.typed)
		})
	}
}

// A target whose name begins with its command's is found by the whole of what was typed,
// and the row that opens the rest counts those it lists.
func TestATargetNamedAsItsCommandIsStillFound(t *testing.T) {
	var acts []ConsoleAction
	for _, s := range []string{"other-api", "restart-api-1", "restart-api-2", "restart-api-3", "restart-api-4"} {
		acts = append(acts, ConsoleAction{Label: "restart " + s, Service: s, Args: []string{"restart", "--", s}, Line: "morzer restart -- " + s})
	}
	m := overviewWith(t, &fakeAct{actions: acts}, demoStatus())
	drain(m, m.key("ctrl+p"))
	typed(m, "restart-api")
	i := slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.kind == paletteOpen })
	require.Positive(t, i)
	assert.Equal(t, "1 more", m.paletteShown()[i].note)
	m.acting.cursor = i
	assert.Regexp(t, `Services +4 +restart-api-1, `, columnText(m, panePreview))
	m.key("enter")
	require.Len(t, m.paletteShown(), 4)
	for _, r := range m.paletteShown() {
		assert.Contains(t, r.target, "restart-api")
	}
}

// What a read finds can put a row over the one chosen: the cursor stays on the command
// it was on, and so does the one it goes back to.
func TestTheCursorStaysOnItsCommandAsReadsLand(t *testing.T) {
	on := func(m *consoleModel) string { return m.paletteShown()[m.acting.cursor].name }
	failed := demoStatus()
	failed.Services = []ports.ServiceState{{Name: "web", State: "exited", ExitCode: 1}}
	open := func(t *testing.T) *consoleModel {
		m := goldenCommands(t)
		answer(m, panelStatus, demoStatus(), nil)
		m.acting.cursor = 0
		require.Equal(t, "Back up now", on(m))
		return m
	}
	t.Run("the commands", func(t *testing.T) {
		m := open(t)
		answer(m, panelStatus, failed, nil)
		require.NotEqual(t, "Back up now", m.paletteShown()[0].name, "a restart is over it now")
		assert.Equal(t, "Back up now", on(m))
	})
	t.Run("the one opened from", func(t *testing.T) {
		m := open(t)
		m.acting.cursor = slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.command == "Restore" })
		m.key("enter")
		m.key("down")
		at := on(m)
		answer(m, panelStatus, failed, nil)
		assert.Equal(t, at, on(m))
		m.key("esc")
		assert.Equal(t, "Restore ...", on(m))
	})
	t.Run("its command, once no row opens it", func(t *testing.T) {
		restarts := func(m *consoleModel) int {
			return slices.IndexFunc(m.paletteShown(), func(r paletteRow) bool { return r.command == "Restart" })
		}
		both := demoStatus()
		both.Services = []ports.ServiceState{{Name: "web", State: "exited", ExitCode: 1}, {Name: "worker", State: "exited", ExitCode: 1}}
		both.StagedRelease = &domain.UpdateCandidate{Version: domain.MustParseVersion("1.3.0")}
		for _, opened := range []bool{false, true} {
			m := open(t)
			m.acting.cursor = restarts(m)
			require.Equal(t, "Restart ...", on(m))
			if opened {
				m.key("enter")
			}
			answer(m, panelStatus, both, nil)
			if opened {
				m.key("esc")
			}
			require.NotContains(t, strings.Join(rowsOf(m), "\n"), "Restart ...")
			require.Positive(t, restarts(m), "something else needs a look before it")
			assert.Equal(t, "Restart web", on(m), "opened %t", opened)
		}
	})
	t.Run("nothing, once it is not offered", func(t *testing.T) {
		m := everyConsole(t, &fakeAct{})
		names := entries("alpha", "beta", "gamma")
		listed(m, names, nil)
		late := ops.Status{LastBackup: stored, BackupOverdue: true}
		sums, sts := map[string]ops.Summary{}, map[string]ops.Status{}
		for _, e := range names {
			sums[e.Product], sts[e.Product] = summary(e.Product, "1.0.0", ""), late
		}
		machine(m, panelSummaries, sums, nil)
		machine(m, panelAllStatus, sts, nil)
		m.key("ctrl+p")
		m.key("down")
		require.Equal(t, "beta", m.paletteShown()[m.acting.cursor].note)
		sts = map[string]ops.Status{"alpha": late, "beta": {LastBackup: stored}, "gamma": late}
		machine(m, panelAllStatus, sts, nil)
		require.Equal(t, "gamma", m.paletteShown()[1].note, "another's is in its place")
		assert.Empty(t, litOff(m))
		assert.Contains(t, columnText(m, panePreview), "Back up now is not there any more")
		assert.NotContains(t, stripped(m.hints()), "enter")
		assert.Nil(t, m.key("enter"), "which Enter does not do")
		require.NotNil(t, m.acting)
		assert.Len(t, litOff(m), 1, "and then one is chosen again")

		m.acting.gone = true
		at := m.layout().list
		_, rowOf := m.paletteDrawn(at)
		click(m, at.x+6, at.y+slices.Index(rowOf, 1))
		require.NotNil(t, m.acting)
		assert.Equal(t, "gamma", m.acting.product, "a click chooses one, and its review is asked for")
	})
	t.Run("the same command of another installation", func(t *testing.T) {
		m := everyConsole(t, &fakeAct{actions: []ConsoleAction{selfAct}})
		m.manager.newer = "0.99.0"
		machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "")}, nil)
		late := ops.Status{LastBackup: stored, BackupOverdue: true}
		machine(m, panelAllStatus, map[string]ops.Status{"alpha": late, "beta": late}, nil)
		cmd := m.key("ctrl+p")
		require.NotNil(t, cmd, "the commands are still read")
		m.key("down")
		require.Equal(t, "beta", m.paletteShown()[m.acting.cursor].note)
		drain(m, cmd)
		require.True(t, m.acting.read)
		assert.Equal(t, "beta", m.paletteShown()[m.acting.cursor].note)
	})
}

// Row 9: the places and the other installations are found by typing alone.
func TestPlacesAndInstallationsAreFoundByTyping(t *testing.T) {
	m := newTestConsole(t, 170, 40, nil)
	listed(m, entries("alpha", "beta"), nil)
	m.goScope("alpha")
	settle(m)
	m.key("ctrl+p")
	for _, r := range rowsOf(m) {
		assert.NotContains(t, r, "beta")
		assert.NotContains(t, r, "Backups")
	}
	typed(m, "bet")
	assert.Regexp(t, `beta +an installation`, columnText(m, paneTable))
	m.key("enter")
	assert.Equal(t, "beta", m.selected)

	for find, view := range map[string]viewKind{"svc": viewServices, "backups": viewBackups, "morzer": viewMorzer, "settings": viewMorzer} {
		t.Run(find, func(t *testing.T) {
			m := newTestConsole(t, 170, 40, nil)
			listed(m, entries("alpha"), nil)
			settle(m)
			m.key("ctrl+p")
			typed(m, find)
			m.key("enter")
			assert.Equal(t, view, m.nav.view)
		})
	}
}

// With every installation in scope, what needs a look in each is there, its review
// asked for in its installation.
func TestEveryInstallationsNeedsAreAmongTheCommands(t *testing.T) {
	f := &fakeAct{actions: []ConsoleAction{backup}, review: ConsoleReview{Passed: true, Plan: "would run", Steps: backupPlan}}
	m := everyConsole(t, f)
	machine(m, panelSummaries, map[string]ops.Summary{"alpha": summary("alpha", "1.0.0", ""), "beta": summary("beta", "2.0.0", "2.1.0")}, nil)
	machine(m, panelAllStatus, map[string]ops.Status{
		"alpha": {Product: "alpha", InstallationID: "inst_alpha", LastBackup: stored, BackupOverdue: true},
		"beta":  {Product: "beta", InstallationID: "inst_beta", Services: []ports.ServiceState{svcUp, svcDown}},
	}, nil)
	drain(m, m.key("ctrl+p"))
	rows := rowsOf(m)
	require.Equal(t, "[Needs you]", rows[0])
	assert.ElementsMatch(t, []string{"Back up now  alpha", "Restart worker  beta", "Update to 2.1.0  beta"}, rows[1:4])
	assert.Contains(t, rows, "[All installations]")
	typed(m, "back up")
	assert.Contains(t, previewText(m), "In alpha: its newest backup is 3 d old")
	assert.Contains(t, stripped(m.hints()), "enter review it")
	drain(m, m.key("enter"))
	assert.Equal(t, sceneReview, m.scene())
	assert.Equal(t, "alpha", m.acting.product)
	m.key("esc")

	held := summary("gamma", "1.0.0", "")
	held.NeedsAttention = []domain.OperationRecord{{ID: "op_9", Type: domain.OpTypeRestore, Status: domain.StatusInterrupted}}
	machine(m, panelSummaries, map[string]ops.Summary{"gamma": held}, nil)
	drain(m, m.key("ctrl+p"))
	assert.Contains(t, rowsOf(m), "Open gamma  restore held, needs you", "one with nothing to run is opened")
	typed(m, "open gamma")
	m.key("enter")
	assert.Equal(t, "gamma", m.selected)
}

// Morzer's own update is read among the scope's commands and stands in morzer's group,
// after them.
func TestMorzersOwnCommandsAreTogether(t *testing.T) {
	m := managerConsole(t, &fakeAct{actions: []ConsoleAction{selfAct, backup}}, &fakeManager{consent: true, newer: "0.27.0"})
	listed(m, entries("demo"), nil)
	m.goScope("demo")
	settle(m)
	drain(m, m.key("ctrl+p"))
	rows := rowsOf(m)
	i := slices.Index(rows, "[morzer]")
	require.Positive(t, i, "%v", rows)
	assert.Equal(t, []string{"Update morzer to 0.27.0", "Check for updates", "Settings"}, rows[i+1:])
	assert.Equal(t, 1, strings.Count(strings.Join(rows, "\n"), "[morzer]"))
}

// What begins with the words typed is before what has them inside.
func TestWhatBeginsWithTheWordsTypedIsFirst(t *testing.T) {
	m := commandsOf(t, demoStatus(), manyActions()...)
	typed(m, "ser")
	assert.Equal(t, []string{"Services", "Restart every service  copied, not run"}, rowsOf(m))
	for range "ser" {
		m.key("backspace")
	}
	typed(m, "backup")
	assert.Equal(t, "Back up now", rowsOf(m)[0], "a command before the place of its name")
}

// A command being run leaves the others faint: one at a time.
func TestCommandsAreFaintWhileOneRuns(t *testing.T) {
	m := commandsOf(t, demoStatus(), manyActions()...)
	m.palette = theme.NewConsoleOn(true, true, colorprofile.TrueColor)
	m.run = &running{product: "demo", action: backup, steps: New(m.theme, nil), started: consoleClock}
	m.acting.cursor = 3
	screen := strings.Join(m.listColumn(m.layout().list), "\n")
	assert.Contains(t, screen, m.palette.Faint("Back up now"))
	assert.Contains(t, screen, m.palette.Text("Run doctor"), "a read runs at any time")
}

// Spec 0087 row 13: the keys are the row's buttons by their labels, and no key has two
// A key is found by any name it goes by, as well as by the one drawn.
func TestAKeyIsFoundByEachNameItHas(t *testing.T) {
	for find, what := range map[string]string{"right": "Between columns", "shift+tab": "Between columns", "up": "Between rows",
		"pgdown": "Move", "home": "Move", "ctrl+d": "Move", "tab": "Between columns"} {
		t.Run(find, func(t *testing.T) {
			m := goldenDemo(t)
			m.key("?")
			typed(m, find)
			assert.Contains(t, columnText(m, paneTable), what)
		})
	}
}

// meanings among them; the symbols are drawn as the console draws them.
func TestTheKeysAreThoseOfTheRow(t *testing.T) {
	for name, board := range goldenBoards(t) {
		m := board(t)
		if m.scene() != sceneNone {
			continue
		}
		t.Run(name, func(t *testing.T) {
			var want []string
			for _, b := range m.placeButtons() {
				if b.key != "" {
					want = append(want, b.key+" "+clean(b.label))
				}
			}
			m.key("?")
			groups, _ := m.helpGroups()
			seen, got := map[string]string{}, []string{}
			for _, g := range groups {
				for _, k := range g.keys {
					key := strings.Join(k.keys, " ")
					assert.Empty(t, seen[key], "%s is in two places", key)
					seen[key] = k.what
					if g.name == "On this row" {
						got = append(got, key+" "+k.what)
					}
				}
			}
			assert.ElementsMatch(t, want, got)
			assert.Equal(t, m.nav.view == viewActivity || m.nav.view == viewConfig, seen["[ ]"] != "", "the filters of a list that has some")
			for _, size := range append(goldenSizes, [2]int{150, 16}, [2]int{110, 20}) {
				m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
				assertFits(t, m)
				var all strings.Builder
				for range 20 {
					all.WriteString(shown(m))
					m.key("pgdown")
				}
				for _, s := range []string{"needs a look", "a service that is up", "Hold shift to select text."} {
					assert.Contains(t, all.String(), s, "%v", size)
				}
				m.nav.helpAt = 0
			}
		})
	}
}

// The symbols are in the detail where it holds them whole, and under the keys where they
// would take their room.
func TestTheSymbolsAreBesideTheKeysWhereTheyFit(t *testing.T) {
	for size, beside := range map[[2]int]bool{{170, 27}: true, {150, 16}: false, {120, 40}: true, {110, 20}: false, {80, 40}: false} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m := overviewWith(t, &fakeAct{}, demoStatus())
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.key("?")
			assert.Equal(t, beside, m.layout().detail.w > 0)
		})
	}
}

func TestAKeyNobodyHasIsNotFound(t *testing.T) {
	m := overviewWith(t, &fakeAct{}, demoStatus())
	m.key("?")
	typed(m, "teleport")
	assert.Contains(t, columnText(m, paneTable), "nothing matches")
}

func TestTwoColumnsWhereBothFit(t *testing.T) {
	assert.Equal(t, []string{"a      c", "b"}, besides([]string{"a", "b"}, []string{"c"}, 10))
	assert.Equal(t, []string{"abcd", "", "c"}, besides([]string{"abcd"}, []string{"c"}, 10), "one is wider than half")
	assert.Equal(t, []string{"c"}, besides(nil, []string{"c"}, 10))
	for _, l := range besides([]string{"abc"}, []string{"abc"}, 10) {
		assert.LessOrEqual(t, ui.Width(l), 10)
	}
}

// A command typed as it is run finds that command first, as the acceptance picks it.
func TestACommandsOwnWordsFindItFirst(t *testing.T) {
	acts := []ConsoleAction{backup}
	add := func(label string, args ...string) {
		acts = append(acts, ConsoleAction{Label: label, Args: args, Line: "morzer --product=demo " + label})
	}
	add("restart app", "restart", "--", "app")
	acts[len(acts)-1].Service = "app"
	add("restart db", "restart", "--", "db")
	acts[len(acts)-1].Service = "db"
	add("update to 1.3.1", "update", "--to=1.3.1")
	add("rollback to 1.3.0", "rollback", "--to=1.3.0")
	add("rollback to 1.2.0", "rollback", "--to=1.2.0")
	add("restore bkp_1", "restore", "--backup=bkp_1", "--force")
	acts[len(acts)-1].Backup, acts[len(acts)-1].Of, acts[len(acts)-1].Confirm = "bkp_1", ports.BackupRef{ID: "bkp_1", At: at(3600e9)}, "inst_demo"
	acts = append(acts, ConsoleAction{Label: "restart every service", CopyOnly: true, Args: []string{"restart", "--", "app", "db"}, Line: "morzer restart -- app db"})
	for typedWords, want := range map[string][]string{"backup": {"backup"}, "restart -- app": {"restart", "--", "app"},
		"update --to=1.3.1": {"update", "--to=1.3.1"}, "rollback --to=1.3.0": {"rollback", "--to=1.3.0"}} {
		t.Run(typedWords, func(t *testing.T) {
			m := overviewWith(t, &fakeAct{actions: acts}, demoStatus())
			drain(m, m.key("ctrl+p"))
			typed(m, typedWords)
			rows := m.paletteShown()
			require.NotEmpty(t, rows)
			require.Equal(t, paletteRun, rows[0].kind)
			assert.True(t, slices.Equal(want, m.acting.actions[rows[0].action].Args), "%v", rows[0].name)
		})
	}
}
