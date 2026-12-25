package tty

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// The editor, the switches and the old releases (spec 0087 rows 27 to 31).

// edits is an editor that leaves saves in the file it is given.
type edits struct {
	was, saves string
	err        error
	opened     []string
	removed    int
}

func (e *edits) editor() ConsoleEditor {
	return ConsoleEditor{Default: "vi", Found: []string{"nano"},
		Open: func(_ context.Context, product, name, editor string) (EditedFile, error) {
			e.opened = append(e.opened, product+" "+name+" "+editor)
			return EditedFile{Path: "/tmp/edit/" + name, Was: e.was, Read: func() (string, error) { return e.saves, e.err },
				Remove: func() { e.removed++ }}, nil
		}}
}

// editing opens the editor on routing_rules, and gives the message its file came with.
func (e *edits) editing(t *testing.T) (*consoleModel, openedMsg) {
	t.Helper()
	m := goldenConfig(t)
	m.act = changing(t)
	m.Update(tea.WindowSizeMsg{Width: 170, Height: 40})
	m.startEditor(e.editor())
	m.goRow(int(viewConfig), "routing_rules")
	e.was = "# home\ndirect"
	require.Equal(t, "Edit in vi  e", buttonsOf(m)[0])
	cmd := m.key("e")
	require.NotNil(t, cmd)
	assert.Nil(t, m.key("e"), "one at a time")
	opened, ok := cmd().(openedMsg)
	require.True(t, ok)
	_, cmd = m.Update(opened)
	require.NotNil(t, cmd, "the editor is given the terminal")
	assert.True(t, m.handing.Load())
	return m, opened
}

// pressOn presses the button that says label, and lands what it asked for.
func pressOn(t *testing.T, m *consoleModel, label string) {
	t.Helper()
	for _, b := range m.buttons() {
		if b.label == label {
			land(m, b.press())
			return
		}
	}
	require.Fail(t, "no such button", "%s: %v", label, buttonsOf(m))
}

// Row 27: what the editor saved is reviewed as config set of the file, and nothing
// before that is; cancelled, the file goes.
func TestWhatAnEditorSavedIsReviewed(t *testing.T) {
	e := &edits{saves: "# home\nproxy"}
	m, opened := e.editing(t)
	assert.Equal(t, []string{"demo routing_rules vi"}, e.opened)
	asked := reviewedChanges(m)
	send(m, opened.closed(nil))
	assert.False(t, m.handing.Load())
	assert.Equal(t, []ConfigChange{{Name: "routing_rules", Value: "# home\nproxy", Old: "# home\ndirect", File: "/tmp/edit/routing_rules",
		Type: domain.ParamText, Services: []string{"web"}}}, *asked)
	require.Equal(t, sceneReview, m.scene())
	assert.Contains(t, previewText(m), "edit it again what it was is not kept")
	assert.Zero(t, e.removed, "its dry run and its run read it")
	press(m, "esc")
	assert.Equal(t, 1, e.removed)
	assert.Equal(t, sceneNone, m.scene())
	assert.Equal(t, viewConfig, m.nav.view)

	m, opened = e.editing(t)
	send(m, opened.closed(nil))
	land(m, m.key("y"))
	require.NotNil(t, m.run)
	assert.Equal(t, 1, e.removed, "what runs reads it, and the CLI removes it at its end")
}

// Unchanged, failed or gone, nothing is reviewed, which is said, and the file goes.
func TestAnEditorThatChangedNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		e      edits
		failed error
		says   string
		ok     bool
	}{
		"unchanged": {edits{saves: "# home\ndirect"}, nil, "routing_rules is as it was: nothing was changed", true},
		"emptied":   {edits{err: errors.New("it was left empty, so nothing was changed")}, nil, "it was left empty", false},
		"failed":    {edits{saves: "other"}, errors.New("the editor exited with an error, so nothing was changed"), "exited with an error", false},
	} {
		t.Run(name, func(t *testing.T) {
			m, opened := tc.e.editing(t)
			asked := reviewedChanges(m)
			send(m, opened.closed(tc.failed))
			assert.Empty(t, *asked)
			assert.Nil(t, m.acting)
			assert.Equal(t, 1, tc.e.removed)
			assert.Contains(t, m.outcome, tc.says)
			assert.Equal(t, tc.ok, m.outcomeOK)
			assert.Contains(t, shown(m), tc.says)
			assert.NotNil(t, m.key("e"), "it is opened again")
		})
	}
	m, opened := (&edits{}).editing(t)
	root, end := context.WithCancel(t.Context())
	m.root = root
	end()
	m.Update(opened.closed(nil))
	assert.True(t, m.signalled.Load(), "a console told to end while its editor ran ends")

	m, _ = (&edits{}).editing(t)
	m.Update(openedMsg{err: errors.New("cannot write rules to edit")})
	assert.Contains(t, m.outcome, "cannot write rules")
	assert.NotNil(t, m.key("e"))
}

