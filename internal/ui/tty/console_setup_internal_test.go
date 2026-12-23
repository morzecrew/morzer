package tty

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// fakeSetup answers the setup screen's reads and builds a line from the
// answers, recording each.
type fakeSetup struct {
	release  SetupRelease
	runtimes []ops.RuntimeFound
	answers  []SetupAnswers
	checked  []SetupAnswers
}

func (f *fakeSetup) setup() ConsoleSetup {
	return ConsoleSetup{
		Release:  func(context.Context, string) (SetupRelease, error) { return f.release, nil },
		Runtimes: func(context.Context) ([]ops.RuntimeFound, error) { return f.runtimes, nil },
		Checks: func(_ context.Context, a SetupAnswers) ([]events.CheckResult, error) {
			f.checked = append(f.checked, a)
			return []events.CheckResult{
				{ID: "tool.docker", Status: events.CheckOK, Message: "docker 29.7.2"},
				{ID: "tool.sops", Status: events.CheckFail, Message: "sops is not installed"},
			}, nil
		},
		Action: func(a SetupAnswers) (ConsoleAction, error) {
			f.answers = append(f.answers, a)
			args := []string{"init", "--product=" + a.Init.Product, "--release=" + a.Init.ReleasePath}
			if a.Kind == SetupExport {
				args = []string{"installation", "import", "--identity=" + a.Identity, "--", a.Export}
			}
			return ConsoleAction{Label: "set up " + a.Init.Product, Args: args, Line: "morzer " + strings.Join(args, " "), Setup: true}, nil
		},
	}
}

// land lands what cmd starts, and what that starts, as the program would.
// A command still out after a moment, a cursor's blink, is left.
func land(m *consoleModel, cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for n := 0; len(queue) > 0 && n < 500; n++ {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		got := make(chan tea.Msg, 1)
		go func() { got <- c() }()
		var msg tea.Msg
		select {
		case msg = <-got:
		case <-time.After(20 * time.Millisecond):
			continue
		}
		if msg == nil {
			continue
		}
		if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem() == reflect.TypeFor[tea.Cmd]() {
			// A batch or a sequence: each of its commands.
			for i := range v.Len() {
				next, _ := v.Index(i).Interface().(tea.Cmd)
				queue = append(queue, next)
			}
			continue
		}
		_, next := m.Update(msg)
		queue = append(queue, next)
	}
}

func send(m *consoleModel, msg tea.Msg) {
	_, cmd := m.Update(msg)
	land(m, cmd)
}

var (
	enter = tea.KeyPressMsg{Code: tea.KeyEnter}
	esc   = tea.KeyPressMsg{Code: tea.KeyEscape}
	down  = tea.KeyPressMsg{Code: tea.KeyDown}
)

