package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/test/fakes"
)

// An editor session is the one place in this program where a decrypted secret
// is written to a filesystem, so what these assert is mostly about what is
// *not* left behind.
//
// The editor is a shell script rather than a real editor. `sh -c '<script>'`
// receives the file path as $0, which is the standard way to script $EDITOR and
// what the RFC's test plan called for.

// editApp builds the smallest App an edit session needs.
func editApp(t *testing.T, seed map[string]string) (*App, *fakes.SecretStore, string) {
	t.Helper()

	root := t.TempDir()
	paths := domain.PathsUnder(root, "demo")

	store := fakes.NewSecretStore()
	store.Seed(seed)

	// A real state store over a temp directory. With no release installed
	// it reports exactly that, which is the branch these tests want: nothing
	// is running, so nothing is restarted.
	app := &App{
		Stream: ui.Streams{Out: os.Stderr, Err: os.Stderr},
		Deps: &ops.Deps{
			Paths:   paths,
			State:   state.New(paths),
			Secrets: store,
		},
	}
	return app, store, root
}

// The scripts edit with `sed -i.orig` and remove the copy, the one in-place
// spelling GNU and BSD sed both take, so they run on a Mac too.
//
// scriptedEditor returns an editor command that runs a shell script over the
// file it is handed.
func scriptedEditor(script string) []string {
	return []string{"sh", "-c", script}
}

func loaded(t *testing.T, store *fakes.SecretStore) map[string]string {
	t.Helper()
	set, err := store.Load(context.Background())
	require.NoError(t, err)

	out := map[string]string{}
	for _, name := range set.Names() {
		value, _ := set.Get(name)
		out[name] = value.Reveal()
	}
	return out
}

func TestSecretEditWritesOnlyWhatChanged(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{
		"db_password": "old-password",
		"session_key": "untouched-key",
	})

	// Change one value and leave the other exactly as it was.
	err := app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`sed -i.orig 's/old-password/new-password/' "$0" && rm -f "$0.orig"`))
	require.NoError(t, err)

	after := loaded(t, store)
	assert.Equal(t, "new-password", after["db_password"])
	assert.Equal(t, "untouched-key", after["session_key"],
		"a secret nobody edited must not be rewritten")
}

func TestSecretEditAddsAndRemoves(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{
		"keep":   "kept-value",
		"delete": "doomed-value",
	})

	err := app.editSecretsWith(context.Background(), nil, scriptedEditor(
		`grep -v '^delete:' "$0" > "$0.tmp" && printf 'added: brand-new\n' >> "$0.tmp" && mv "$0.tmp" "$0"`))
	require.NoError(t, err)

	after := loaded(t, store)
	assert.Equal(t, map[string]string{"keep": "kept-value", "added": "brand-new"}, after,
		"deleting a line removes the secret; adding one adds it")
}

func TestSecretEditLeavesNoPlaintextBehind(t *testing.T) {
	app, _, root := editApp(t, map[string]string{"db_password": "the-value-to-find"})

	// An editor that leaves a backup file beside the one it was given, the
	// way vim and emacs do. The session directory has to take those with it.
	err := app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`cp "$0" "$0~"; sed -i.orig 's/the-value-to-find/replaced/' "$0" && rm -f "$0.orig"`))
	require.NoError(t, err)

	editDir := domain.PathsUnder(root, "demo").EditDir()
	assertNoPlaintext(t, editDir, "the-value-to-find")
}

func TestSecretEditCleansUpAfterAFailedEditor(t *testing.T) {
	app, store, root := editApp(t, map[string]string{"db_password": "the-value-to-find"})

	// `:cq` in vim: the operator saying "forget it". The value is written to
	// the file before the editor runs, so the cleanup has to happen on this
	// path too -- and it is the path least likely to be exercised by hand.
	err := app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`sed -i.orig 's/the-value-to-find/changed/' "$0" && rm -f "$0.orig"; exit 1`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no secrets were changed")

	assert.Equal(t, "the-value-to-find", loaded(t, store)["db_password"],
		"an aborted edit must change nothing")

	editDir := domain.PathsUnder(root, "demo").EditDir()
	assertNoPlaintext(t, editDir, "the-value-to-find")
	assertNoPlaintext(t, editDir, "changed")
}