// A run that goes holds the editor's button, and a console with none to open says where
// one is chosen.
func TestWhereAnEditorIsNotOpened(t *testing.T) {
	m, _ := runningConsole(t, backupPlan)
	m.startEditor((&edits{}).editor())
	m.jumpTo(viewConfig)
	answer(m, panelConfig, ConsoleConfig{Parameters: ops.ConfigReport{Parameters: []ops.ConfigEntry{{Name: "rules", Type: domain.ParamText}}}}, nil)
	m.goRow(int(viewConfig), "rules")
	require.Equal(t, "Edit in vi  e", buttonsOf(m)[0])
	assert.Nil(t, m.key("e"))
	assert.Contains(t, m.outcome, oneAtATime)

	answer(m, panelConfig, settingsOf(ops.SettingEntry{Name: "sync.authority", Type: domain.ParamText}), nil)
	m.goRow(int(viewConfig), "sync.authority")
	assert.Equal(t, []string{"Copy name  y"}, buttonsOf(m), "a parameter alone")

	m = goldenConfig(t)
	m.act = changing(t)
	m.startEditor(ConsoleEditor{Open: (&edits{}).editor().Open})
	m.goRow(int(viewConfig), "routing_rules")
	require.Equal(t, "Choose an editor  e", buttonsOf(m)[0])
	press(m, "e")
	assert.Equal(t, viewMorzer, m.nav.view)
	assert.Equal(t, sceneValue, m.scene())
	assert.True(t, m.typing(), "none found: its command is typed")
	press(m, "esc")
	assert.Regexp(t, `Editor +— +none found`, tableLine(t, m, "Editor"))
	assert.Contains(t, previewText(m), "Now none")
}

