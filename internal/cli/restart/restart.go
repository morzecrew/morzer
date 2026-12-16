// Package restart re-executes the console after a self-update put a newer
// morzer at its path, and tells the console it restarted, where it was
// (spec 0085 rows 35 and 36).
package restart

import (
	"os"
	"syscall"

	"github.com/morzecrew/morzer/internal/domain"
)

// Env says where a console that restarted itself was, as <product>/<tab>.
// Internal to the console, and undocumented.
const Env = "MORZER_CONSOLE_RESUME"

// Take is where a restarted console was, read once and unset, so a command
// the console starts never sees it.
func Take() string {
	at := os.Getenv(Env)
	_ = os.Unsetenv(Env)
	return at
}

// Into re-executes this executable with its own argv, opening at at.
// os.Executable names the path, not the file this process runs from, which
// the self-update replaced: the exec starts the new one.
func Into(at string) error {
	exe, err := os.Executable()
	if err != nil {
		return domain.Internal(err, "cannot tell which file morzer runs from, so cannot restart the console")
	}
	env := append(os.Environ(), Env+"="+at)
	if err := syscall.Exec(exe, os.Args, env); err != nil { //nolint:gosec // this executable, its own argv
		return domain.Internal(err, "cannot restart the console from %s", exe).WithHint("run `%s tui` again", exe)
	}
	return nil
}
