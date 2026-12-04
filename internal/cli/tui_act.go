package cli

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// The console's controller (RFC 0073 §5.8, decision 31). It turns an
// operator's choice into an argv from the allowlist below, reviews it with the
// command's own dry run, and reads the installation again before the terminal
// is handed over. The command then runs as an operator would type it, in its
// own invocation, and keeps every gate (decisions 13 and 14): the console adds
// no --yes, --force, --skip-backup or --wait, and answers no prompt.
//
// The allowlist is §5.8's: an update to a release already in the store, a
// rollback to a retained one, a backup, and a restart of one service.
// Restore, removal, secrets, self-update and sync are not on it.

// consolePlanLimit bounds the dry run's output the console keeps.
const consolePlanLimit = 64 << 10

func (c *consoleScopes) act() tty.ConsoleAct {
	exe, err := os.Executable()
	if err != nil {
		// Nothing to hand over to: the console observes.
		return tty.ConsoleAct{}
	}
	scope := c.scopeArgs()
	return tty.ConsoleAct{
		Offer: func(ctx context.Context, product string) ([]tty.ConsoleAction, error) {
			_, actions, err := c.offer(ctx, product, scope(product))
			return actions, err
		},
		Review: func(ctx context.Context, product string, action tty.ConsoleAction) (tty.ConsoleReview, error) {
			status, err := c.offered(ctx, product, scope(product), action)
			if err != nil {
				return tty.ConsoleReview{}, err
			}
			plan, passed, err := dryRun(ctx, exe, scope(product), action.Args)
			if err != nil {
				return tty.ConsoleReview{}, err
			}
			return tty.ConsoleReview{Action: action, Plan: plan, Passed: passed, Identity: identityOf(status)}, nil
		},
		HandOver: func(ctx context.Context, product string, review tty.ConsoleReview) (tty.HandOverCommand, error) {
			status, err := c.offered(ctx, product, scope(product), review.Action)
			if err != nil {
				return nil, err
			}
			if what := changed(review.Identity, identityOf(status)); what != "" {
				return nil, fmt.Errorf("not run: %s since the review", what)
			}
			return &handOver{cmd: delegated(exe, scope(product), review.Action.Args), line: review.Action.Line}, nil
		},
	}
}

// scopeArgs names the installation as the console was opened on it: the same
// root, and the same --config, or the product chosen in the list.
func (c *consoleScopes) scopeArgs() func(product string) []string {
	var fixed []string
	if c.app.Flags.root != "" {
		root, _ := filepath.Abs(c.app.Flags.root)
		fixed = append(fixed, "--root="+root)
	}
	if c.app.Flags.configDir != "" {
		config, _ := filepath.Abs(c.app.Flags.configDir)
		fixed = append(fixed, "--config="+config)
		return func(string) []string { return fixed }
	}
	return func(product string) []string { return append(slices.Clip(fixed), "--product="+product) }
}

// offer reads the installation and lists what may be asked of it.
func (c *consoleScopes) offer(ctx context.Context, product string, scope []string) (ops.Status, []tty.ConsoleAction, error) {
	s, err := c.scope(ctx, product, false)
	if err != nil {
		return ops.Status{}, nil, err
	}
	status, err := ops.GetStatus(ctx, s.deps)
	if err != nil {
		return ops.Status{}, nil, err
	}
	releases, err := ops.InstalledReleases(ctx, s.deps)
	if err != nil {
		return ops.Status{}, nil, err
	}
	// A runtime that cannot list its services offers no restart; the rest
	// do not need it.
	services, _ := ops.ListServices(ctx, s.deps)
	return status, actionsFor(status, services, releases, scope), nil
}

// offered is offer for one action: it is run only if the allowlist, read
// again, still names it.
func (c *consoleScopes) offered(ctx context.Context, product string, scope []string, action tty.ConsoleAction) (ops.Status, error) {
	status, actions, err := c.offer(ctx, product, scope)
	if err != nil {
		return ops.Status{}, err
	}
	return status, offeredAction(actions, product, action)
}

// offeredAction refuses an action the allowlist does not name.
func offeredAction(actions []tty.ConsoleAction, product string, action tty.ConsoleAction) error {
	if !slices.ContainsFunc(actions, func(a tty.ConsoleAction) bool { return slices.Equal(a.Args, action.Args) }) {
		return fmt.Errorf("not run: `%s` is not an action the console offers for %s now",
			strings.Join(action.Args, " "), product)
	}
	return nil
}

// actionsFor is the allowlist applied to one installation. A target is in
// --flag=value, or after --, so a name that starts with a dash stays a name.
func actionsFor(status ops.Status, services []ports.ServiceState, releases []ops.ReleaseEntry, scope []string) []tty.ConsoleAction {
	if status.CurrentRelease == nil {
		return nil
	}
	var out []tty.ConsoleAction
	add := func(label string, args ...string) {
		out = append(out, tty.ConsoleAction{Label: label, Args: args, Line: commandLine(scope, args)})
	}
	add("backup", "backup")

	var names []string
	for _, s := range services {
		if s.Name != "" && !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		add("restart "+name, "restart", "--", name)
	}

	current := status.CurrentRelease.Version
	retained := slices.Clone(releases)
	slices.SortFunc(retained, func(a, b ops.ReleaseEntry) int { return b.Version.Compare(a.Version) })
	for _, r := range retained {
		switch v := r.Version.String(); {
		case r.Current:
		case current.LessThan(r.Version):
			add("update to "+v, "update", "--to="+v)
		case r.Version.LessThan(current):
			add("rollback to "+v, "rollback", "--to="+v)
		}
	}
	return out
}

