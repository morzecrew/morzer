package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// A parameter of many lines, edited in the operator's editor from the console (spec
// 0087 rows 27 and 28): its value is put in a file, the console gives the editor the
// terminal, and what it saved is reviewed as `config set --set-file`. Nothing is
// recorded but by that command.

// offeredEditors are the editors the console offers where they are on the PATH.
var offeredEditors = []string{"nano", "vim", "vi", "micro", "hx", "emacs"}

// editor is the console's half of the editor: what the environment says, what there
// is to choose from, and the choice kept at path.
func (c *consoleScopes) editor(path string) tty.ConsoleEditor {
	e := tty.ConsoleEditor{
		Load: func() (string, error) { return loadConsoleEditor(path) },
		Save: func(editor string) error {
			return saveConsoleSettings(path, func(s *consoleSettings) { s.Editor = editor })
		},
		Check: func(editor string) error {
			if name := strings.Fields(editor)[0]; !runs(name) {
				return fmt.Errorf("%s is not a command this machine has", name)
			}
			return nil
		},
		Open: c.openInEditor,
	}
	for _, env := range []string{"VISUAL", "EDITOR"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			e.Default, e.From = v, "$"+env
			break
		}
	}
	for _, name := range offeredEditors {
		if runs(name) {
			e.Found = append(e.Found, name)
		}
	}
	if argv, err := editorCommand(); err == nil && e.Default == "" {
		// What `config edit` falls back to.
		e.Default = strings.Join(argv, " ")
	}
	return e
}

func runs(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}

// openInEditor puts the parameter's value in a file of its own, as `config edit` does,
// and makes the command that opens it.
func (c *consoleScopes) openInEditor(ctx context.Context, product, name, editor string) (tty.EditedFile, error) {
	argv := strings.Fields(editor)
	if len(argv) == 0 {
		return tty.EditedFile{}, errors.New("no editor is chosen")
	}
	s, err := c.scope(ctx, product, false)
	if err != nil {
		return tty.EditedFile{}, err
	}
	entry, err := ops.ConfigGet(ctx, s.deps, name)
	if err != nil {
		return tty.EditedFile{}, err
	}
	if entry.Type != domain.ParamText {
		return tty.EditedFile{}, fmt.Errorf("%s is a %s parameter, which is changed in its row", name, entry.Type)
	}
	// A directory of its own, as editors leave swap and backup files beside the one
	// they are given.
	dir, err := os.MkdirTemp("", "morzer-config-edit-")
	if err != nil {
		return tty.EditedFile{}, fmt.Errorf("cannot create a directory to edit %s in: %w", name, err)
	}
	file := filepath.Join(dir, name)
	content := entry.Value
	if content != "" {
		content += "\n"
	}
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		_ = os.RemoveAll(dir)
		return tty.EditedFile{}, fmt.Errorf("cannot write %s to edit: %w", name, err)
	}
	if !c.keepEdited(file, dir) {
		return tty.EditedFile{}, errors.New("the console is ending")
	}
	return tty.EditedFile{
		Path: file, Was: entry.Value,
		// the operator's own editor, as `config edit` runs it
		Edit: &editorRun{exec.Command(argv[0], append(argv[1:], file)...)},
		Read: func() (string, error) {
			value, err := editedValue(file)
			switch {
			case errors.Is(err, os.ErrNotExist):
				return "", errors.New("the edited file is gone, so nothing was changed: an editor that saves to a new file has to be told not to")
			case err != nil:
				return "", err
			case value == "" && entry.Value != "":
				// More often a slip than a choice, as `config edit` has it.
				return "", fmt.Errorf("%s was left empty, so nothing was changed; Reset returns it to its default", name)
			}
			return value, nil
		},
		Remove: func() { c.removeEdited(file) },
	}, nil
}

// editedValue is what the file at path holds, as a text parameter takes it.
func editedValue(path string) (string, error) {
	data, err := os.ReadFile(path) // a file the console made
	if err != nil {
		return "", err
	}
	return domain.ParameterSpec{Type: domain.ParamText}.Parse(string(data))
}

// keepEdited remembers a file given to an editor, to be taken away with its directory.
// One made as the console ends, after it took them all away, goes at once.
func (c *consoleScopes) keepEdited(file, dir string) bool {
	c.editedMu.Lock()
	defer c.editedMu.Unlock()
	if c.editedGone {
		_ = os.RemoveAll(dir)
		return false
	}
	if c.edited == nil {
		c.edited = map[string]string{}
	}
	c.edited[file] = dir
	return true
}

// removeEdited takes one edited file away, or with "" every one, as the console ends.
func (c *consoleScopes) removeEdited(file string) {
	c.editedMu.Lock()
	defer c.editedMu.Unlock()
	c.editedGone = c.editedGone || file == ""
	for f, dir := range c.edited {
		if file == "" || f == file {
			_ = os.RemoveAll(dir)
			delete(c.edited, f)
		}
	}
}

// fromEditor refuses a file the console did not give an editor, or one whose content is
// no longer what was reviewed.
func (c *consoleScopes) fromEditor(change tty.ConfigChange) error {
	c.editedMu.Lock()
	_, ours := c.edited[change.File]
	c.editedMu.Unlock()
	if !ours || filepath.Base(change.File) != change.Name {
		return fmt.Errorf("not run: %s is not a file the console edits %s in", change.File, change.Name)
	}
	value, err := editedValue(change.File)
	if err != nil {
		return fmt.Errorf("not run: %w", err)
	}
	if value != change.Value {
		return errors.New("not run: the edited file changed since the review")
	}
	return nil
}

// readsEdited is run, of a command that reads file, which is taken away once the run
// has ended. A console that ends first leaves it, since the command may not have read
// it yet.
func (c *consoleScopes) readsEdited(run tty.ConsoleRun, file string) tty.ConsoleRun {
	c.editedMu.Lock()
	dir := c.edited[file]
	delete(c.edited, file)
	c.editedMu.Unlock()
	wait := run.Wait
	run.Wait = func() error {
		err := wait()
		_ = os.RemoveAll(dir)
		return err
	}
	return run
}

// editorRun is an editor on the terminal the console gives up.
type editorRun struct{ cmd *exec.Cmd }

func (e *editorRun) SetStdin(r io.Reader)  { e.cmd.Stdin = r }
func (e *editorRun) SetStdout(w io.Writer) { e.cmd.Stdout = w }
func (e *editorRun) SetStderr(w io.Writer) { e.cmd.Stderr = w }

func (e *editorRun) Run() error {
	err := e.cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return nil
	case errors.As(err, &exit):
		// How an operator says to forget it, as :cq in vim.
		return errors.New("the editor exited with an error, so nothing was changed")
	}
	return fmt.Errorf("cannot run the editor %q: choose another in Settings", e.cmd.Args[0])
}

// loadConsoleEditor is the editor kept at path, "" where none is. The file is the
// machine's: an editor someone else could have written there is not run.
func loadConsoleEditor(path string) (string, error) {
	// Asked before it is read, as in saveConsoleSettings.
	others := ownSettings(path)
	s, err := readConsoleSettings(path)
	if err != nil || s.Editor == "" {
		return "", err
	}
	if others != nil {
		return "", fmt.Errorf("the editor kept in %s is not used%w", path, others)
	}
	return s.Editor, nil
}

// ownSettings says who but root and this user could have written the file at path.
func ownSettings(path string) error {
	who, err := atomicfs.ReplaceableByOthers(path, os.Geteuid())
	switch {
	case err != nil:
		return fmt.Errorf(": %w", err)
	case who != "":
		return errors.New(", since " + who)
	}
	return nil
}