func typed(m *consoleModel, text string) {
	for _, r := range text {
		send(m, tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func setupConsole(t *testing.T, f *fakeAct, s *fakeSetup, th *theme.Theme, products ...string) *consoleModel {
	t.Helper()
	m := newTestConsole(t, 140, 40, th)
	m.act, m.setup = f.act(t), s.setup()
	m.readInventory()
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries(products...), at: consoleClock})
	return m
}

// T2b: a machine with no installation opens the setup screen, and nothing is
// reviewed or run until its form is done and y is answered. The console then
// opens on the installation the command made, with its commands.
func TestAMachineWithNoInstallationOpensSetup(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true, Plan: "+ [1/9] create the directories"}, actions: []ConsoleAction{backup}}
	s := &fakeSetup{
		release:  SetupRelease{Profiles: []string{"embedded"}, Runtimes: []string{"docker", "quadlet"}},
		runtimes: []ops.RuntimeFound{{Name: "docker", Found: true}, {Name: "quadlet", Problem: "podman is not installed"}},
	}
	m := setupConsole(t, f, s, nil)

	screen := shown(m)
	assert.Contains(t, screen, "no installation on this machine yet")
	assert.Contains(t, screen, "1 New   2 Rebuild from an export   3 Rebuild from a backup   4 Join a fleet")
	assert.Contains(t, screen, "Release › Product › Profile › Runtime › Domain › Recovery key › Review")
	assertFits(t, m)

	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, enter)
	screen = shown(m)
	assert.Contains(t, screen, "embedded", "the local bundle's profiles are offered")
	assert.Contains(t, screen, "morzer init --product=demo --release=./bundle", "the command grows beside the form")
	assert.Contains(t, screen, "tool.docker  docker 29.7.2")
	assert.Contains(t, screen, "tool.sops  sops is not installed")
	send(m, down)
	send(m, enter)

	screen = shown(m)
	assert.Contains(t, screen, "docker (found)")
	assert.Contains(t, screen, "quadlet (not found: podman is not installed)")
	assert.NotContains(t, screen, "as the release names it", "a bundle read names its runtimes")
	send(m, down)
	send(m, enter)
	send(m, enter) // no domain
	send(m, down)  // no recovery key
	assert.Empty(t, f.reviewed, "nothing is reviewed before the form is done")
	send(m, enter)

	require.Len(t, f.reviewed, 1)
	assert.True(t, f.reviewed[0].Setup)
	got := s.answers[len(s.answers)-1]
	assert.Equal(t, ops.InitOptions{
		Product: "demo", ReleasePath: "./bundle", Profiles: []string{"embedded"}, Runtime: "quadlet",
		NoRecoveryKey: true, InstallUnits: true, GenerateSecrets: true,
	}, got.Init)
	assert.Equal(t, "./bundle\x00quadlet", s.checked[len(s.checked)-1].Init.ReleasePath+"\x00"+s.checked[len(s.checked)-1].Init.Runtime,
		"the checks ran again for the runtime chosen")
	screen = shown(m)
	assert.Contains(t, screen, "Review: set up demo")
	assert.Equal(t, "Set up demo enter", litOff(m)[0].text)
	assert.Empty(t, f.handed, "nothing runs before y")
	assertFits(t, m)

	press(m, "y")
	require.Len(t, f.handed, 1)
	m.Update(handedBackMsg{label: "set up demo"})
	// "another" was made meanwhile, by something else: what setup made is
	// the one named in its answers.
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries("another", "demo"), at: consoleClock})
	assert.Nil(t, m.settingUp)
	assert.Equal(t, "demo", m.selected, "the console opens on the installation made")
	require.NotNil(t, m.acting, "with its commands, among them what is left to do")
	assert.Contains(t, columnText(m, paneTable), "set up demo finished", "said above the list, under the palette")
}

// An installation that was there before is not the one a setup made: with
// one already listed, the console opens on the new one (p4#7).
func TestSetupOpensOnTheInstallationItMade(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil, "wiki")
	require.Nil(t, m.settingUp, "a machine with installations shows them")

	cmd := press(m, "ctrl+p")
	land(m, cmd)
	typed(m, "set up")
	assert.Contains(t, shown(m), "Set up another installation")
	send(m, enter)
	require.NotNil(t, m.settingUp)
	assert.Contains(t, columnText(m, paneRail), "▌ Set up another", "the places are on the setup")

	send(m, tea.KeyPressMsg{Code: '2', Text: "2"})
	assert.Contains(t, shown(m), "Export › Identity › Review")
	send(m, enter)
	typed(m, "/srv/wiki.export")
	send(m, enter)
	typed(m, "/root/recovery.key")
	send(m, enter)
	require.Len(t, f.reviewed, 1)
	assert.Equal(t, []string{"installation", "import", "--identity=/root/recovery.key", "--", "/srv/wiki.export"}, f.reviewed[0].Args)
	// Filtered to what was there: what the setup made is shown anyway.
	m.nav.filter[int(viewOverview)] = "wiki"
	press(m, "y")
	m.Update(handedBackMsg{label: "rebuild"})
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries("wiki", "blog"), at: consoleClock})
	assert.Equal(t, "blog", m.selected)
	assert.Empty(t, m.nav.filter[int(viewOverview)])
	require.NotNil(t, m.acting, "with its commands")
}

