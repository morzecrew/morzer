package tty

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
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
	right = tea.KeyPressMsg{Code: tea.KeyRight}
	back  = tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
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
	assert.Equal(t, []string{"A new installation", "Rebuild from an export", "Rebuild from a backup", "Join a fleet"}, buttonsOf(m))
	assert.Equal(t, "A new installation enter", litOff(m)[0].text)
	var asked []string
	for _, r := range m.setupRows() {
		asked = append(asked, r.label)
	}
	assert.Equal(t, []string{"How", "Release", "Name", "Profile", "Runs with", "Domains", "Recovery key", "Public key"}, asked)
	assert.Contains(t, screen, "8 of 8 left")
	assertFits(t, m)
	send(m, tea.WindowSizeMsg{Width: 140, Height: 60}) // room for the checks under the open question

	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, enter)
	assert.Equal(t, []string{"None", "embedded", "Back"}, buttonsOf(m), "the local bundle's profiles are offered")
	screen = columnText(m, paneTable)
	assert.Contains(t, screen, "morzer init --product=demo --release=./bundle", "the command grows under the questions")
	assert.Less(t, strings.Index(screen, "tool.sops  sops is not installed"), strings.Index(screen, "tool.docker  docker 29.7.2"), "what failed first")
	assert.Regexp(t, `✓  Release +\./bundle`, screen)
	assert.Regexp(t, `✓  Name +demo`, screen)
	assert.Contains(t, screen, "5 of 8 left")
	send(m, right)
	send(m, enter)

	assert.Equal(t, []string{"docker", "quadlet", "Back"}, buttonsOf(m), "a bundle read names its runtimes")
	assert.Equal(t, "docker enter", litOff(m)[0].text, "the one found here")
	assert.Contains(t, previewText(m), "docker found quadlet not found: podman is not installed")
	send(m, right)
	send(m, enter)
	send(m, enter) // no domain
	send(m, right) // no recovery key
	assert.Empty(t, f.reviewed, "nothing is reviewed before every question is answered")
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
	assert.Empty(t, m.settingUp.done, "the setup starts over")
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Equal(t, "demo", m.selected, "the console opens on the installation made")
	require.NotNil(t, m.acting, "with its commands, among them what is left to do")
	assert.Contains(t, columnText(m, paneTable), "set up demo finished", "said above the list, under the palette")
	press(m, "esc")
	land(m, m.openSetup())
	assert.Equal(t, "kind", m.question().key, "the next one is asked from the start")
}

// An installation that was there before is not the one a setup made: with
// one already listed, the console opens on the new one (p4#7).
func TestSetupOpensOnTheInstallationItMade(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil, "wiki")
	require.Equal(t, viewOverview, m.nav.view, "a machine with installations shows them")

	cmd := press(m, "ctrl+p")
	land(m, cmd)
	typed(m, "set up")
	assert.Regexp(t, `Set up another +an installation`, shown(m))
	send(m, enter)
	require.Equal(t, viewSetup, m.nav.view)
	assert.Contains(t, columnText(m, paneRail), "▌ + Set up another", "the places are on the setup")

	send(m, right)
	send(m, enter)
	assert.Contains(t, columnText(m, paneTable), "Recovery identity")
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
	drain(m, m.goScope("wiki"))
	land(m, m.openSetup())
	send(m, right)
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
	assert.Equal(t, viewOverview, m.nav.view)
	assert.Nil(t, m.acting, "nor are wiki's commands what is left to do")
}

// A review closed, or a command that failed, goes back to the question it was opened
// from, every answer kept; esc leaves a question for the list, and with nothing else to
// show the setup stays.
func TestSetupKeepsItsAnswersUntilItIsDone(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil)

	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, esc)
	assert.Equal(t, paneTable, m.focused())
	assert.Regexp(t, `› ·  Name +demo`, columnText(m, paneTable), "typed, and not gone on from")
	send(m, esc)
	press(m, "1")
	require.Equal(t, viewSetup, m.nav.view, "with nothing else to show, setup stays")
	send(m, enter)
	send(m, enter)
	require.True(t, m.typing())

	// Profile, runtime and domains as they are; no recovery key.
	for range 4 {
		send(m, enter)
	}
	send(m, right)
	send(m, enter)
	require.Len(t, f.reviewed, 1)
	land(m, press(m, "esc"))
	assert.Equal(t, viewSetup, m.nav.view)
	assert.Equal(t, "recovery", m.question().key, "a review closed goes back to the last question")
	assert.Equal(t, "Go without one enter", litOff(m)[0].text, "the light on its answer")
	assert.Equal(t, "demo", m.settingUp.fields.product)

	send(m, enter)
	require.Len(t, f.reviewed, 2, "nothing is left to ask")
	press(m, "y")
	_, again := m.Update(handedBackMsg{label: "set up demo", err: assert.AnError})
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries("other"), at: consoleClock})
	assert.Equal(t, viewSetup, m.nav.view, "it made nothing, whatever is listed next")
	assert.Equal(t, "recovery", m.question().key, "a command that failed does too")
	assert.Equal(t, "demo", m.settingUp.fields.product)
	assert.Contains(t, shown(m), "set up demo did not run")
	land(m, again)
	assert.Equal(t, viewSetup, m.nav.view)
	m.Update(handedBackMsg{label: "restart demo"})
	send(m, inventoryMsg{slot: m.inventory.slot, entries: entries("other"), at: consoleClock})
	assert.Equal(t, "demo", m.settingUp.fields.product, "nor is another command's end the setup's")

	press(m, "esc")
	press(m, "enter")
	assert.Equal(t, "Go without one enter", litOff(m)[0].text, "from the list too, the light is on its answer")
}

