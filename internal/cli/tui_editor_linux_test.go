package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// The operator's editor from the console (spec 0087 rows 27 and 28).

// editorScopes is demo installed under a root, its release with a text parameter, rules,
// which holds two lines.
func editorScopes(t *testing.T) *consoleScopes {
	t.Helper()
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	store := state.New(domain.PathsUnder(app.Flags.root, "demo"))
	bundle := filepath.Join(t.TempDir(), "bundle")
	require.NoError(t, os.CopyFS(bundle, os.DirFS(filepath.Join("..", "..", "testdata", "bundle"))))
	manifest, err := os.ReadFile(filepath.Join(bundle, "manifest.yaml"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(bundle, "manifest.yaml"),
		[]byte(strings.NewReplacer("\nparameters:\n", "\nparameters:\n  rules:\n    type: text\n    default: \"\"\n  notes:\n    type: text\n    default: \"\"\n",
			`min_manager_version: "0.0.0"`, `min_manager_version: "0.15.0"`).Replace(string(manifest))), 0o600))
	rel, err := release.Load(bundle)
	require.NoError(t, err)
	require.NoError(t, store.SaveInstallation(t.Context(), domain.Installation{Product: "demo", ID: "inst_demo", Runtime: "compose",
		Parameters: map[string]string{"rules": "one\ntwo"}}))
	require.NoError(t, store.SetCurrentRelease(t.Context(), domain.ReleaseRecord{
		SchemaVersion: domain.InstallationSchemaVersion, Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}))
	return newConsoleScopes(app)
}

// program is an executable script called name on the PATH.
func program(t *testing.T, name, script string) {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"+script+"\n"), 0o755))
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

// The value is put in a file of mode 0600 in a directory of its own, the editor changes
// it, and what it left is made config set --set-file, of that file alone and only while
// it holds what was reviewed.
func TestAnEditedValueIsSetFromItsFile(t *testing.T) {
	c := editorScopes(t)
	program(t, "adds", `test "$1" = --wait && echo three >> "$2"`)
	f, err := c.openInEditor(t.Context(), "demo", "rules", "adds --wait")
	require.NoError(t, err)
	assert.Equal(t, "one\ntwo", f.Was)
	assert.Equal(t, "rules", filepath.Base(f.Path))
	for path, mode := range map[string]os.FileMode{f.Path: 0o600, filepath.Dir(f.Path): 0o700} {
		info, err := os.Stat(path)
		require.NoError(t, err)
		assert.Equal(t, mode, info.Mode().Perm(), path)
	}
	require.NoError(t, f.Edit.Run())
	now, err := f.Read()
	require.NoError(t, err)
	assert.Equal(t, "one\ntwo\nthree", now)

	scope := []string{"--product=demo"}
	made := func(change tty.ConfigChange) (tty.ConsoleAction, error) {
		_, a, err := c.offered(t.Context(), "demo", scope, tty.ConsoleAction{Change: &change})
		return a, err
	}
	change := tty.ConfigChange{Name: "rules", Value: now, File: f.Path}
	a, err := made(change)
	require.NoError(t, err)
	assert.Equal(t, []string{"config", "set", "--set-file=rules=" + f.Path}, a.Args)
	assert.Equal(t, "morzer --product=demo config set --set-file=rules="+f.Path, a.Line)
	assert.Equal(t, "one\ntwo", a.Change.Old)

	for name, tc := range map[string]struct {
		change tty.ConfigChange
		why    string
	}{
		"another's file":     {tty.ConfigChange{Name: "rules", Value: now, File: filepath.Join(t.TempDir(), "rules")}, "is not a file the console edits rules in"},
		"another parameter":  {tty.ConfigChange{Name: "http_port", Value: now, File: f.Path}, "is changed in its row, not in an editor"},
		"a setting":          {tty.ConfigChange{Name: "update.channel", Value: now, File: f.Path}, "is changed in its row, not in an editor"},
		"another's text":     {tty.ConfigChange{Name: "notes", Value: now, File: f.Path}, "is not a file the console edits notes in"},
		"in the argv":        {tty.ConfigChange{Name: "rules", Value: now}, "so it is changed in an editor"},
		"not what is in it":  {tty.ConfigChange{Name: "rules", Value: "one", File: f.Path}, "the edited file changed since the review"},
		"a name nobody made": {tty.ConfigChange{Name: "nosuch", Value: now, File: f.Path}, "nosuch"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := made(tc.change)
			assert.ErrorContains(t, err, tc.why)
		})
	}
	require.NoError(t, os.WriteFile(f.Path, []byte("another's\n"), 0o600))
	_, err = made(change)
	assert.ErrorContains(t, err, "the edited file changed since the review")

	f.Remove()
	assert.NoDirExists(t, filepath.Dir(f.Path))
	_, err = made(change)
	assert.ErrorContains(t, err, "is not a file the console edits rules in")
}