// An import's answers do not name what it makes: with two new, made
// meanwhile, the console does not guess, and the selection stays.
func TestAnImportThatMadeOneOfTwoNewInstallationsGuessesNeither(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil, "wiki")
	land(m, m.openSetup())
	send(m, tea.KeyPressMsg{Code: '2', Text: "2"})
	send(m, enter)
	typed(m, "/srv/zeta.export")
	send(m, enter)
	typed(m, "/root/recovery.key")
	send(m, enter)
	require.Len(t, f.reviewed, 1)
	press(m, "y")
	m.Update(handedBackMsg{label: "rebuild"})
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries("alpha", "wiki", "zeta"), at: consoleClock})
	assert.Equal(t, "wiki", m.selected)
}

// A review closed, or a command that failed, goes back to the form with its
// answers; esc leaves the form for the tabs, and with installations to show,
// the setup screen.
func TestSetupKeepsItsAnswersUntilItIsDone(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil)

	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, esc)
	assert.False(t, m.settingUp.inForm)
	send(m, esc)
	require.NotNil(t, m.settingUp, "with nothing else to show, setup stays")
	send(m, enter)
	assert.Contains(t, shown(m), "--product=demo", "the answers are kept")

	// Release, product, profile, runtime and domains as they are; no
	// recovery key.
	finish := func() {
		for range 5 {
			send(m, enter)
		}
		send(m, down)
		send(m, enter)
	}
	finish()
	require.Len(t, f.reviewed, 1)
	land(m, press(m, "esc"))
	require.NotNil(t, m.settingUp)
	assert.True(t, m.settingUp.inForm, "a review closed goes back to the form")
	assert.Equal(t, "demo", m.settingUp.fields.product)

	// The answers are as they were left: no recovery key is chosen.
	for range 6 {
		send(m, enter)
	}
	require.Len(t, f.reviewed, 2)
	press(m, "y")
	_, again := m.Update(handedBackMsg{label: "set up demo", err: assert.AnError})
	land(m, again)
	require.NotNil(t, m.settingUp)
	assert.True(t, m.settingUp.inForm, "a command that failed goes back to the form")
	assert.Equal(t, "demo", m.settingUp.fields.product)
	assert.Contains(t, shown(m), "set up demo did not run")
}

// T7's last clause in the model: the form asks for no secret and offers no key
// generation (decision 3). Every field it shows is one the rail names, the
// recovery key is a public one the operator has or none, and trust in a
// release's key is init's own question (decision 17).
func TestTheSetupFormAsksForNoSecret(t *testing.T) {
	for kind := range setupKinds {
		m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
		send(m, tea.KeyPressMsg{Code: rune('1' + kind), Text: string(rune('1' + kind))})
		send(m, enter)
		var seen []string
		for range 20 {
			s := m.settingUp
			if s == nil || !s.inForm || m.acting != nil {
				break
			}
			seen = append(seen, s.focus)
			if s.focus == "recovery" {
				screen := shown(m)
				assert.Contains(t, screen, "an age public key I have")
				assert.Contains(t, screen, "no recovery key")
				assert.NotContains(t, strings.ToLower(screen), "trust")
			}
			typed(m, "x")
			send(m, enter)
		}
		require.NotEmpty(t, seen, setupNames[kind])
		for _, key := range seen {
			assert.Contains(t, setupStep, key, "%s: a field the rail does not name", setupNames[kind])
		}
		assert.NotContains(t, seen, "secret")
	}
}

// T11 on the setup screen: under the ASCII theme it holds no rune above
// U+007F, and it fits a narrow terminal.
func TestTheSetupScreenIsASCIIWhereTheConsoleIs(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{runtimes: []ops.RuntimeFound{{Name: "docker", Found: true}}}, theme.New(false, false))
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	for _, screen := range []string{shown(m)} {
		for _, r := range screen {
			if r > 0x7f {
				t.Fatalf("rune %q on the ASCII setup screen:\n%s", r, screen)
			}
		}
	}
	send(m, tea.WindowSizeMsg{Width: 70, Height: 24})
	assertFits(t, m)
}