// assertNoPlaintext walks a directory asserting no file contains the value,
// and that no edit session was left behind at all.
func assertNoPlaintext(t *testing.T, dir, value string) {
	t.Helper()

	entries, err := os.ReadDir(dir)
	if os.IsNotExist(err) {
		return
	}
	require.NoError(t, err)

	for _, e := range entries {
		assert.False(t, strings.HasPrefix(e.Name(), ".edit-"),
			"the edit session directory %q survived", e.Name())

		data, readErr := os.ReadFile(filepath.Join(dir, e.Name()))
		if readErr != nil {
			continue
		}
		assert.NotContains(t, string(data), value,
			"%s still holds a plaintext secret", e.Name())
	}
}

func TestSecretEditRefusesAFileThatDoesNotParse(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"db_password": "original"})

	err := app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`printf 'this: is: not: yaml\n  - neither[ is\n' > "$0"`))
	require.Error(t, err)

	// The operator has just lost an edit. What they need to know next is
	// whether they also broke something, so the message says.
	assert.Contains(t, err.Error(), "nothing was changed")
	assert.Equal(t, "original", loaded(t, store)["db_password"])
}

func TestSecretEditRefusesAnEmptyValue(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"db_password": "original"})

	err := app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`printf 'db_password: ""\n' > "$0"`))
	require.Error(t, err)

	// An empty value is almost always a half-finished edit rather than an
	// intention, and the store refuses one anyway. Saying which line, and
	// that deleting removes, is more use than passing it through.
	assert.Contains(t, err.Error(), "left empty")
	assert.Contains(t, domain.AsError(err).Hint, "delete the line")
	assert.Equal(t, "original", loaded(t, store)["db_password"])
}

func TestSecretEditWithNoChangesTouchesNothing(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"db_password": "unchanged"})

	require.NoError(t, app.editSecretsWith(context.Background(), nil,
		scriptedEditor(`true`)))

	assert.Equal(t, "unchanged", loaded(t, store)["db_password"])
}

func TestSecretEditNamesOnlyWhatWasAskedFor(t *testing.T) {
	app, _, root := editApp(t, map[string]string{
		"db_password": "in-scope",
		"api_token":   "also-in-scope",
		"session_key": "out-of-scope",
	})

	// The file the editor opens is what a scoped session shows. A secret the
	// operator did not name should not be in front of them at all. Two
	// names, since one opens as its value alone.
	captured := filepath.Join(root, "captured.yaml")
	require.NoError(t, app.editSecretsWith(context.Background(),
		[]string{"db_password", "api_token"}, scriptedEditor(`cp "$0" `+captured)))

	data, err := os.ReadFile(captured)
	require.NoError(t, err)
	assert.Contains(t, string(data), "db_password")
	assert.Contains(t, string(data), "api_token")
	assert.NotContains(t, string(data), "out-of-scope")
}

func TestSecretEditRefusesAnUnknownName(t *testing.T) {
	app, _, _ := editApp(t, map[string]string{"db_password": "value"})

	err := app.editSecretsWith(context.Background(), []string{"nope"}, scriptedEditor(`true`))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not exist")
}

// A secret the release declares and nobody has set opens empty, so a multi-line
// value a release needs from the start can be written before the first apply.
// restartApp's release declares session_key and smtp_password, neither set.
func TestSecretEditOfOneCreatesADeclaredSecret(t *testing.T) {
	app, _ := restartApp(t)
	store, ok := app.Deps.Secrets.(*fakes.SecretStore)
	require.True(t, ok)
	seen := filepath.Join(t.TempDir(), "seen")

	err := app.editSecretsWith(context.Background(), []string{"session_key"},
		scriptedEditor(`cp "$0" `+seen+` && printf 'first line\nsecond line\n' > "$0"`))

	require.NoError(t, err)
	shown, err := os.ReadFile(seen)
	require.NoError(t, err)
	assert.Empty(t, shown, "a secret not set yet opened with something in it")
	assert.Equal(t, map[string]string{
		"db_password": "a-stored-password", "session_key": "first line\nsecond line",
	}, loaded(t, store))
}

func TestSecretEditOfOneLeftEmptyCreatesNothing(t *testing.T) {
	app, _ := restartApp(t)
	store, ok := app.Deps.Secrets.(*fakes.SecretStore)
	require.True(t, ok)

	// The newline an editor adds on save is all there is.
	err := app.editSecretsWith(context.Background(), []string{"session_key"},
		scriptedEditor(`printf '\n' > "$0"`))

	require.NoError(t, err, "leaving a new secret empty is no change, not a refusal")
	assert.Equal(t, map[string]string{"db_password": "a-stored-password"}, loaded(t, store))
}