// A command that ended and made nothing the list has keeps the setup and its answers;
// one that made something starts it over, from its first question.
func TestTheSetupStartsOverOnlyOnceItMadeSomething(t *testing.T) {
	made := func(products ...string) *consoleModel {
		m := setupConsole(t, &fakeAct{review: ConsoleReview{Passed: true}}, &fakeSetup{}, nil)
		send(m, right)
		send(m, enter)
		typed(m, "/srv/wiki.export")
		send(m, enter)
		typed(m, "/root/recovery.key")
		send(m, enter)
		press(m, "y")
		m.Update(handedBackMsg{label: "rebuild"})
		send(m, inventoryMsg{slot: m.inventory.slot, entries: entries(products...), at: consoleClock})
		return m
	}
	m := made()
	assert.Equal(t, viewSetup, m.nav.view)
	assert.Equal(t, "identity", m.question().key)
	assert.Equal(t, "/srv/wiki.export", m.settingUp.fields.export)

	m = made("wiki")
	assert.Equal(t, "wiki", m.selected)
	press(m, "esc")
	draft := m.settingUp.fields
	land(m, m.openSetup())
	m.settingUp.fields.kind, m.settingUp.fields.export, m.settingUp.fields.identity = setupNames[SetupExport], "/srv/wiki.export", "/root/recovery.key"
	m.readInventory()
	m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries("wiki"), at: consoleClock})
	assert.Equal(t, viewSetup, m.nav.view, "opened once, the same answers given again are another's")
	m.settingUp.fields = draft
	m.toQuestion("kind")
	assert.Equal(t, "kind", m.question().key)
	assert.Empty(t, m.settingUp.fields.export)
	assert.Equal(t, "A new installation enter", litOff(m)[0].text)
}

// An answer changed later is asked for again, and Next goes to what is not answered
// yet: to the review once nothing is.
func TestNextGoesToWhatIsNotAnsweredYet(t *testing.T) {
	f := &fakeAct{review: ConsoleReview{Passed: true}}
	m := setupConsole(t, f, &fakeSetup{}, nil)
	send(m, enter)
	assert.Equal(t, []string{"Next", "Back  shift+tab"}, buttonsOf(m))
	send(m, enter)
	assert.Contains(t, columnText(m, paneTable), "a release is needed")
	assert.Equal(t, "release", m.question().key)
	typed(m, "r")
	assert.NotContains(t, previewText(m), "is needed", "until it is typed")
	send(m, enter)
	typed(m, "demo")
	send(m, enter)
	require.Equal(t, "profile", m.question().key)

	send(m, back)
	send(m, back)
	require.Equal(t, "release", m.question().key)
	send(m, tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, "profile", m.question().key, "tab goes on, past what is answered")
	send(m, back)
	send(m, tea.KeyPressMsg{Code: tea.KeyDown})
	require.Equal(t, "Next enter", litOff(m)[0].text, "down scrolls: no key lights Back while a question is typed")
	send(m, tea.KeyPressMsg{Code: tea.KeyTab})
	require.Equal(t, "profile", m.question().key)
	send(m, back)
	send(m, back)
	typed(m, "2")
	assert.False(t, m.settingUp.done["release"])
	send(m, enter)
	assert.Equal(t, "profile", m.question().key, "the name is answered already")
	for range 3 {
		send(m, enter)
	}
	send(m, right)
	press(m, "esc")
	hitRow(t, m, "Release")
	send(m, enter)
	typed(m, "3")
	send(m, enter)
	assert.Equal(t, "recovery", m.question().key)
	send(m, right)
	send(m, enter)
	require.Len(t, f.reviewed, 1)
	assert.Contains(t, f.reviewed[0].Args, "--release=r23")

	land(m, press(m, "esc"))
	press(m, "esc")
	hitRow(t, m, "Name")
	send(m, enter)
	assert.Equal(t, []string{"Review", "Back  shift+tab"}, buttonsOf(m), "the rest is answered")
	assert.Contains(t, stripped(m.hints()), "enter review it")
	send(m, enter)
	assert.Len(t, f.reviewed, 2)
}