// Under --config, or with no controller, the console offers no setup: the
// empty machine names init, and the palette has no setup row.
func TestAConsoleWithNoSetupOffersNone(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	m.setup = ConsoleSetup{}
	m.settingUp = nil
	m.readInventory()
	send(m, inventoryMsg{slot: m.inventory.slot, at: consoleClock})
	assert.Nil(t, m.settingUp)
	assert.Contains(t, shown(m), "`morzer init` sets one up")

	m = setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "demo")
	m.setup = ConsoleSetup{}
	land(m, press(m, "ctrl+p"))
	assert.NotContains(t, shown(m), "set up another installation")
}

// The secrets init left unset stay in the preview until they are set (p4#4).
func TestThePreviewKeepsTheSecretsToSet(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	answer(m, panelUnset, []string{"smtp_password", "api_key"}, nil)
	assert.Equal(t, rowUnset, m.overviewRow(), "the Overview opens on them")
	assert.Contains(t, tableLine(t, m, "Secrets"), "2 not set")
	assert.Contains(t, previewText(m), "none has a value: smtp_password api_key")
	assert.Equal(t, []string{"Commands  ctrl+p"}, buttonsOf(m), "which copies `secret set` for each")
	answer(m, panelUnset, []string(nil), nil)
	assert.NotContains(t, shown(m), "Secrets")
}

// Setup reached from a machine that has installations: its answers outlive
// leaving it, a bundle's runtimes are offered with one found here chosen, and
// its review says nothing of the selected installation's lock (row 53).
func TestSetupFromThePaletteKeepsItsAnswersAndNamesARuntime(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	s := &fakeSetup{
		release:  SetupRelease{Runtimes: []string{"quadlet", "docker"}},
		runtimes: []ops.RuntimeFound{{Name: "quadlet", Problem: "podman is not installed"}, {Name: "docker", Found: true}},
	}
	m := setupConsole(t, f, s, nil, "wiki")
	require.Nil(t, m.settingUp, "a machine with an installation opens on it")
	answer(m, panelStatus, ops.Status{LockHeldBy: &ports.LockOwner{Type: "update", OperationID: "op_1", PID: 7}}, nil)

	land(m, m.openSetup())
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, esc)
	send(m, esc)
	require.Nil(t, m.settingUp, "esc leaves setup where there is something else to show")
	land(m, m.openSetup())
	send(m, enter)
	assert.Contains(t, shown(m), "--product=demo", "the answers are kept while the console runs")

	// Release, product, profile, runtime and domains as they are; no
	// recovery key.
	for range 5 {
		send(m, enter)
	}
	send(m, down)
	send(m, enter)
	require.NotEmpty(t, s.answers)
	assert.Equal(t, "docker", s.answers[len(s.answers)-1].Init.Runtime, "the runtime found here is chosen, and carried")
	require.Len(t, f.reviewed, 1)
	review := shown(m)
	assert.NotContains(t, review, "the lock is held by", "the selected installation's lock is not the setup's")
	assert.NotContains(t, review, "the lock is free")
}

// Checks read for answers since changed are said to be read again, not
// shown as the new answers' own.
func TestSetupSaysItsChecksAreReadAgain(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	s := m.settingUp
	require.NotNil(t, s)
	s.checks = []events.CheckResult{{ID: "tools.docker", Status: events.CheckOK}}
	assert.NotContains(t, shown(m), "reading again")
	s.checking = true
	screen := shown(m)
	assert.Contains(t, screen, "tools.docker")
	assert.Contains(t, screen, "reading again")
}

// Read again when the status bar says r: on the setup screen too.
func TestSetupReadsTheInstallationsAgainOnR(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	require.NotNil(t, m.settingUp)
	before := m.inventory.slot
	assert.NotNil(t, m.key("r"))
	assert.NotEqual(t, before, m.inventory.slot, "a read of the installations started")
}

