package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// consoleThemeFile is where the console's theme, its detail's width and its editor are kept: a file in the
// layout's etc, beside the installations' directories, so every console on
// the machine, or under one --root, reads the same one. Discovery lists
// directories only, and a name with a dot is no product's, so it is never
// taken for an installation nor stands in one's way.
func consoleThemeFile(root string) string {
	return filepath.Join(root, "/etc", "morzer-console.yaml")
}

// consoleSettings is what the file holds.
type consoleSettings struct {
	Theme string `yaml:"theme,omitempty"`
	// Detail is a width by name; whatever else is there costs the rest nothing.
	Detail any    `yaml:"detail,omitempty"`
	Editor string `yaml:"editor,omitempty"`
}

// readConsoleSettings is what is kept at path, nothing where no file is.
func readConsoleSettings(path string) (consoleSettings, error) {
	var s consoleSettings
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := yaml.Unmarshal(data, &s); err != nil {
		return consoleSettings{}, notSettingsError(path + " is not YAML")
	}
	return s, nil
}

// notSettingsError is a file that holds no settings, whatever it holds.
type notSettingsError string

func (e notSettingsError) Error() string { return string(e) }

// saveConsoleSettings changes what is kept at path and leaves the rest of it as it is
// (spec 0087 row 28), readable by every user's console. What is there and is not
// settings is replaced; what this user cannot read is left alone.
func saveConsoleSettings(path string, change func(*consoleSettings)) error {
	// Asked before it is read: a file only root and this user can write is not another's
	// by then.
	own := ownSettings(path) == nil
	s, err := readConsoleSettings(path)
	if other := notSettingsError(""); err != nil && !errors.As(err, &other) {
		return err
	}
	if !own {
		// The file is this user's from here on: kept in it, an editor someone else
		// could have put there would be trusted as theirs.
		s.Editor = ""
	}
	change(&s)
	data, err := yaml.Marshal(s)
	if err != nil {
		return err
	}
	err = atomicfs.WriteFile(path, data, 0o644)
	if errors.Is(err, fs.ErrPermission) {
		return fmt.Errorf("this user cannot write %s", path)
	}
	return err
}

// loadConsoleTheme is the theme kept at path: "" when none is, and when what is
// there is not a theme, which is said.
func loadConsoleTheme(path string) (theme.ConsoleTheme, error) {
	s, err := readConsoleSettings(path)
	if err != nil {
		return "", err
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

// saveConsoleTheme keeps t at path.
func saveConsoleTheme(path string, t theme.ConsoleTheme) error {
	return saveConsoleSettings(path, func(s *consoleSettings) { s.Theme = string(t) })
}

// loadDetailWidth is the width of the detail kept at path: "" when none is, and when
// what is there is not one, which is said.
func loadDetailWidth(path string) (tty.DetailWidth, error) {
	s, err := readConsoleSettings(path)
	if err != nil || s.Detail == nil {
		return "", err
	}
	kept := fmt.Sprint(s.Detail)
	if w := tty.DetailWidth(kept); slices.Contains(tty.DetailWidths, w) {
		return w, nil
	}
	return "", fmt.Errorf("%s says detail %q; it takes narrow, normal or wide", path, kept)
}

// saveDetailWidth keeps w at path.
func saveDetailWidth(path string, w tty.DetailWidth) error {
	return saveConsoleSettings(path, func(s *consoleSettings) { s.Detail = string(w) })
}