// Answered out of order, what is left above is asked after the last question.
func TestWhatWasPassedOverIsAskedAtTheEnd(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	send(m, enter)
	m.toQuestion("recovery")
	send(m, right)
	send(m, enter)
	assert.Equal(t, "release", m.question().key)
	assert.Nil(t, m.acting, "not the review yet")
	send(m, enter)
	require.Contains(t, columnText(m, paneTable), "✗ a release is needed")
	send(m, back)
	assert.NotContains(t, columnText(m, paneTable), "a release is needed", "which is said of the release alone")
}

// hitRow puts the list's cursor on the row labelled what.
func hitRow(t *testing.T, m *consoleModel, what string) {
	t.Helper()
	id := m.listID()
	for range m.listRows(id) {
		press(m, "up")
	}
	for range m.listRows(id) {
		if r, _ := m.currentRow(id); r.label == what {
			return
		}
		press(m, "down")
	}
	require.Failf(t, "no such row", "%q is not in:\n%s", what, shown(m))
}

// An answer the command cannot be made with is said where it is typed, and not gone on
// from.
func TestAnAnswerTheCommandCannotTakeSaysWhy(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	made := m.setup.Action
	m.setup.Action = func(a SetupAnswers) (ConsoleAction, error) {
		if a.Init.Product == "De mo" {
			return ConsoleAction{}, errors.New("a name is lower case, with no space")
		}
		return made(a)
	}
	send(m, enter)
	typed(m, "r")
	send(m, enter)
	typed(m, "De mo")
	send(m, enter)
	assert.Equal(t, "product", m.question().key)
	assert.Contains(t, columnText(m, paneTable), "✗ a name is lower case, with no space", "under its field")
	assert.Equal(t, 2, strings.Count(columnText(m, paneTable), "a name is lower case, with no space"), "in the command's place too")
}

// The field takes a line's own keys, and what is around the cursor shows where all of
// it does not fit.
func TestAQuestionIsEditedAsALineIs(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	send(m, enter)
	typed(m, "bundle")
	send(m, tea.KeyPressMsg{Code: tea.KeyHome})
	typed(m, "./")
	assert.Equal(t, "./bundle", m.settingUp.fields.release)
	assert.Contains(t, typing(m), "./▏bundle", "the cursor where it is")
	send(m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
	assert.Equal(t, "./", m.settingUp.fields.release)

	typed(m, strings.Repeat("a", 80)+"END")
	assert.Contains(t, typing(m), "aEND▏", "its end, where the cursor is")
	send(m, tea.KeyPressMsg{Code: tea.KeyHome})
	assert.Contains(t, typing(m), "▏./aaa")
	assertFits(t, m)
	type other struct{} // as what ctrl+v read comes back
	m.settingUp.inputFor = ""
	send(m, other{})
	assert.Equal(t, "release", m.settingUp.inputFor, "a message of the field's own reaches it")
	m.Update(tea.WindowSizeMsg{Width: 50, Height: 12})
	typed(m, "z")
	assert.NotContains(t, m.settingUp.fields.release, "z", "nothing is typed unseen")
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 40})

	send(m, esc)
	assert.Empty(t, typing(m), "nothing is typed there now")
	d := m.layout().detail
	pressAt(m, d.x+4, d.y+3)
	assert.True(t, m.typing(), "a click on the question is there again")
}

