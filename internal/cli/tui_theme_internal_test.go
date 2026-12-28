package cli

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// The console's theme is kept in a file beside the installations'
// directories, which the inventory passes over: it lists directories only.
func TestTheConsoleThemeIsKeptBesideTheInstallations(t *testing.T) {
	root := t.TempDir()
	path := consoleThemeFile(root)
	assert.Equal(t, filepath.Join(root, "etc", "morzer-console.yaml"), path)
	assert.Equal(t, "/etc/morzer-console.yaml", consoleThemeFile(""))
	require.Error(t, domain.ValidateProductName(filepath.Base(path)), "no product's directory can be named so")

	th, err := loadConsoleTheme(path)
	require.NoError(t, err)
	assert.Empty(t, th, "none saved")

	require.NoError(t, saveConsoleTheme(path, theme.ThemeLight))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\n", string(data))
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o644), info.Mode().Perm(), "every user's console reads it")

	th, err = loadConsoleTheme(path)
	require.NoError(t, err)
	assert.Equal(t, theme.ThemeLight, th)

	inv, err := ops.DiscoverProducts(root)
	require.NoError(t, err)
	assert.Empty(t, inv.Products)
	assert.Empty(t, inv.Undecidable)
}

func TestASavedThemeThatIsNeitherIsSaid(t *testing.T) {
	path := consoleThemeFile(t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
	for content, want := range map[string]string{
		"theme: drak\n":  path + ` says theme "drak"; it takes dark or light`,
		"theme: [dark\n": path + " is not YAML",
	} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		th, err := loadConsoleTheme(path)
		assert.Empty(t, th, content)
		require.Error(t, err, content)
		assert.Equal(t, want, err.Error())
	}

	// system, which 0.29.0 and older kept, is no theme now, and nobody's mistake.
	for _, content := range []string{"# kept by the console\n", "theme: system\n"} {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o644))
		th, err := loadConsoleTheme(path)
		require.NoError(t, err, content)
		assert.Empty(t, th, content)
	}
}

func TestAThemeThisUserCannotWriteSaysSo(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes past the mode")
	}
	root := t.TempDir()
	etc := filepath.Join(root, "etc")
	require.NoError(t, os.Mkdir(etc, 0o555))
	t.Cleanup(func() { _ = os.Chmod(etc, 0o755) })

	path := consoleThemeFile(root)
	err := saveConsoleTheme(path, theme.ThemeDark)
	require.Error(t, err)
	assert.Equal(t, "this user cannot write "+path, err.Error())
}

// The detail's width is kept beside the theme, each written with the other as it is.
func TestTheDetailWidthIsKeptBesideTheTheme(t *testing.T) {
	path := consoleThemeFile(t.TempDir())
	w, err := loadDetailWidth(path)
	require.NoError(t, err)
	assert.Empty(t, w, "none saved")

	require.NoError(t, saveConsoleTheme(path, theme.ThemeLight))
	require.NoError(t, saveDetailWidth(path, tty.DetailNarrow))
	require.NoError(t, saveConsoleTheme(path, theme.ThemeDark))
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: dark\ndetail: narrow\n", string(data))
	w, err = loadDetailWidth(path)
	require.NoError(t, err)
	assert.Equal(t, tty.DetailNarrow, w)

	require.NoError(t, os.WriteFile(path, []byte("detail: huge\n"), 0o644))
	w, err = loadDetailWidth(path)
	assert.Empty(t, w)
	require.EqualError(t, err, path+` says detail "huge"; it takes narrow, normal or wide`)

	// One that is no name at all costs the settings beside it nothing.
	require.NoError(t, os.WriteFile(path, []byte("theme: light\ndetail: {wide: 60}\n"), 0o644))
	_, err = loadDetailWidth(path)
	require.ErrorContains(t, err, "it takes narrow, normal or wide")
	th, err := loadConsoleTheme(path)
	require.NoError(t, err)
	assert.Equal(t, theme.ThemeLight, th)
	require.NoError(t, saveDetailWidth(path, tty.DetailWide))
	data, err = os.ReadFile(path)
	require.NoError(t, err)
	assert.Equal(t, "theme: light\ndetail: wide\n", string(data))
}