// Row 28: the editor is one of those there are, or one typed, kept beside the theme.
func TestTheEditorIsChosenInItsRow(t *testing.T) {
	m := goldenEditor(t, "")
	var saved []string
	m.editor.Save = func(e string) error { saved = append(saved, e); return nil }
	m.editor.Check = func(e string) error {
		if e == "nanoo" {
			return errors.New("nanoo is not a command this machine has")
		}
		return nil
	}
	assert.Regexp(t, `Editor +vim +from \$EDITOR`, tableLine(t, m, "Editor"))
	assert.Equal(t, []string{"Change  e"}, buttonsOf(m))
	assert.Contains(t, stripped(m.hints()), "enter change it")
	press(m, "enter")
	assert.Equal(t, []string{"nano", "vim, in use", "Other"}, buttonsOf(m), "as a value of Config's opens")
	assert.Equal(t, "nano enter", litOff(m)[0].text)
	land(m, m.key("enter"))
	assert.Equal(t, []string{"nano"}, saved)
	assert.Equal(t, sceneNone, m.scene())
	assert.Regexp(t, `Editor +nano +set here`, tableLine(t, m, "Editor"))
	assert.Equal(t, "editor: nano, kept for the next run", m.outcome)

	press(m, "e")
	assert.Equal(t, []string{"nano, in use", "vim", "Other"}, buttonsOf(m))
	presses(m, "right", "enter")
	require.True(t, m.typing(), "Other is typed")
	assert.Contains(t, rowWords(m), "[nano ]", "over the one in use")
	assert.Contains(t, rowWords(m), "a command, as code --wait")
	for range 4 {
		send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	send(m, enter)
	assert.Contains(t, rowWords(m), "✗ type its command first")
	typed(m, "nanoo")
	send(m, enter)
	assert.Contains(t, rowWords(m), "✗ nanoo is not a command this machine has")
	for range 5 {
		send(m, tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	typed(m, " code  --wait")
	send(m, enter)
	assert.Equal(t, []string{"nano", "code --wait"}, saved)
	assert.Equal(t, "code", m.editorName(), "as the button of a value of many lines says it")
	assert.Equal(t, []string{"Change  e", "Reset to $EDITOR  x"}, buttonsOf(m))
	press(m, "e")
	assert.Equal(t, []string{"code --wait, in use", "nano", "vim", "Other"}, buttonsOf(m), "one that is none of them is there too")
	press(m, "esc")
	land(m, m.key("x"))
	assert.Equal(t, []string{"nano", "code --wait", ""}, saved)
	assert.Regexp(t, `Editor +vim +from \$EDITOR`, tableLine(t, m, "Editor"))
}

// The one $EDITOR names is there to go back to, whichever it is, and with one editor in
// use the light is on Other.
func TestTheDefaultEditorIsAlwaysThere(t *testing.T) {
	m := goldenEditor(t, "nano")
	m.editor.Default = "/opt/acme/bin/ed -s"
	press(m, "e")
	assert.Equal(t, []string{"/opt/acme/bin/ed -s", "nano, in use", "vim", "Other"}, buttonsOf(m))
	assert.Contains(t, litOff(m)[0].text, "/opt/acme/bin/ed -s")
	press(m, "enter")
	assert.Equal(t, "ed", m.editorName())
	m.editor.kept, m.editor.Default, m.editor.Found = "", "vi", []string{"vi"}
	press(m, "e")
	assert.Equal(t, []string{"vi, in use", "Other"}, buttonsOf(m))
	assert.Equal(t, "Other enter", litOff(m)[0].text)
}

// What came of keeping a choice is not said over what was done since.
func TestALateSaveOfTheEditorSaysNothing(t *testing.T) {
	m := goldenEditor(t, "")
	m.editor.Save = func(string) error { return nil }
	save := m.useEditor("nano")
	m.outcome = "copied nano"
	m.Update(save())
	assert.Equal(t, "copied nano", m.outcome)
}

// Not kept, the choice holds for this session, and what is kept and not used is said.
func TestAnEditorThatIsNotKept(t *testing.T) {
	m := goldenEditor(t, "nano")
	assert.Regexp(t, `Editor +nano +set here`, tableLine(t, m, "Editor"))
	m.editor.Save = func(string) error { return errors.New("this user cannot write it") }
	land(m, m.key("x"))
	assert.Equal(t, "editor: vim for this session only: this user cannot write it", m.outcome)
	assert.False(t, m.outcomeOK)
	m.editor.Save = nil
	press(m, "e")
	press(m, "enter")
	assert.Equal(t, "editor: nano for this session only", m.outcome)

	m = goldenEditor(t, "")
	m.startEditor(ConsoleEditor{Default: "vim", Open: m.editor.Open,
		Load: func() (string, error) {
			return "", errors.New("the editor kept there is not used, since bob can replace it")
		}})
	assert.Regexp(t, `!  Editor +vim +default`, tableLine(t, m, "Editor"))
	assert.Contains(t, previewText(m), "The editor kept there is not used, since bob can replace it")
}

// A console that ends before a choice was kept keeps the last of them, once.
func TestTheLastEditorChosenIsKept(t *testing.T) {
	m := goldenEditor(t, "")
	var saved []string
	m.editor.Save = func(e string) error { saved = append(saved, e); return nil }
	first, second := m.useEditor("nano"), m.useEditor("hx")
	m.flushChoices()
	assert.Equal(t, []string{"hx"}, saved)
	assert.Nil(t, first())
	assert.Nil(t, second())
	m.flushChoices()
	assert.Equal(t, []string{"hx"}, saved)
}

// Row 29: the check is turned on for the installation its row names, and off for each
// that has it on, by a review; who has it on is read again once it ran.
func TestAutomaticChecksAreSwitched(t *testing.T) {
	c := &fakeManager{newer: "0.27.0"}
	m := managerConsole(t, nil, c)
	m.act = changing(t)
	asked := reviewedChanges(m)
	m.jumpTo(viewMorzer)
	m.goRow(int(viewMorzer), checksKey)
	assert.Equal(t, []string{"Turn on", "Check for updates  c"}, buttonsOf(m))
	pressOn(t, m, "Turn on")
	assert.Equal(t, []ConfigChange{{Name: "manager.check", Value: "true", Old: "false", Type: domain.ParamBool}}, *asked)
	require.Equal(t, sceneReview, m.scene())
	assert.Equal(t, "alpha", m.acting.product)
	assert.Contains(t, columnText(m, panePreview), "Change manager.check in alpha")
	land(m, m.key("y"))
	require.NotNil(t, m.run)
	c.consent = true
	n := len(c.asked)
	land(m, ended(t, m, `{"ok":true}`, nil))
	assert.Equal(t, []bool{false}, c.asked[n:], "as when the console opens")
	press(m, "esc")
	assert.Equal(t, viewMorzer, m.nav.view)
	assert.Equal(t, []string{"Turn off", "Check for updates  c"}, buttonsOf(m))
	assert.Regexp(t, `Automatic checks +on +for beta`, tableLine(t, m, "Automatic checks"))
	assert.Contains(t, managerNote(t, m), "0.27.0 is out", "turned on, it checked")

	// One that failed may have saved it before it did: who has it on is read then too.
	pressOn(t, m, "Turn off")
	land(m, m.key("y"))
	n = len(c.asked)
	land(m, ended(t, m, `{"ok":false,"error":{"message":"the units were not written"}}`, errors.New("exit status 1")))
	assert.Len(t, c.asked, n+1)
	press(m, "esc")

	m.manager.asked.AskedBy = []string{"alpha", "beta"}
	m.goRow(int(viewMorzer), checksKey)
	assert.Equal(t, []string{"Turn off for alpha", "Turn off for beta", "Check for updates  c"}, buttonsOf(m))
	pressOn(t, m, "Turn off for beta")
	assert.Equal(t, ConfigChange{Name: "manager.check", Value: "false", Old: "true", Type: domain.ParamBool}, (*asked)[len(*asked)-1])
	assert.Equal(t, "beta", m.acting.product)
}

// Changed while a check is going, who has it on is read once that has answered.
func TestTheConsentIsReadAfterTheCheckThatGoes(t *testing.T) {
	c := &fakeManager{}
	m := managerConsole(t, nil, c)
	going := m.checkManager(false)
	require.NotNil(t, going)
	assert.Nil(t, m.rereadConsent())
	_, again := m.Update(going())
	require.NotNil(t, again, "asked again")
	_, more := m.Update(again())
	assert.Nil(t, more, "once")
}

// Row 30: sync is turned on and off by a review, and what it lacks is said, with the
// target to type and the authority's command to copy.
func TestSyncIsSwitchedOrSaysWhatIsMissing(t *testing.T) {
	m := goldenSync(t, ops.SyncStatusReport{Target: "s3://acme", AuthorityKeyID: "A1"})
	asked := reviewedChanges(m)
	assert.Equal(t, []string{"Turn on", "Open config"}, buttonsOf(m))
	pressOn(t, m, "Turn on")
	press(m, "esc")
	answer(m, panelSync, ops.SyncStatusReport{Enabled: true}, nil)
	assert.Equal(t, []string{"Turn off", "Open config"}, buttonsOf(m), "on, it lacks nothing that is not said")
	pressOn(t, m, "Turn off")
	assert.Equal(t, []ConfigChange{{Name: "sync.enabled", Value: "true", Old: "false", Type: domain.ParamBool},
		{Name: "sync.enabled", Value: "false", Old: "true", Type: domain.ParamBool}}, *asked)

	for name, tc := range map[string]struct {
		r       ops.SyncStatusReport
		says    string
		buttons []string
	}{
		"both":          {ops.SyncStatusReport{}, "It needs a target and an authority before it can be on. Target ✗ where the documents are", []string{"Set target  e", "Copy command  y"}},
		"the target":    {ops.SyncStatusReport{AuthorityKeyID: "A1"}, "It needs a target before it can be on. Target ✗", []string{"Set target  e"}},
		"the authority": {ops.SyncStatusReport{Target: "s3://acme"}, "It needs an authority before it can be on. Target s3://acme Authority ✗", []string{"Copy command  y"}},
	} {
		t.Run(name, func(t *testing.T) {
			m := goldenSync(t, tc.r)
			assert.Contains(t, previewText(m), tc.says)
			assert.Equal(t, tc.buttons, buttonsOf(m))
			assert.Contains(t, m.shownReads(), panelConfig, "the authority's command is made of what it reads")
		})
	}
	m = goldenSync(t, ops.SyncStatusReport{Target: "s3://acme"})
	assert.Contains(t, previewText(m), "never here: they decide who controls this machine. $ sudo morzer --product=demo config set sync.authority=<keys>")
	assert.Equal(t, tea.SetClipboard("sudo morzer --product=demo config set sync.authority=<keys>")(), m.key("y")())

	m = goldenSync(t, ops.SyncStatusReport{})
	press(m, "e")
	assert.Equal(t, viewConfig, m.nav.view)
	require.Equal(t, sceneValue, m.scene(), "to be typed in its row")
	assert.Equal(t, "sync.target", m.nav.edit.key)

	m = goldenSync(t, ops.SyncStatusReport{Target: "s3://acme", AuthorityKeyID: "A1"})
	m.act = ConsoleAct{}
	assert.Equal(t, []string{"Open config"}, buttonsOf(m), "a console that only observes")
}

// Row 31: a release past what is kept is old; x reviews the removal from any row, first
// on an old one.
func TestOldReleasesAreRemovedByAReview(t *testing.T) {
	m := goldenOld(t)
	assert.Equal(t, []string{"Remove 2 old releases  x", "Roll back to 0.9.0  u", "Check for updates  c", "Copy version  y"}, buttonsOf(m))
	assert.Contains(t, previewText(m), "old: nothing needs it")
	assert.Contains(t, previewText(m), "Kept 1.3.0, 1.2.0, 1.1.0 ready, runs now, before it And 1 more retention.releases Old 0.9.0, 0.8.1")
	m.goRow(int(viewReleases), "demo/1.0.0")
	assert.Equal(t, []string{"Roll back to 1.0.0  u", "Check for updates  c", "Remove 2 old releases  x", "Copy version  y"}, buttonsOf(m))
	assert.NotContains(t, previewText(m), "nothing needs it")
	assert.Regexp(t, `1\.0\.0 +kept`, tableLine(t, m, "1.0.0"))
	assert.Regexp(t, `0\.8\.1 +old`, tableLine(t, m, "0.8.1"))

	drain(m, m.key("x"))
	require.Equal(t, sceneReview, m.scene())
	assert.Regexp(t, `Remove 2 old releases\s+0\.9\.0 and 0\.8\.1`, columnText(m, panePreview))
	assert.Contains(t, previewText(m), "Down nothing Images 3 removed too no other release uses them 1 kept a container uses it Undo none")
	assert.Regexp(t, `(?s)The plan.*Removes.*0\.9\.0 +old.*0\.8\.1 +old.*Keeps.*1\.3\.0 +ready.*1\.2\.0 +runs now.*1\.1\.0 +before it.*1\.0\.0 +retention\.releases keeps 1 more`,
		columnText(m, paneTable))
	assert.Equal(t, []string{"Remove now  enter", "Cancel  esc", "Show dry run  s", "Copy command  c"}, buttonsOf(m))
	landRun(m, m.key("y"))
	require.NotNil(t, m.run)
	assert.Equal(t, "Removal", m.runName())
	assert.Contains(t, columnText(m, paneTable), "Removing old releases")
	ended(t, m, `{"ok":true,"data":{"removed":["0.9.0","0.8.1"],"retained":1,"images":{"removed":["a"],"kept":[{"ref":"b","why":"a container uses it"}],"skipped":""}}}`, nil)
	assert.Contains(t, columnText(m, paneTable), "✓ Removed old releases in")
	require.NotNil(t, m.run, "it kept an image, which its place says")
	m.openRun()
	assert.Contains(t, columnText(m, panePreview), "Removed old releases")
	assert.Contains(t, previewText(m), "Removed 0.9.0 and 0.8.1, and 1 image")
	assert.Contains(t, previewText(m), "kept b: a container uses it")
	answer(m, panelStatus, demoStatus(), nil)
	assert.NotContains(t, buttonsOf(m), "Roll back to 1.1.0  z", "which would undo nothing of it")
	assert.NotContains(t, previewText(m), "Undo")

	m = goldenDemo(t)
	press(m, "3")
	assert.NotContains(t, buttonsOf(m), "Remove", "none is old")
	assert.Empty(t, m.pruneButton())
}

// What a prune does to the images is said as its dry run has it.
func TestAPrunesImages(t *testing.T) {
	m := goldenOld(t)
	for says, images := range map[string]ops.ImagesPrune{
		"Images 1 removed too no other release uses them 2 kept a container uses it 1 kept it pins no digest Undo": {Removed: []string{"r"},
			Kept: []ops.KeptImage{{Ref: "a", Why: "a container uses it"}, {Ref: "b", Why: "it pins no digest"}, {Ref: "c", Why: "a container uses it"}}},
		"Images none removed: cannot read the manifest of /opt/x": {Skipped: "cannot read the manifest of /opt/x"},
		"Down nothing Images 1 kept a container uses it":          {Kept: []ops.KeptImage{{Ref: "a", Why: "a container uses it"}}},
		"Down nothing Undo none":                                  {},
	} {
		t.Run(says, func(t *testing.T) {
			var out string
			for _, l := range m.pruneFacts(ops.PruneResult{Images: images}) {
				out += stripped(l) + " "
			}
			assert.Contains(t, strings.Join(strings.Fields(out), " "), says)
		})
	}
	r := &running{}
	r.pruned([]byte(`{"removed":[],"images":{"skipped":"the runtime is not there"}}`))
	assert.Equal(t, "nothing was old", r.found)
	assert.Equal(t, []string{"no image was removed: the runtime is not there"}, r.warned)
	assert.Equal(t, "a, b and c", inWords([]string{"a", "b", "c"}))
}

// Reviewed from the commands, with Releases never shown, what is kept is there too: it
// is what was read to offer the removal.
func TestARemovalSaysWhatItKeepsFromAnywhere(t *testing.T) {
	m := goldenOld(t)
	press(m, "1")
	delete(m.panels, panelKey{"", panelAllReleases})
	drain(m, m.reviewOf("demo", "remove", isPrune))
	require.Equal(t, sceneReview, m.scene())
	assert.Regexp(t, `(?s)Keeps.*1\.3\.0 +ready.*1\.0\.0 +retention`, columnText(m, paneTable))
}

// The commands offer it once, after the check.
func TestTheCommandsOfferTheRemoval(t *testing.T) {
	m := goldenOld(t)
	prune := m.act.Offer
	m.act.Offer = func(ctx context.Context, product string) ([]ConsoleAction, error) {
		acts, err := prune(ctx, product)
		return append(acts, demoAct("check for updates", "update", "--check"), demoAct("restart web", "restart", "--", "web")), err
	}
	drain(m, m.key("ctrl+p"))
	var names []string
	for _, r := range m.paletteShown() {
		names = append(names, r.name)
	}
	assert.Equal(t, 1, slices.Index(names, "Remove 2 old releases")-slices.Index(names, "Check for updates"), "%v", names)
	assert.Contains(t, columnText(m, paneTable), "Remove 2 old releases")
}

// How a change is undone is said of what the value was.
func TestHowAChangeIsUndone(t *testing.T) {
	m := goldenConfig(t)
	m.act = changing(t)
	for name, tc := range map[string]struct {
		was  string
		set  bool
		says string
	}{
		"not set":       {"", false, "Undo unset it"},
		"set to none":   {"", true, "Undo set it back to an empty value"},
		"a value":       {"b", true, "Undo set it back to b"},
		"a default":     {"b", false, "Undo set it back to b"},
		"of many lines": {"a\nb", true, "Undo edit it again what it was is not kept"},
	} {
		t.Run(name, func(t *testing.T) {
			land(m, m.reviewChange("demo", ConfigChange{Name: "motto", Value: "c", Old: tc.was, WasSet: tc.set, Type: domain.ParamString}))
			require.Equal(t, sceneReview, m.scene())
			assert.Contains(t, previewText(m), tc.says)
			press(m, "esc")
		})
	}
}