// commandLine is the command as an operator would type it, quoted where a
// shell would split it. It is shown, never run through one.
func commandLine(scope, args []string) string {
	words := []string{"morzer"}
	for _, w := range append(slices.Clip(scope), args...) {
		if w == "" || strings.ContainsFunc(w, func(r rune) bool { return !strconv.IsPrint(r) || strings.ContainsRune(" \t\"'\\$`;&|<>()*?[]{}!#~", r) }) {
			w = strconv.Quote(w)
		}
		words = append(words, w)
	}
	return strings.Join(words, " ")
}

// identityOf is what a review was planned against: the installation, its
// current and staged releases, who holds its lock, and whether it is stopped.
func identityOf(s ops.Status) string {
	var current, staged, lock string
	if s.CurrentRelease != nil {
		current = s.CurrentRelease.Version.String() + "@" + s.CurrentRelease.Digest
	}
	if s.StagedRelease != nil {
		staged = s.StagedRelease.Version.String()
	}
	if s.LockHeldBy != nil {
		lock = fmt.Sprintf("%s %s by pid %d", s.LockHeldBy.Type, s.LockHeldBy.OperationID, s.LockHeldBy.PID)
	}
	return strings.Join([]string{s.InstallationID, current, staged, lock, strconv.FormatBool(s.Stopped != nil)}, "\x00")
}

var identityFields = []string{"the installation", "its current release", "its staged release", "its lock", "whether it is stopped"}

// changed names the first part of an identity that differs, or nothing.
func changed(was, now string) string {
	a, b := strings.Split(was, "\x00"), strings.Split(now, "\x00")
	for i, name := range identityFields {
		if i >= len(a) || i >= len(b) || a[i] != b[i] {
			return name + " changed"
		}
	}
	return ""
}

// delegated is the command, by the running executable's own path, with no
// shell between. It gets no context: the command owns its cancellation.
func delegated(exe string, scope, args []string) *exec.Cmd {
	return exec.Command(exe, append(slices.Clip(scope), args...)...) //nolint:gosec // an allowlisted argv for this executable
}

// dryRun is the review: the command's own --dry-run, with nothing on its
// standard input, so a prompt fails rather than waits. A dry run that runs
// and refuses is a review that did not pass; only one that could not run is
// an error.
func dryRun(ctx context.Context, exe string, scope, args []string) (string, bool, error) {
	cmd := exec.CommandContext(ctx, exe, append(append(slices.Clip(scope), "--dry-run"), args...)...) //nolint:gosec // as delegated
	out := &capped{limit: consolePlanLimit}
	cmd.Stdout, cmd.Stderr = out, out
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return out.String(), true, nil
	case errors.As(err, &exit) && ctx.Err() == nil:
		return out.String(), false, nil
	case ctx.Err() != nil:
		return "", false, fmt.Errorf("the dry run did not finish: %w", ctx.Err())
	default:
		return "", false, fmt.Errorf("the dry run did not start: %w", err)
	}
}

// capped keeps the first limit bytes written to it and says so if it cut.
// The buffer is a field, not embedded: embedded, its ReadFrom is what os/exec
// copies the command's output through, and the limit is never asked.
type capped struct {
	buf   bytes.Buffer
	limit int
	cut   bool
}

func (c *capped) Write(p []byte) (int, error) {
	if room := c.limit - c.buf.Len(); room < len(p) {
		c.cut = true
		c.buf.Write(p[:max(0, room)])
		return len(p), nil
	}
	return c.buf.Write(p)
}

func (c *capped) String() string {
	if c.cut {
		return c.buf.String() + "\n… (cut at 64 KiB)"
	}
	return c.buf.String()
}

// handOver runs the command on the terminal the console gave up. When it
// ends, its outcome stays on the normal screen until the operator presses
// Enter, so what it printed is read before the console comes back over it.
type handOver struct {
	cmd  *exec.Cmd
	line string
}

func (h *handOver) SetStdin(r io.Reader)  { h.cmd.Stdin = r }
func (h *handOver) SetStdout(w io.Writer) { h.cmd.Stdout = w }

// SetStderr is ignored: the command's errors go to the terminal the console
// drew on, which is its standard output, not the process's standard error.
func (h *handOver) SetStderr(io.Writer) {}

func (h *handOver) Run() error {
	out := h.cmd.Stdout
	h.cmd.Stderr = out
	_, _ = fmt.Fprintf(out, "\n$ %s\n\n", h.line)
	err := h.cmd.Run()
	text, _ := tty.HandOverOutcome("`"+h.line+"`", err)
	_, _ = fmt.Fprintf(out, "\n%s. Press Enter to return to the console.\n", text)
	waitForEnter(h.cmd.Stdin)
	return err
}

// waitForEnter reads until a line ends, or the terminal does.
func waitForEnter(in io.Reader) {
	if in == nil {
		return
	}
	b := make([]byte, 1)
	for {
		n, err := in.Read(b)
		if err != nil || (n == 1 && (b[0] == '\n' || b[0] == '\r')) {
			return
		}
	}
}