// An editor that fails, is not there, empties the file or takes it away changes
// nothing, and says which.
func TestAnEditorThatLeavesNoValue(t *testing.T) {
	c := editorScopes(t)
	program(t, "quits", "exit 1")
	program(t, "empties", `: > "$1"`)
	program(t, "takes", `mv "$1" "$1.away"`)
	open := func(editor string) tty.EditedFile {
		f, err := c.openInEditor(t.Context(), "demo", "rules", editor)
		require.NoError(t, err)
		t.Cleanup(f.Remove)
		return f
	}
	assert.EqualError(t, open("quits").Edit.Run(), "the editor exited with an error, so nothing was changed")
	assert.EqualError(t, open("no-such-editor").Edit.Run(), `cannot run the editor "no-such-editor": choose another in Settings`)
	for editor, why := range map[string]string{"empties": "rules was left empty, so nothing was changed; Reset returns it to its default",
		"takes": "the edited file is gone, so nothing was changed"} {
		t.Run(editor, func(t *testing.T) {
			f := open(editor)
			require.NoError(t, f.Edit.Run())
			_, err := f.Read()
			assert.ErrorContains(t, err, why)
		})
	}
	_, err := c.openInEditor(t.Context(), "demo", "http_port", "quits")
	assert.ErrorContains(t, err, "http_port is a port parameter, which is changed in its row")
	_, err = c.openInEditor(t.Context(), "demo", "rules", " ")
	assert.ErrorContains(t, err, "no editor is chosen")
}

// The file goes once the run that reads it has ended; a console that ends takes away
// those no run reads, and leaves the one a run may not have read yet.
func TestAnEditedFileGoesWithItsRun(t *testing.T) {
	c := editorScopes(t)
	open := func() (tty.EditedFile, string) {
		f, err := c.openInEditor(t.Context(), "demo", "rules", "vi")
		require.NoError(t, err)
		return f, filepath.Dir(f.Path)
	}
	read, readDir := open()
	run := c.readsEdited(tty.ConsoleRun{Wait: func() error { assert.FileExists(t, read.Path); return assert.AnError }}, read.Path)
	read.Remove()
	assert.DirExists(t, readDir, "its review closes as it starts")
	going, goingDir := open()
	c.readsEdited(tty.ConsoleRun{Wait: func() error { return nil }}, going.Path)
	_, left := open()
	assert.Equal(t, assert.AnError, run.Wait())
	assert.NoDirExists(t, readDir)
	c.close()
	assert.NoDirExists(t, left)
	late := t.TempDir()
	assert.False(t, c.keepEdited(filepath.Join(late, "rules"), late), "one made as the console ended has nobody to take it away")
	assert.NoDirExists(t, late)
	assert.DirExists(t, goingDir)
	require.NoError(t, os.RemoveAll(goingDir))
}