// T7's last clause in the model: the form asks for no secret and offers no key
// generation (decision 3). These are all the questions there are: the recovery key is a
// public one the operator has or none, and trust in a release's key is init's own
// question (decision 17).
func TestTheSetupFormAsksForNoSecret(t *testing.T) {
	fresh := []string{"Release", "Name", "Profile", "Runs with", "Domains", "Recovery key", "Public key"}
	for kind, want := range map[SetupKind][]string{
		SetupNew:    fresh,
		SetupExport: {"Export", "Recovery identity"},
		SetupBackup: {"Recovery identity", "Backup", "Target", "Credentials file"},
		SetupJoin:   append(slices.Clone(fresh), "Fleet repository", "Sync recipient"),
	} {
		t.Run(setupNames[kind], func(t *testing.T) {
			m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
			for range kind {
				send(m, right)
			}
			send(m, enter)
			var seen []string
			for range 20 {
				if m.acting != nil {
					break
				}
				q := m.question()
				seen = append(seen, q.name)
				if q.key == "recovery" {
					assert.Equal(t, []string{"I have its public key", "Go without one", "Back"}, buttonsOf(m))
					assert.NotContains(t, strings.ToLower(shown(m)), "trust")
				}
				if m.typing() {
					typed(m, "x")
				}
				send(m, enter)
			}
			require.NotNil(t, m.acting, "asked for its review")
			assert.Equal(t, want, seen)
		})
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
	m.setView(viewOverview)
	m.readInventory()
	send(m, inventoryMsg{slot: m.inventory.slot, at: consoleClock})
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
	require.Equal(t, viewOverview, m.nav.view, "a machine with an installation opens on it")
	answer(m, panelStatus, ops.Status{LockHeldBy: &ports.LockOwner{Type: "update", OperationID: "op_1", PID: 7}}, nil)

	land(m, m.openSetup())
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	typed(m, "demo")
	send(m, esc)
	press(m, "1")
	require.Equal(t, viewOverview, m.nav.view, "a digit goes to its place from here too")
	land(m, m.openSetup())
	assert.Equal(t, "product", m.question().key, "where it was left")
	assert.Contains(t, shown(m), "--product=demo", "the answers are kept while the console runs")

	// Name, profile, runtime and domains as they are; no recovery key.
	for range 4 {
		send(m, enter)
	}
	send(m, right)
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
	send(m, tea.WindowSizeMsg{Width: 140, Height: 60})
	s := m.settingUp
	s.checkedFor = "read"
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
	require.Equal(t, viewSetup, m.nav.view)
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
	require.Equal(t, "quadlet", st.fields.runtime, "nothing is known found: the release's first")
	m.toQuestion("runtime")

	send(m, setupRuntimesMsg{runtimes: []ops.RuntimeFound{
		{Name: "quadlet", Problem: "podman is not installed"}, {Name: "docker", Found: true},
	}})
	assert.Equal(t, "docker", st.fields.runtime, "the one found here, once it is known")
	assert.Equal(t, "quadlet enter", litOff(m)[0].text, "the light where it was: Enter presses what it was on")
	assert.Equal(t, "./bundle\x00docker", st.checkedFor, "the checks run for the runtime chosen")
	assert.Equal(t, "docker", s.answers[len(s.answers)-1].Init.Runtime, "and the command names it")
	require.NotEmpty(t, s.checked)
	assert.Equal(t, "docker", s.checked[len(s.checked)-1].Init.Runtime)

	send(m, enter)
	assert.True(t, st.done["runtime"])
	send(m, setupRuntimesMsg{runtimes: []ops.RuntimeFound{
		{Name: "quadlet", Problem: "podman is not installed"}, {Name: "docker", Found: true},
	}})
	assert.Equal(t, "quadlet", st.fields.runtime, "a choice of the operator's is kept")

	send(m, setupReleaseMsg{release: st.releaseFor, read: SetupRelease{Runtimes: []string{"docker"}}})
	assert.Equal(t, "docker", st.fields.runtime, "but not one the release has no longer")
	assert.False(t, st.done["runtime"], "which is asked again")
}

// A profile the next release read does not have is none, and is asked for again.
func TestSetupDropsAProfileTheReleaseNoLongerHas(t *testing.T) {
	s := &fakeSetup{release: SetupRelease{Profiles: []string{"a", "b", "c"}, Runtimes: []string{"docker"}}}
	m := setupConsole(t, &fakeAct{}, s, nil)
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	m.toQuestion("profile")
	for range 3 {
		send(m, right)
	}
	send(m, enter)
	st := m.settingUp
	require.Equal(t, "c", st.fields.profile)
	require.True(t, st.done["profile"])
	m.toQuestion("profile")
	send(m, setupReleaseMsg{release: st.releaseFor, read: SetupRelease{Profiles: []string{"c", "x"}, Runtimes: []string{"docker"}}})
	assert.True(t, st.done["profile"], "one it has is kept")
	assert.Equal(t, "c enter", litOff(m)[0].text, "the light on it, wherever it is now")
	send(m, setupReleaseMsg{release: st.releaseFor, read: SetupRelease{Profiles: []string{"x"}, Runtimes: []string{"docker"}}})
	assert.Empty(t, st.fields.profile)
	assert.False(t, st.done["profile"])
	assert.Equal(t, paneTable, m.focused(), "its button gone, the light is on the question")

	st.fields.profile = "typed"
	send(m, setupReleaseMsg{release: st.releaseFor, read: SetupRelease{}})
	assert.Equal(t, "typed", st.fields.profile, "one of a release whose profiles are not known is kept")
}

// A question opened again says the answer it has.
func TestAnAnsweredChoiceOpensWithItsAnswer(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	assert.NotRegexp(t, `How +A new installation`, columnText(m, paneTable), "not answered yet")
	send(m, right)
	send(m, enter)
	require.Equal(t, "export", m.question().key)
	m.toQuestion("kind")
	assert.Regexp(t, `How +Rebuild from an export`, columnText(m, paneTable))
	assert.Equal(t, "Rebuild from an export enter", litOff(m)[0].text)
	assert.Contains(t, columnText(m, paneTable), "from the file `installation export` wrote", "what the choice lit is")
	send(m, right)
	assert.Contains(t, columnText(m, paneTable), "from a backup that carries it")
}

// While the release is read its profile is neither typed nor chosen: nothing typed on
// ahead is lost, or taken for the console's own keys. Read, it is asked.
func TestTheProfileWaitsForTheRelease(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{release: SetupRelease{Profiles: []string{"embedded"}}}, nil)
	m.toQuestion("product")
	typed(m, "demo")
	send(m, enter)
	m.toQuestion("release")
	typed(m, "./bundle")
	_, read := m.Update(enter)
	assert.Equal(t, "profile", m.question().key)
	assert.Contains(t, columnText(m, paneTable), "reading the release")
	assert.Empty(t, buttonsOf(m))
	assert.Empty(t, litOff(m), "nothing for Enter to act on:\n%s", shown(m))
	assert.NotContains(t, stripped(m.hints()), "enter")
	for _, k := range "qa?1" {
		_, cmd := m.Update(tea.KeyPressMsg{Code: k, Text: string(k)})
		assert.Nil(t, cmd, "%q typed on ahead is not the console's", k)
	}
	m.Update(tea.PasteMsg{Content: "ahead"})
	assert.False(t, m.nav.help)
	assert.Empty(t, m.settingUp.fields.profile)
	m.Update(tea.KeyPressMsg{Code: tea.KeyTab})
	assert.Equal(t, "profile", m.question().key, "nor is there anything to go on from")
	m.Update(inventoryMsg{slot: m.inventory.slot, at: consoleClock})
	assert.Equal(t, panePreview, m.focused(), "another read leaves it")
	land(m, read)
	assert.Equal(t, []string{"None", "embedded", "Back"}, buttonsOf(m))
	assert.Equal(t, "None enter", litOff(m)[0].text)

	send(m, right)
	send(m, enter)
	m.toQuestion("release")
	typed(m, "/")
	_, read = m.Update(enter)
	m.toQuestion("profile")
	require.Contains(t, columnText(m, paneTable), "reading the release")
	land(m, read)
	assert.Equal(t, "embedded enter", litOff(m)[0].text, "on the answer it had")

	// Left for the list meanwhile, the light stays there.
	m.toQuestion("release")
	typed(m, "2")
	_, read = m.Update(enter)
	send(m, esc)
	land(m, read)
	assert.Equal(t, paneTable, m.focused())
	assert.Equal(t, "./bundle/2", m.settingUp.releaseFor)

	// The setup opened again takes a read asked for before.
	m.toQuestion("release")
	typed(m, "3")
	_, read = m.Update(enter)
	land(m, m.openSetup())
	land(m, read)
	assert.False(t, m.settingUp.reading)
	assert.False(t, m.settingUp.checking)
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

// A paste reaches the question being typed, as typing does.
func TestAQuestionTakesAPaste(t *testing.T) {
	m := setupConsole(t, &fakeAct{review: ConsoleReview{Passed: true}}, &fakeSetup{}, nil)
	send(m, enter)
	send(m, tea.PasteMsg{Content: "./pasted-bundle"})
	send(m, enter)
	assert.Equal(t, "./pasted-bundle", m.settingUp.fields.release)
	send(m, esc)
	send(m, tea.PasteMsg{Content: "nowhere"})
	assert.Empty(t, m.settingUp.fields.product, "nothing is typed in the list")
}

// morzer's place is there with no installation: it takes the setup's columns,
// a later read of the machine leaves it there, and the setup comes back as it
// was.
func TestMorzersPlaceOpensWithNoInstallation(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	require.Equal(t, viewSetup, m.nav.view)
	m.settingUp.fields.product = "wiki"
	m.nav.focus = paneRail
	drain(m, m.key("down"))
	require.Equal(t, viewMorzer, m.nav.view, "the place under the setup's")
	assert.Contains(t, columnText(m, paneTable), "Version")
	m.readInventory()
	send(m, inventoryMsg{slot: m.inventory.slot, at: consoleClock})
	assert.Equal(t, viewMorzer, m.nav.view, "the next read of the machine does not take it back")
	m.key("1")
	assert.Equal(t, viewMorzer, m.nav.view, "no installation has an Overview")

	drain(m, m.key("up"))
	require.Equal(t, viewSetup, m.nav.view)
	assert.Equal(t, "wiki", m.settingUp.fields.product)
}

// The setup is a place like any other: `:` goes there by name where the console offers
// one, a filter narrows its questions, and one that keeps none says so.
func TestTheSetupIsAPlaceLikeAnyOther(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{runtimes: []ops.RuntimeFound{{Name: "docker", Found: true}}}, nil, "wiki")
	hit(m, ":", "s", "e", "t", "u")
	assert.Contains(t, shown(m), "cfg settings setup all doc")
	send(m, enter)
	require.Equal(t, viewSetup, m.nav.view)
	assert.Equal(t, "docker", m.settingUp.fields.runtime, "read as it opens")
	send(m, esc)
	hit(m, "/", "k", "e", "y")
	assert.Equal(t, 2, len(m.listRows(m.listID())))
	hit(m, "z")
	assert.Contains(t, shown(m), "no row matches the filter")
	assert.NotPanics(t, func() { send(m, enter); send(m, enter); shown(m) })

	m = newTestConsole(t, 140, 40, nil)
	listed(m, entries("wiki"), nil)
	hit(m, ":", "s", "e", "t", "u")
	assert.NotContains(t, shown(m), "settings setup")
	hit(m, "enter")
	assert.Contains(t, shown(m), "nothing is called that")
}