// A runtime the step chose before the machine was read is chosen again once
// it is, a found one first, and the checks run for it; one the operator
// chose is kept.
func TestSetupChoosesItsRuntimeAgainAsTheReadsLand(t *testing.T) {
	s := &fakeSetup{release: SetupRelease{Runtimes: []string{"quadlet", "docker"}}}
	m := setupConsole(t, &fakeAct{}, s, nil)
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	st := m.settingUp
	require.NotNil(t, st)
	require.Equal(t, "quadlet", st.fields.runtime, "nothing is known found: the release's first")

	send(m, setupRuntimesMsg{gen: st.gen, runtimes: []ops.RuntimeFound{
		{Name: "quadlet", Problem: "podman is not installed"}, {Name: "docker", Found: true},
	}})
	assert.Equal(t, "docker", st.fields.runtime, "the one found here, once it is known")
	assert.Equal(t, "./bundle\x00docker", st.checkedFor, "the checks run for the runtime chosen")
	require.NotEmpty(t, s.checked)
	assert.Equal(t, "docker", s.checked[len(s.checked)-1].Init.Runtime)

	st.fields.runtime = "quadlet" // the operator's
	send(m, setupRuntimesMsg{gen: st.gen, runtimes: []ops.RuntimeFound{
		{Name: "quadlet", Problem: "podman is not installed"}, {Name: "docker", Found: true},
	}})
	assert.Equal(t, "quadlet", st.fields.runtime, "a choice of the operator's is kept")
}

// A profile the next release read does not have is none, and so selected.
func TestSetupDropsAProfileTheReleaseNoLongerHas(t *testing.T) {
	s := &fakeSetup{release: SetupRelease{Profiles: []string{"a", "b", "c"}, Runtimes: []string{"docker"}}}
	m := setupConsole(t, &fakeAct{}, s, nil)
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	st := m.settingUp
	require.NotNil(t, st.profiles)
	st.fields.profile = "c"
	st.profiles.Options(m.profileOptions(st)...) // the cursor on c, the last
	send(m, setupReleaseMsg{gen: st.gen, release: st.releaseFor, read: SetupRelease{Profiles: []string{"x"}, Runtimes: []string{"docker"}}})
	assert.Empty(t, st.fields.profile)
	assert.Empty(t, st.profiles.GetValue())
}

// The secrets to set, read again and failing: kept, and said to be not
// current; never read: said so.
func TestThePreviewSaysTheSecretsToSetAreNotCurrent(t *testing.T) {
	m := newTestConsole(t, 140, 30, nil)
	listed(m, entries("demo"), nil)
	answer(m, panelStatus, ops.Status{Product: "demo", InstallationID: "inst_demo"}, nil)
	answer(m, panelUnset, nil, errors.New("state is locked"))
	assert.Contains(t, tableLine(t, m, "Secrets"), "not read")
	assert.Contains(t, previewText(m), "state is locked")
	answer(m, panelUnset, []string{"TOKEN"}, nil)
	assert.NotContains(t, shown(m), "not current")
	answer(m, panelUnset, nil, errors.New("state is locked"))
	assert.Contains(t, tableLine(t, m, "Secrets"), "not current: TOKEN")
}

// A paste reaches the setup form's field, as typing does.
func TestTheSetupFormTakesAPaste(t *testing.T) {
	m := setupConsole(t, &fakeAct{review: ConsoleReview{Passed: true}}, &fakeSetup{}, nil)
	send(m, enter)
	send(m, tea.PasteMsg{Content: "./pasted-bundle"})
	send(m, enter)
	typed(m, "demo")
	send(m, esc)
	send(m, esc)
	send(m, enter)
	assert.Contains(t, shown(m), "./pasted-bundle")
}

// morzer's place is there with no installation: it takes the setup's columns,
// a later read of the machine leaves it there, and the setup comes back as it
// was.
func TestMorzersPlaceOpensWithNoInstallation(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	require.NotNil(t, m.settingUp)
	m.settingUp.fields.product = "wiki"
	m.nav.focus = paneRail
	drain(m, m.key("down"))
	require.Nil(t, m.settingUp, "the place under the setup's")
	assert.Equal(t, viewMorzer, m.nav.view)
	assert.Contains(t, columnText(m, paneTable), "Version")
	m.readInventory()
	send(m, inventoryMsg{slot: m.inventory.slot, at: consoleClock})
	assert.Nil(t, m.settingUp, "the next read of the machine does not take it back")
	m.key("1")
	assert.Equal(t, viewMorzer, m.nav.view, "no installation has an Overview")

	drain(m, m.key("up"))
	require.NotNil(t, m.settingUp)
	assert.Equal(t, "wiki", m.settingUp.fields.product)
}