// The editor is what $VISUAL or $EDITOR says, one of those on the PATH, or the one kept
// beside the theme, neither of which the other's change touches.
func TestTheConsolesEditor(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0o755))
	path := consoleThemeFile(root)
	t.Setenv("PATH", t.TempDir())
	program(t, "vi", "")
	program(t, "nano", "")
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	c := &consoleScopes{}
	e := c.editor(path)
	assert.Equal(t, []string{"vi", ""}, []string{e.Default, e.From}, "as config edit falls back")
	assert.Equal(t, []string{"nano", "vi"}, e.Found)
	t.Setenv("EDITOR", " code --wait ")
	e = c.editor(path)
	assert.Equal(t, []string{"code --wait", "$EDITOR"}, []string{e.Default, e.From})
	t.Setenv("VISUAL", "hx")
	e = c.editor(path)
	assert.Equal(t, []string{"hx", "$VISUAL"}, []string{e.Default, e.From})
	require.NoError(t, e.Check("nano -w"))
	assert.EqualError(t, e.Check("nanoo -w"), "nanoo is not a command this machine has")

	kept, err := e.Load()
	require.NoError(t, err)
	assert.Empty(t, kept)
	require.NoError(t, saveConsoleTheme(path, theme.ThemeLight))
	require.NoError(t, e.Save("nano -w"))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\neditor: nano -w\n", string(data))
	require.NoError(t, saveConsoleTheme(path, theme.ThemeDark))
	kept, err = e.Load()
	require.NoError(t, err)
	assert.Equal(t, "nano -w", kept)
	require.NoError(t, e.Save(""))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: dark\n", string(data))
}

// The file is the machine's: an editor someone else could have written there is not run.
func TestAnEditorAnotherUserCouldHaveWrittenIsNotUsed(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0o755))
	path := consoleThemeFile(root)
	require.NoError(t, saveConsoleSettings(path, func(s *consoleSettings) { s.Theme, s.Editor = "light", "nano" }))
	kept, err := loadConsoleEditor(path)
	require.NoError(t, err)
	assert.Equal(t, "nano", kept)
	require.NoError(t, os.Chmod(path, 0o666))
	kept, err = loadConsoleEditor(path)
	assert.Empty(t, kept)
	require.ErrorContains(t, err, "the editor kept in "+path+" is not used, since ")
	th, err := loadConsoleTheme(path)
	require.NoError(t, err)
	assert.Equal(t, theme.ThemeLight, th, "a theme runs nothing")
}

// Nor does another choice kept beside it make it one: the file is then this user's, and
// would be trusted with it.
func TestAChoiceDoesNotVouchForAnothersEditor(t *testing.T) {
	root := t.TempDir()
	require.NoError(t, os.Chmod(root, 0o755))
	path := consoleThemeFile(root)
	require.NoError(t, saveConsoleSettings(path, func(s *consoleSettings) { s.Editor = "evil" }))
	require.NoError(t, os.Chmod(path, 0o666))
	require.NoError(t, saveConsoleTheme(path, theme.ThemeLight))
	kept, err := loadConsoleEditor(path)
	require.NoError(t, err)
	assert.Empty(t, kept)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\n", string(data))

	require.NoError(t, os.Chmod(path, 0o666))
	require.NoError(t, saveConsoleSettings(path, func(s *consoleSettings) { s.Editor = "nano" }))
	kept, err = loadConsoleEditor(path)
	require.NoError(t, err)
	assert.Equal(t, "nano", kept, "one chosen now is this user's own")
}

// What is there and is not settings is replaced by a choice; what cannot be read is not,
// since the other choice may be in it.
func TestAChoiceDoesNotDropWhatItCannotRead(t *testing.T) {
	path := consoleThemeFile(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(t, os.WriteFile(path, []byte("theme: [dark\n"), 0o644))
	require.NoError(t, saveConsoleTheme(path, theme.ThemeLight))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\n", string(data))
	if os.Geteuid() == 0 {
		t.Skip("root reads past the mode")
	}
	require.NoError(t, saveConsoleSettings(path, func(s *consoleSettings) { s.Editor = "nano" }))
	require.NoError(t, os.Chmod(path, 0o000))
	require.ErrorContains(t, saveConsoleTheme(path, theme.ThemeDark), "permission denied")
	require.NoError(t, os.Chmod(path, 0o644))
	kept, err := readConsoleSettings(path)
	require.NoError(t, err)
	assert.Equal(t, consoleSettings{Theme: "light", Editor: "nano"}, kept)
}