// A short list under a narrow terminal's bar has every question, the one at hand in the
// strip under it, and what does not fit of the checks is counted.
func TestTheSetupOnASmallTerminal(t *testing.T) {
	m := goldenSetup(t, "wiki")
	land(m, m.openSetup())
	send(m, enter)
	typed(m, "./bundle")
	send(m, enter)
	for i := range 20 {
		m.settingUp.checks = append(m.settingUp.checks, events.CheckResult{ID: fmt.Sprintf("tool.%d", i), Status: events.CheckOK})
	}
	for _, size := range [][2]int{{60, 16}, {80, 24}, {110, 16}, {120, 24}, {120, 40}, {170, 27}} {
		t.Run(fmt.Sprintf("%dx%d", size[0], size[1]), func(t *testing.T) {
			m.Update(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			m.toQuestion("product")
			assert.Contains(t, typing(m), "▏", "the field shows")
			assertFits(t, m)
			m.nav.focus = paneTable
			assert.Contains(t, shown(m), "›", "the row shows")
			assertFits(t, m)
		})
	}
	for h := consoleMinH; h <= 44; h++ {
		m.Update(tea.WindowSizeMsg{Width: 120, Height: h})
		list := columnText(m, paneTable)
		whole := strings.Contains(list, "What it will run")
		assert.Equal(t, whole, strings.Contains(list, "What init checks first"), "the checks go with the command, 120x%d:\n%s", h, list)
		if whole {
			assert.Contains(t, list, "tool.sops")
			assert.NotContains(t, list, "init's checks:")
		}
	}
	kind := m.settingUp.fields.kind
	m.settingUp.fields.kind = setupNames[SetupExport]
	for h := consoleMinH; h <= 44; h++ {
		m.Update(tea.WindowSizeMsg{Width: 120, Height: h})
		list := columnText(m, paneTable)
		assert.Contains(t, list, "$ morzer init", "one with no checks, 120x%d:\n%s", h, list)
	}
	assert.Len(t, m.setupUnder(60, 3), 3, "all of it where it fits")
	short := m.setupUnder(60, 2)
	require.Len(t, short, 1, "its title gives way first")
	assert.Contains(t, stripped(short[0]), "$ morzer init")
	m.settingUp.fields.kind = kind
	m.toQuestion("product")
	m.nav.focus = paneTable
	m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	assert.Contains(t, shown(m), "Each command names it with --product.", "the strip says what is asked")

	m.toQuestion("product")
	m.Update(tea.WindowSizeMsg{Width: 60, Height: 16})
	list := columnText(m, paneTable)
	assert.Contains(t, list, "its name on this machine", "no detail is drawn: its row says what it takes")
	assert.Contains(t, list, "› Next")
	assertFits(t, m)
	m.nav.focus = paneTable

	m.Update(tea.WindowSizeMsg{Width: 120, Height: 24})
	list = columnText(m, paneTable)
	assert.Contains(t, list, "$ morzer init --product=", "a row for the command")
	assert.Contains(t, list, "init's checks: 1 failed, 21 passed", "and one for its checks")
	m.settingUp.checking = true
	assert.Contains(t, columnText(m, paneTable), "init's checks: reading")
	m.settingUp.checking, m.settingUp.checksErr = false, errors.New("no docker")
	assert.Contains(t, columnText(m, paneTable), "init's checks: no docker")
	m.settingUp.checksErr = nil
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 27})
	list = columnText(m, paneTable)
	assert.Contains(t, list, "tool.sops", "what failed first")
	assert.Regexp(t, `\d+ more checks`, list)
}

