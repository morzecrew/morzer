package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ui/theme"
)

// consoleThemeFile is where the console's theme is kept: a file in the
// layout's etc, beside the installations' directories, so every console on
// the machine, or under one --root, reads the same one. Discovery lists
// directories only, and a name with a dot is no product's, so it is never
// taken for an installation nor stands in one's way.
func consoleThemeFile(root string) string {
	return filepath.Join(root, "/etc", "morzer-console.yaml")
}

// consoleSettings is what the file holds.
type consoleSettings struct {
	Theme string `yaml:"theme"`
}

// loadConsoleTheme is the theme kept at path: "" when none is, and when what is
// there is not a theme, which is said.
func loadConsoleTheme(path string) (theme.ConsoleTheme, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	var s consoleSettings
	if err := yaml.Unmarshal(data, &s); err != nil {
		return "", fmt.Errorf("%s is not YAML", path)
	}
	if s.Theme == "" || s.Theme == "system" {
		// 0.29.0 and older kept system, the terminal's own background, which is
		// no longer a theme: as good as none.
		return "", nil
	}
	t, ok := theme.ParseConsoleTheme(s.Theme)
	if !ok {
		return "", fmt.Errorf("%s says theme %q; it takes dark or light", path, s.Theme)
	}
	return t, nil
}

// saveConsoleTheme keeps t at path, readable by every user's console.
func saveConsoleTheme(path string, t theme.ConsoleTheme) error {
	err := atomicfs.WriteFile(path, []byte("theme: "+string(t)+"\n"), 0o644)
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("this user cannot write %s", path)
	}
	return err
}