// A name the release does not declare is a typo until shown otherwise, and the
// refusal names the route that takes a multi-line value anyway.
func TestSecretEditRefusesAnUndeclaredName(t *testing.T) {
	app, _ := restartApp(t)

	err := app.editSecretsWith(context.Background(), []string{"sesion_key"}, scriptedEditor(`true`))

	require.Error(t, err)
	de := domain.AsError(err)
	assert.Contains(t, de.Message, "no installed release declares it")
	assert.Contains(t, de.Hint, "morzer secret set sesion_key")
	assert.Contains(t, de.Hint, "piped")
}

// In the mapping a declared secret not set yet is an empty entry. Left empty it
// creates nothing, and it was never stored, so it is not a removal either.
func TestSecretEditOfSeveralShowsADeclaredSecretEmpty(t *testing.T) {
	app, _ := restartApp(t)
	store, ok := app.Deps.Secrets.(*fakes.SecretStore)
	require.True(t, ok)
	captured := filepath.Join(t.TempDir(), "captured.yaml")

	err := app.editSecretsWith(context.Background(), []string{"db_password", "smtp_password"},
		scriptedEditor(`cp "$0" `+captured))

	require.NoError(t, err)
	data, err := os.ReadFile(captured)
	require.NoError(t, err)
	assert.Contains(t, string(data), `smtp_password: ""`)
	assert.Equal(t, map[string]string{"db_password": "a-stored-password"}, loaded(t, store))

	err = app.editSecretsWith(context.Background(), []string{"db_password", "smtp_password"},
		scriptedEditor(`sed -i.orig 's/^smtp_password: ""$/smtp_password: relay-value/' "$0" && rm -f "$0.orig"`))

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"db_password": "a-stored-password", "smtp_password": "relay-value",
	}, loaded(t, store))
}

func TestEditorCommandPrefersVisual(t *testing.T) {
	t.Setenv("VISUAL", "code --wait")
	t.Setenv("EDITOR", "vi")

	got, err := editorCommand()
	require.NoError(t, err)

	// The order git, crontab and sudoedit use. An operator with both set
	// means the graphical one for an interactive session.
	assert.Equal(t, []string{"code", "--wait"}, got,
		"VISUAL wins, and a command with arguments is split")

	t.Setenv("VISUAL", "")
	got, err = editorCommand()
	require.NoError(t, err)
	assert.Equal(t, []string{"vi"}, got)
}

// One name opens its value alone, byte for byte (#301). A second line is a
// second line, where in YAML the obvious edit folded it into the first.
func TestSecretEditOfOneOpensItsValueAsText(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"vless_clients": "e353 laptop", "other": "untouched"})
	seen := filepath.Join(t.TempDir(), "seen")

	err := app.editSecretsWith(context.Background(), []string{"vless_clients"},
		scriptedEditor(`cp "$0" `+seen+` && printf '\n0b8f phone\n' >> "$0"`))

	require.NoError(t, err)
	shown, err := os.ReadFile(seen)
	require.NoError(t, err)
	assert.Equal(t, "e353 laptop", string(shown), "the editor was shown more than the value")
	after := loaded(t, store)
	assert.Equal(t, "e353 laptop\n0b8f phone", after["vless_clients"])
	assert.Equal(t, "untouched", after["other"])
}

// The newline most editors add on save is taken back off a value that had none,
// so saving a password unchanged leaves it unchanged.
func TestSecretEditOfOneIgnoresTheNewlineAnEditorAdds(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"db_password": "s3cret"})

	err := app.editSecretsWith(context.Background(), []string{"db_password"},
		scriptedEditor(`printf '\n' >> "$0"`))

	require.NoError(t, err)
	assert.Equal(t, "s3cret", loaded(t, store)["db_password"])
}

func TestSecretEditOfOneRefusesAnEmptyValue(t *testing.T) {
	app, store, _ := editApp(t, map[string]string{"db_password": "s3cret"})

	err := app.editSecretsWith(context.Background(), []string{"db_password"},
		scriptedEditor(`: > "$0"`))

	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "morzer secret remove db_password")
	assert.Equal(t, "s3cret", loaded(t, store)["db_password"])
}

// An edit session is refused before it decrypts anything while an account
// other than root could move RunDir aside, as a render is.
func TestSecretEditRefusesWhileSomeoneElseCanWriteWhereRunDirSits(t *testing.T) {
	app, _, root := editApp(t, map[string]string{"db_password": "the-value-to-find"})
	app.Deps.RunDirWriters = func(context.Context, string) ([]string, error) { return []string{"alice"}, nil }

	err := app.editSecretsWith(context.Background(), nil, scriptedEditor(`exit 0`))

	require.ErrorContains(t, err, "alice can write")
	assert.NoDirExists(t, domain.PathsUnder(root, "demo").EditDir())
}