// Under the questions: sudo is named where the command needs it, init's checks for each
// kind of setup that runs init, and an option with nothing to say of it is one row.
func TestWhatStandsUnderTheQuestions(t *testing.T) {
	m := goldenSetup(t)
	m.Update(tea.WindowSizeMsg{Width: 140, Height: 60})
	made := m.setup.Action
	m.setup.Action = func(a SetupAnswers) (ConsoleAction, error) {
		action, err := made(a)
		action.Sudo = true
		return action, err
	}
	for kind, checks := range [setupKinds]bool{SetupNew: true, SetupJoin: true} {
		t.Run(setupNames[kind], func(t *testing.T) {
			m.toQuestion("kind")
			land(m, m.buttons()[kind].press())
			list := columnText(m, paneTable)
			assert.Contains(t, list, "sudo asks for your password after the hand-over.")
			assert.Equal(t, checks, strings.Contains(list, "What init checks first"))
		})
	}

	m = goldenSetup(t)
	m.settingUp.runtimes[1].Problem = strings.Repeat("podman is not installed ", 6)
	m.toQuestion("runtime")
	_, _, lines := m.setupDetail(60)
	i := slices.IndexFunc(lines, func(l string) bool { return stripped(l) == "As the release names it" })
	require.Positive(t, i, "%q", lines)
	assert.Equal(t, "docker", stripped(lines[i+1]))
	assert.Equal(t, "  found", stripped(lines[i+2]))
}

// Installations that come and go take nothing from the question being typed, nor what
// is said of a command that failed: an init that failed may have listed one.
func TestTheSetupOutlivesTheInstallationsBesideIt(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil, "wiki", "blog")
	drain(m, m.goScope("wiki"))
	land(m, m.openSetup())
	send(m, enter)
	typed(m, "./bun")
	for _, left := range [][]string{{"blog"}, {}, {"demo"}} {
		m.readInventory()
		m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries(left...), at: consoleClock})
		assert.True(t, m.typing(), "%v listed", left)
	}
	typed(m, "dle")
	assert.Equal(t, "./bundle", m.settingUp.fields.release)

	m = setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	m.outcome, m.outcomeOK = "set up demo did not run", false
	m.readInventory()
	m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries("demo"), at: consoleClock})
	assert.Empty(t, m.selected)
	assert.Contains(t, shown(m), "set up demo did not run")
}

// A question found with a filter is the one edited until it is left, whatever its
// answer becomes: the filter goes as it is opened.
func TestAFilterDoesNotMoveTheQuestionEdited(t *testing.T) {
	m := setupConsole(t, &fakeAct{}, &fakeSetup{}, nil)
	send(m, enter)
	typed(m, "./demo")
	send(m, enter)
	typed(m, "demo")
	send(m, enter)
	for _, open := range []string{"enter", "click"} {
		t.Run(open, func(t *testing.T) {
			send(m, esc)
			hit(m, "/", "d", "e", "m", "o", "enter", "g")
			require.Equal(t, "release", m.question().key)
			require.Len(t, m.listRows(m.listID()), 2)
			if open == "enter" {
				send(m, enter)
			} else {
				d := m.layout().detail
				pressAt(m, d.x+4, d.y+3)
			}
			send(m, tea.KeyPressMsg{Code: tea.KeyHome})
			send(m, tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl})
			typed(m, "./demo")
			assert.Equal(t, "release", m.question().key)
			assert.Equal(t, "./demo", m.settingUp.fields.release)
			assert.Equal(t, "demo", m.settingUp.fields.product)
		})
	}
	send(m, esc)
	hit(m, "/", "d", "e", "m", "o", "enter")
	require.Len(t, m.listRows(m.listID()), 2)
	land(m, m.openSetup())
	assert.Empty(t, m.nav.filter[int(viewSetup)], "nor where it is opened on one")
}

// What a setup made is opened where the operator still is where it left them. Gone on
// to something else, or with the answers changed since, that stays as it is.
// The only installation on the machine is still the scope, as one nobody chose is.
func TestWhatASetupMadeTakesNothingFromTheOperator(t *testing.T) {
	for name, tc := range map[string]struct {
		meanwhile func(t *testing.T, m *consoleModel)
		view      viewKind
		release   string
	}{
		"another place": {func(_ *testing.T, m *consoleModel) { m.jumpTo(viewMorzer) }, viewMorzer, ""},
		"the commands": {func(t *testing.T, m *consoleModel) {
			send(m, tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl})
			require.Equal(t, sceneCommands, m.scene())
		}, viewSetup, ""},
		"a filter": {func(_ *testing.T, m *consoleModel) { send(m, esc); hit(m, "/", "k") }, viewSetup, ""},
		"other answers": {func(_ *testing.T, m *consoleModel) {
			m.toQuestion("release")
			typed(m, "2")
		}, viewSetup, "./bundle2"},
	} {
		for _, beside := range [][]string{{"wiki", "blog"}, nil} {
			t.Run(name+" beside "+strings.Join(beside, " and "), func(t *testing.T) {
				m := setupConsole(t, &fakeAct{review: ConsoleReview{Passed: true}}, &fakeSetup{}, nil, beside...)
				land(m, m.openSetup())
				send(m, enter)
				typed(m, "./bundle")
				send(m, enter)
				typed(m, "demo")
				for range 4 {
					send(m, enter)
				}
				send(m, right)
				send(m, enter)
				press(m, "y")
				// Read before the command, and landed before how it ended.
				m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries(append([]string{"other", "another"}, beside...)...), at: consoleClock})
				require.Equal(t, viewSetup, m.nav.view, "the command has not ended")
				require.Equal(t, "./bundle", m.settingUp.fields.release)
				m.Update(handedBackMsg{label: "set up demo"})
				// Its list is read late: what came first failed.
				m.Update(inventoryMsg{slot: m.inventory.slot, err: errors.New("busy"), at: consoleClock})
				m.Update(handedBackMsg{label: "restart wiki", err: assert.AnError})
				tc.meanwhile(t, m)
				acting, input, typing := m.acting, m.nav.input, m.typing()
				m.readInventory()
				m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries(append([]string{"demo"}, beside...)...), at: consoleClock})

				assert.Equal(t, tc.view, m.nav.view)
				assert.Empty(t, m.selected, "none is chosen for them")
				assert.Equal(t, typing, m.typing())
				assert.Same(t, acting, m.acting)
				assert.Equal(t, input, m.nav.input)
				assert.Equal(t, tc.release, m.settingUp.fields.release, "answers changed since are kept, those it was made of are not")
				assert.Contains(t, columnText(m, paneRail), "demo", "it is among the places")
				m.readInventory()
				m.Update(inventoryMsg{slot: m.inventory.slot, entries: entries(append([]string{"demo"}, beside...)...), at: consoleClock})
				assert.Equal(t, tc.view, m.nav.view, "nor at the next read")
			})
		}
	}
}

// What a new installation's answers name is what the setup made, listed before it, as
// one a first try left half made is, or among others that are new. Not listed, nothing
// else is opened for it, and the answers stay.
func TestASetupOpensTheInstallationItsAnswersName(t *testing.T) {
	made := func(before, after []string) *consoleModel {
		m := setupConsole(t, &fakeAct{review: ConsoleReview{Passed: true}}, &fakeSetup{}, nil, before...)
		land(m, m.openSetup())
		send(m, enter)
		typed(m, "./bundle")
		send(m, enter)
		typed(m, "demo")
		for range 4 {
			send(m, enter)
		}
		send(m, right)
		send(m, enter)
		press(m, "y")
		m.Update(handedBackMsg{label: "set up demo"})
		send(m, inventoryMsg{slot: m.inventory.slot, entries: entries(after...), at: consoleClock})
		return m
	}
	for name, before := range map[string][]string{"among new ones": {"wiki", "blog"}, "listed already": {"demo", "wiki", "blog"}} {
		t.Run(name, func(t *testing.T) {
			m := made(before, []string{"another", "blog", "demo", "wiki"})
			assert.Equal(t, "demo", m.selected)
			assert.Equal(t, viewOverview, m.nav.view)
			require.NotNil(t, m.acting, "with its commands")
			assert.Empty(t, m.settingUp.fields.product, "the setup starts over")
		})
	}
	m := made([]string{"wiki", "blog"}, []string{"another", "blog", "wiki"})
	assert.Empty(t, m.selected)
	assert.Equal(t, viewSetup, m.nav.view)
	assert.Nil(t, m.acting)
	assert.Equal(t, "demo", m.settingUp.fields.product)
}
