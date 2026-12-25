package cli

import (
	"bytes"
	"context"
	"encoding/json"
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

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui/plain"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// The console's controller (RFC 0073 §5.8, decision 31). It turns an
// operator's choice into an argv from the allowlist below, reviews it with the
// command's own dry run, and reads the installation again before the command
// starts, as the console's child (spec 0085 §5.4). The command then runs as an
// operator would type it, in its own invocation, and keeps every gate
// (decisions 13 and 14): the console adds no --yes, --skip-backup or --wait,
// and answers no prompt. A restore's --force goes with the installation id the
// operator typed, as --confirm, which restore itself compares (spec 0085 row
// 37).
//
// The allowlist is §5.8's: an update to a release already in the store, a
// rollback to a retained one, a backup, and a restart of one service; and
// setup's init and installation import (spec 0083 row 11, tui_setup.go).
// Spec 0085 row 32 adds update --check, update --stage, backup verify and
// restore of a listed backup, and rows 32 and 34 self-update to the release
// a check found (managerActions). Spec 0087 row 24 adds config set and unset of one
// parameter the release declares, or one setting (configAction), and row 31 release
// prune. Removal, secrets and sync are not on it.

// consolePlanLimit bounds the dry run's output the console keeps.
const consolePlanLimit = 64 << 10

// consoleEnvelopeLimit is how much of a dry run's --json envelope the console
// reads: JSON cut short does not parse, so it is read whole or not used.
const consoleEnvelopeLimit = 8 << 20

func (c *consoleScopes) act() tty.ConsoleAct {
	exe, err := os.Executable()
	if err != nil {
		// Nothing to hand over to: the console observes.
		return tty.ConsoleAct{}
	}
	scope := c.scopeArgs()
	return tty.ConsoleAct{
		Offer: func(ctx context.Context, product string) ([]tty.ConsoleAction, error) {
			if product == "" {
				// Every installation's: morzer's own, alone.
				return c.managerActions(ctx), nil
			}
			_, actions, err := c.offer(ctx, product, scope(product), true)
			return append(actions, c.managerActions(ctx)...), err
		},
		Review: func(ctx context.Context, product string, action tty.ConsoleAction) (tty.ConsoleReview, error) {
			if action.Setup {
				return c.reviewSetup(ctx, exe, action)
			}
			if managing(action) {
				offered, err := offeredAction(c.managerActions(ctx), "morzer", action)
				if err != nil {
					return tty.ConsoleReview{}, err
				}
				review, err := dryRun(ctx, exe, c.managerArgs(), argsOf(offered), offered.SudoReview)
				review.Action = offered
				return review, err
			}
			status, offered, err := c.offered(ctx, product, scope(product), action)
			if err != nil {
				return tty.ConsoleReview{}, err
			}
			offered = typedInto(offered, action.Typed, scope(product))
			// As the console's user, even where the hand-over needs root:
			// the dry run has no terminal for sudo to ask on.
			review, err := dryRun(ctx, exe, scope(product), argsOf(offered), false)
			if err != nil {
				return tty.ConsoleReview{}, err
			}
			review.Action, review.Identity = offered, identityOf(status)
			return review, nil
		},
		// Setup's commands keep the hand-over: init asks its trust
		// question on the terminal (spec 0085 row 42).
		HandOver: func(ctx context.Context, _ string, review tty.ConsoleReview) (tty.HandOverCommand, error) {
			return c.handOverSetup(ctx, exe, review)
		},
		Run: func(ctx context.Context, product string, review tty.ConsoleReview) (tty.ConsoleRun, error) {
			if managing(review.Action) {
				// self-update refuses a binary that moved since it
				// started; what the review stands on is the line.
				offered, err := offeredAction(c.managerActions(ctx), "morzer", review.Action)
				if err != nil {
					return tty.ConsoleRun{}, err
				}
				if err := voided(review, ops.Status{}, offered); err != nil {
					return tty.ConsoleRun{}, err
				}
				return started(ctx, exe, c.managerArgs(), argsOf(offered), offered.Sudo)
			}
			status, offered, err := c.offered(ctx, product, scope(product), review.Action)
			if err != nil {
				return tty.ConsoleRun{}, err
			}
			offered = typedInto(offered, review.Action.Typed, scope(product))
			if err := voided(review, status, offered); err != nil {
				return tty.ConsoleRun{}, err
			}
			run, err := started(ctx, exe, scope(product), argsOf(offered), offered.Sudo)
			if ch := offered.Change; err == nil && ch != nil && ch.File != "" {
				run = c.readsEdited(run, ch.File)
			}
			return run, err
		},
		Elevate: elevated,
	}
}

// started starts the reviewed command as the console's child (spec 0085
// §5.4): `<exe> <scope…> --json --verbose <args…>`, under `sudo -n` where it
// needs root, its standard input /dev/null. Its standard output, the
// envelope, and its standard error, the event stream, are files of mode 0600
// (rows 10 and 11): a Go program exits on a write to a broken pipe, so a pipe
// would end the child once the console had. A process group of its own keeps
// the console's signals from it, and the console's terminal, which sudo
// caches credentials for, is still its own (row 18).
func started(ctx context.Context, exe string, scope, args []string, sudo bool) (tty.ConsoleRun, error) {
	if err := ctx.Err(); err != nil {
		// The console went while it checked: nothing starts that no
		// console would show. The child itself gets no context: once
		// started it is its own (row 18).
		return tty.ConsoleRun{}, err
	}
	argv := append(append(slices.Clip(scope), "--json", "--verbose"), args...)
	name := exe
	if sudo {
		if err := elevatable(exe); err != nil {
			return tty.ConsoleRun{}, err
		}
		name, argv = "sudo", append([]string{"-n", exe}, argv...)
	}
	result, err := os.CreateTemp("", "morzer-run-*.json")
	if err != nil {
		return tty.ConsoleRun{}, fmt.Errorf("not run: %w", err)
	}
	stream, err := os.CreateTemp("", "morzer-run-*.jsonl")
	if err != nil {
		_ = result.Close()
		_ = os.Remove(result.Name())
		return tty.ConsoleRun{}, fmt.Errorf("not run: %w", err)
	}
	cmd := exec.Command(name, argv...) //nolint:gosec // an allowlisted argv for this executable, under sudo -n where it needs root
	cmd.Stdout, cmd.Stderr = result, stream
	detach(cmd)
	err = cmd.Start()
	// The child holds its own descriptors from here.
	_ = result.Close()
	_ = stream.Close()
	if err != nil {
		_ = os.Remove(result.Name())
		_ = os.Remove(stream.Name())
		return tty.ConsoleRun{}, fmt.Errorf("not run: %w", err)
	}
	return tty.ConsoleRun{Stream: stream.Name(), Result: result.Name(), Wait: cmd.Wait}, nil
}

// elevated is §5.5's first two steps (row 12): nothing to hand over where
// `sudo -n true` finds credentials already, else `sudo -v` alone, given the
// terminal so that sudo asks for the password as it does typed. The console
// never sees the password.
func elevated(ctx context.Context) (tty.HandOverCommand, error) {
	if _, err := exec.LookPath("sudo"); err != nil {
		return nil, errors.New("this needs root, and sudo is not installed")
	}
	if exec.CommandContext(ctx, "sudo", "-n", "true").Run() == nil {
		return nil, nil
	}
	if err := ctx.Err(); err != nil {
		// The check failed because the console went: no terminal is
		// handed to sudo for a password nobody would type.
		return nil, err
	}
	return &validate{cmd: exec.Command("sudo", "-v"), said: capped{limit: consolePlanLimit}}, nil
}

// validate is `sudo -v` on the terminal the console gave up. What sudo says
// goes to the terminal, and its last line is the error when it fails, so the
// console ends the action with sudo's own words.
type validate struct {
	cmd  *exec.Cmd
	said capped
}

func (v *validate) SetStdin(r io.Reader)  { v.cmd.Stdin = r }
func (v *validate) SetStdout(w io.Writer) { v.cmd.Stdout = w }

// SetStderr is ignored, as handOver's is: the terminal is standard output.
func (v *validate) SetStderr(io.Writer) {}

func (v *validate) Run() error {
	v.cmd.Stderr = io.MultiWriter(v.cmd.Stdout, &v.said)
	_, _ = fmt.Fprintf(v.cmd.Stdout, "\n$ sudo -v\n")
	if err := v.cmd.Run(); err != nil {
		if said := strings.TrimSpace(lastLinesOf(v.said.String(), 1)); said != "" {
			return errors.New(said)
		}
		return fmt.Errorf("sudo -v: %w", err)
	}
	return nil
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
func (c *consoleScopes) offer(ctx context.Context, product string, scope []string, backups bool) (ops.Status, []tty.ConsoleAction, error) {
	s, err := c.scope(ctx, product, false)
	if err != nil {
		return ops.Status{}, nil, err
	}
	status, err := ops.GetStatus(ctx, s.deps)
	if err != nil {
		return ops.Status{}, nil, err
	}
	releases, err := ops.InstalledReleases(ctx, s.deps)
	if err == nil {
		err = ops.MarkOld(ctx, s.deps, releases)
	}
	if err != nil {
		return ops.Status{}, nil, err
	}
	// A runtime that cannot list its services offers no restart, and a
	// backup engine that cannot list its backups no restore or verify; the
	// rest need neither. The list, which may be remote, is asked only by
	// the offer and by a restore's or a verify's own re-read.
	services, _ := ops.ListServices(ctx, s.deps)
	var refs []ports.BackupRef
	if backups {
		if engine, err := c.backupEngine(ctx, s); err == nil {
			refs, _ = engine.List(ctx)
		}
	}
	actions := append(actionsFor(status, services, releases, refs, scope), copyOnly(status, services, scope)...)
	// What init left to set, to copy: a value is typed into the command,
	// never into the console (decision 3). One that cannot be read offers
	// none; the preview says what it could read.
	unset, _ := ops.UnsetSecrets(ctx, s.deps)
	for _, name := range unset {
		args := []string{"secret", "set", "--", name}
		actions = append(actions, tty.ConsoleAction{Label: "set the secret " + name, Args: args,
			Line: commandLine(scope, args), Does: "asks for its value; apply refuses until it is set", CopyOnly: true})
	}
	if needsSudo(s.deps.Paths) {
		for i := range actions {
			actions[i].Sudo, actions[i].Line = true, "sudo "+actions[i].Line
		}
	}
	return status, actions, nil
}

// managing says an action is on morzer itself rather than an installation.
func managing(a tty.ConsoleAction) bool { return len(a.Args) > 0 && a.Args[0] == "self-update" }

// managerActions is the allowlist for morzer itself: self-update to the
// release this console's check found newer, and nothing before a check
// found one (spec 0085 rows 32 and 34). --to names it, so the release
// reviewed is the one installed. It needs root where the binary's directory
// is not the console's user's to write, its dry run too (row 39), or where an
// installation's locks are root's, which only the run takes. Never in a
// user's tree: root has another, and would hold none of this user's locks.
func (c *consoleScopes) managerActions(ctx context.Context) []tty.ConsoleAction {
	c.managerMu.Lock()
	newer := c.newer
	c.managerMu.Unlock()
	if newer == "" {
		return nil
	}
	args := []string{"self-update", "--to=" + newer}
	path := c.machine.ManagerPath
	a := tty.ConsoleAction{Label: "update morzer to " + newer, Args: args, Line: commandLine(c.managerArgs(), args),
		Does: "replaces " + path + " with " + newer + ", holding every installation's lock"}
	if c.machine.Paths.UserLayout() {
		// It refuses a directory it cannot write itself, and says so.
		return []tty.ConsoleAction{a}
	}
	a.SudoReview = effectiveUID() != 0 && !writable(filepath.Dir(path))
	if a.SudoReview || c.lockedByRoot() {
		a.Sudo, a.Line = true, "sudo "+a.Line
	}
	return []tty.ConsoleAction{a}
}

// managerArgs is the tree self-update locks, as the console resolved it:
// --root, and --config where it has one, whose tree is the config's.
func (c *consoleScopes) managerArgs() []string {
	args := c.rootArgs()
	if c.app.Flags.configDir != "" {
		config, _ := filepath.Abs(c.app.Flags.configDir)
		args = append(args, "--config="+config)
	}
	return args
}

// lockedByRoot says self-update would need root for an installation's
// locks: it takes every one under the tree, not only the one --config
// names, and one this user cannot even read is root's, as is a tree this
// user cannot list.
func (c *consoleScopes) lockedByRoot() bool {
	if effectiveUID() == 0 {
		return false
	}
	inv, err := ops.DiscoverProducts(c.machine.Paths.Root())
	if err != nil {
		return true
	}
	return len(inv.Undecidable) > 0 ||
		slices.ContainsFunc(inv.Products, func(p string) bool { return needsSudo(c.machine.Paths.For(p)) })
}

// machinePaths is every installation's paths on this machine, the one
// --config names alone: whose consent the console reads (row 111).
// whole says they are all there are: false where this user cannot look everywhere.
func (c *consoleScopes) machinePaths(context.Context) (paths []domain.Paths, whole bool) {
	if c.only != "" {
		return []domain.Paths{c.machine.Paths}, true
	}
	inv, err := ops.DiscoverProducts(c.machine.Paths.Root())
	if err != nil {
		return nil, false
	}
	out := make([]domain.Paths, 0, len(inv.Products))
	for _, p := range inv.Products {
		out = append(out, c.machine.Paths.For(p))
	}
	return out, len(inv.Undecidable) == 0
}

// effectiveUID and writable are the console's user and what it may write,
// seams for the tests. On Windows the user counts as root: the machine's tree
// admits only an elevated console (RFC 0079 decision 31), and a tree under
// --root is the user's, so nothing there is ever offered under sudo.
var (
	effectiveUID = consoleUID
	writable     = func(dir string) bool { return atomicfs.Writable(dir) == nil }
)

// elevatable refuses to run exe as root where someone other than root and
// the console's user could replace it: they would choose what runs as root,
// the rule the units keep (checkManagerBinary). The console's user can
// replace their own copy anyway, and runs it with their own sudo. The files'
// owners are real, so this asks the process's own uid, never the seam.
func elevatable(exe string) error {
	who, err := atomicfs.ReplaceableByOthers(exe, os.Geteuid())
	if err != nil {
		return fmt.Errorf("not run with sudo: %s cannot be checked: %w", exe, err)
	}
	if who != "" {
		return fmt.Errorf("not run with sudo, since %s: whoever can replace %s would choose what runs as root. "+
			"Install the manager where only root can replace it, and run the console from there", who, exe)
	}
	return nil
}

// needsSudo says a command on an installation in these paths needs root the
// console does not have (decision 12): one in the system tree, which on a Mac
// is every one, whose state the console's user cannot write. A tree under a
// --root the user owns needs none. The console never elevates itself.
func needsSudo(paths domain.Paths) bool {
	return effectiveUID() != 0 && !paths.UserLayout() && !writable(paths.VarDir)
}

// offered is offer for one action: it is run only if the allowlist, read
// again, still names it, and it runs as that reading has it.
func (c *consoleScopes) offered(ctx context.Context, product string, scope []string, action tty.ConsoleAction) (ops.Status, tty.ConsoleAction, error) {
	if action.Change != nil {
		return c.configAction(ctx, product, scope, *action.Change)
	}
	status, actions, err := c.offer(ctx, product, scope, action.Backup != "")
	if err != nil {
		return ops.Status{}, tty.ConsoleAction{}, err
	}
	offered, err := offeredAction(actions, product, action)
	return status, offered, err
}

// configAction is `config set` or `config unset` of one value, made from what the
// installation declares now: no name of its own, no value of many lines, which an editor
// changes, and none that decides whom this machine trusts (spec 0087 rows 24, 25, 27).
func (c *consoleScopes) configAction(ctx context.Context, product string, scope []string, change tty.ConfigChange) (ops.Status, tty.ConsoleAction, error) {
	refuse := func(why string) (ops.Status, tty.ConsoleAction, error) {
		return ops.Status{}, tty.ConsoleAction{}, fmt.Errorf("not run: %s %s", change.Name, why)
	}
	s, err := c.scope(ctx, product, false)
	if err != nil {
		return ops.Status{}, tty.ConsoleAction{}, err
	}
	status, err := ops.GetStatus(ctx, s.deps)
	if err != nil {
		return ops.Status{}, tty.ConsoleAction{}, err
	}
	does := "records it; no service is touched"
	if ops.IsSettingName(change.Name) {
		if change.File != "" {
			return refuse("is changed in its row, not in an editor")
		}
		e, err := ops.GetSetting(ctx, s.deps, change.Name)
		switch {
		case err != nil:
			return ops.Status{}, tty.ConsoleAction{}, err
		case e.Trust:
			return refuse("decides whom this machine trusts, so it is set in a shell")
		}
		change.Old, change.WasSet, change.Type, change.Services = e.Value, e.Set, e.Type, nil
		if change.Name == "installation.domains" || change.Name == "installation.profile" {
			// The two settings a service is made of.
			if does = "records it and re-creates every running service"; change.Name == "installation.profile" {
				does = "records it and applies the release under it"
			}
			change.Services = recreated(status.Services)
		}
	} else {
		e, err := ops.ConfigGet(ctx, s.deps, change.Name)
		switch {
		case err != nil:
			return ops.Status{}, tty.ConsoleAction{}, err
		case change.File != "" && e.Type != domain.ParamText:
			return refuse("is changed in its row, not in an editor")
		case change.File != "":
			if err := c.fromEditor(change); err != nil {
				return ops.Status{}, tty.ConsoleAction{}, err
			}
		case e.Type == domain.ParamText && !change.Unset, strings.Contains(change.Value, "\n"):
			return refuse("can have many lines, so it is changed in an editor")
		}
		change.Old, change.WasSet, change.Type, change.Services = e.Value, e.Source == "installation", e.Type, e.Services
		if does = "records it; it takes effect on the next apply"; len(e.Services) > 0 {
			does = "records it and re-creates " + strings.Join(e.Services, ", ")
		}
	}
	a := tty.ConsoleAction{Label: "change " + change.Name, Args: []string{"config", "set", "--", change.Name + "=" + change.Value}, Does: does}
	if change.File != "" {
		a.Args = []string{"config", "set", "--set-file=" + change.Name + "=" + change.File}
	}
	if change.Unset {
		change.Value = ""
		a.Label, a.Args = "reset "+change.Name, []string{"config", "unset", "--", change.Name}
	}
	a.Change, a.Line = &change, commandLine(scope, a.Args)
	if needsSudo(s.deps.Paths) {
		a.Sudo, a.Line = true, "sudo "+a.Line
	}
	return status, a, nil
}

// recreated are the services that are up, unhealthy or not, each once, which is what the command re-creates
// for a setting they are made of.
func recreated(services []ports.ServiceState) []string {
	var names []string
	for _, s := range services {
		if s.State == "running" && !s.OneOff && !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	return names
}

// offeredAction refuses an action the allowlist does not name, and one
// offered only to copy.
func offeredAction(actions []tty.ConsoleAction, product string, action tty.ConsoleAction) (tty.ConsoleAction, error) {
	i := slices.IndexFunc(actions, func(a tty.ConsoleAction) bool { return !a.CopyOnly && slices.Equal(a.Args, action.Args) })
	if i < 0 {
		return tty.ConsoleAction{}, fmt.Errorf("not run: `%s` is not an action the console offers for %s now",
			strings.Join(action.Args, " "), product)
	}
	return actions[i], nil
}

// actionsFor is the allowlist applied to one installation. A target is in
// --flag=value, or after --, so a name that starts with a dash stays a name.
func actionsFor(status ops.Status, services []ports.ServiceState, releases []ops.ReleaseEntry,
	backups []ports.BackupRef, scope []string,
) []tty.ConsoleAction {
	if status.CurrentRelease == nil {
		return nil
	}
	var out []tty.ConsoleAction
	add := func(label string, args ...string) {
		out = append(out, tty.ConsoleAction{Label: label, Args: args, Line: commandLine(scope, args)})
	}
	add("backup", "backup")
	out[0].Does = "takes a backup of the installation"

	var names []string
	for _, s := range services {
		if s.Name != "" && !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	for _, name := range names {
		add("restart "+name, "restart", "--", name)
		out[len(out)-1].Service = name
		if others := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return n == name }); len(others) > 0 {
			// Not a promise: a network the restart must re-create takes
			// every service on it along (compose networks.go, widen).
			verb := " keep serving"
			if len(others) == 1 {
				verb = " keeps serving"
			}
			out[len(out)-1].Does = "re-creates " + name + "; " + strings.Join(others, ", ") + verb +
				", unless one shares a network the restart must re-create"
		} else {
			out[len(out)-1].Does = "re-creates " + name
		}
	}

	current := status.CurrentRelease.Version
	retained := slices.Clone(releases)
	slices.SortFunc(retained, func(a, b ops.ReleaseEntry) int { return b.Version.Compare(a.Version) })
	for _, r := range retained {
		switch v := r.Version.String(); {
		case r.Current:
		case current.LessThan(r.Version):
			add("update to "+v, "update", "--to="+v)
			out[len(out)-1].Does = "updates from " + current.String() + " to " + v + ", as its review plans it"
		case r.Version.LessThan(current):
			add("rollback to "+v, "rollback", "--to="+v)
			out[len(out)-1].Does = "rolls back from " + current.String() + " to " + v + ", as its review plans it"
		}
	}

	// Spec 0085 rows 1 and 32: a check, a verify and a download change nothing that
	// runs and are not reviewed; a restore is.
	add("check for updates", "update", "--check")
	out[len(out)-1].Direct, out[len(out)-1].Does = true, "asks the release source for a newer release; installs nothing"
	if f := status.Following; f != nil && f.Channel != "" {
		// Row 38: by the channel's name, since a stage fetches what the
		// channel points at, which may not be what a check found.
		add("download "+domain.ChannelName(f.Channel), "update", "--stage")
		out[len(out)-1].Direct = true
		out[len(out)-1].Does = "fetches and verifies what " + f.Channel + " points at, without installing it"
	}
	var old []string
	var kept []ops.ReleaseEntry
	for _, r := range retained {
		if r.Old {
			old = append(old, r.Version.String())
		} else {
			kept = append(kept, r)
		}
	}
	if len(old) > 0 {
		label := "remove 1 old release"
		if len(old) > 1 {
			label = fmt.Sprintf("remove %d old releases", len(old))
		}
		// As many as are kept now, whatever the policy is by the time it runs: what is
		// removed is what was reviewed. Where any is old, as many are kept as may be.
		keep := 0
		for _, r := range kept {
			if !r.Exempt() {
				keep++
			}
		}
		add(label, "release", "prune", fmt.Sprintf("--keep=%d", keep))
		out[len(out)-1].Removes, out[len(out)-1].Keeps = old, kept
		out[len(out)-1].Does = "removes the releases past what retention.releases keeps, and the images only they use"
	}
	listed := slices.Clone(backups)
	slices.SortFunc(listed, func(a, b ports.BackupRef) int { return b.At.Compare(a.At.Time) })
	for _, b := range listed {
		add("verify "+b.ID, "backup", "verify", "--", b.ID)
		out[len(out)-1].Direct, out[len(out)-1].Backup = true, b.ID
		out[len(out)-1].Does = "reads " + b.ID + " back whole to check it; changes nothing"
		if status.InstallationID == "" {
			continue
		}
		add("restore "+b.ID, "restore", "--backup="+b.ID, "--force")
		r := &out[len(out)-1]
		r.Backup, r.Of, r.Confirm = b.ID, b, status.InstallationID
		r.Does = "restores " + b.ID + " over the installation; what was written since is gone"
		// The id is the operator's to type (RFC 0073 decision 43).
		r.Line += " --confirm=<installation id>"
	}
	return out
}

// argsOf is the action's argv: a restore's with what was typed into its
// field (spec 0085 row 37).
func argsOf(a tty.ConsoleAction) []string {
	if a.Confirm == "" {
		return a.Args
	}
	return append(slices.Clip(a.Args), "--confirm="+a.Typed)
}

// typedInto is the offered action given what was typed into its field, its
// line the one that runs.
func typedInto(offered tty.ConsoleAction, typed string, scope []string) tty.ConsoleAction {
	if offered.Confirm == "" {
		return offered
	}
	offered.Typed, offered.Line = typed, commandLine(scope, argsOf(tty.ConsoleAction{Args: offered.Args, Confirm: offered.Confirm, Typed: typed}))
	if offered.Sudo {
		offered.Line = "sudo " + offered.Line
	}
	return offered
}

// copyOnly are the commands the palette offers only as their line, to copy:
// row 11 keeps them off the allowlist. Restoring the newest backup, every
// service re-created, a stop and a start.
func copyOnly(status ops.Status, services []ports.ServiceState, scope []string) []tty.ConsoleAction {
	var out []tty.ConsoleAction
	add := func(label, does string, args ...string) {
		out = append(out, tty.ConsoleAction{Label: label, Args: args, Line: commandLine(scope, args), Does: does, CopyOnly: true})
	}
	if status.CurrentRelease == nil {
		// As after an import: a release to install, then the data
		// (printImportNextSteps). The bundle is the operator's to name.
		out = append(out, tty.ConsoleAction{Label: "install a release", Line: commandLine(scope, []string{"update"}) + " <bundle>",
			Does: "installs the release from its bundle; replace <bundle> with its path or reference", CopyOnly: true})
		restore := []string{"restore"}
		if b := status.LastBackup; b != nil {
			restore = append(restore, "--backup="+b.ID)
		}
		add("restore the data", "restores the newest backup into the installation. "+
			"It runs once you add --force --confirm and the installation id", restore...)
		return out
	}
	var names []string
	for _, s := range services {
		if s.Name != "" && !s.OneOff && !slices.Contains(names, s.Name) {
			names = append(names, s.Name)
		}
	}
	slices.Sort(names)
	if len(names) > 1 {
		add("restart every service", "re-creates "+strings.Join(names, ", ")+": every one is down while it is re-created",
			append([]string{"restart", "--"}, names...)...)
	}
	if status.Stopped == nil {
		add("stop", "stops every service, until start", "stop")
	} else {
		add("start", "starts the services stop stopped", "start")
	}
	return out
}

// commandLine is the command as an operator would type it, quoted where a
// shell would split it. It is shown, never run through one.
func commandLine(scope, args []string) string {
	words := []string{"morzer"}
	for _, w := range append(slices.Clip(scope), args...) {
		// As the wizard's printed line quotes: pasted into a shell, it is
		// this argv.
		words = append(words, domain.ShellQuote(w))
	}
	return strings.Join(words, " ")
}

// identityOf is what a review was planned against: the installation, its
// current and staged releases, who holds its lock, and whether it is stopped.
func identityOf(s ops.Status) string {
	var current, staged, lock, channel string
	if s.CurrentRelease != nil {
		current = s.CurrentRelease.Version.String() + "@" + s.CurrentRelease.Digest
	}
	if s.StagedRelease != nil {
		staged = s.StagedRelease.Version.String()
	}
	if s.LockHeldBy != nil {
		lock = fmt.Sprintf("%s %s by pid %d", s.LockHeldBy.Type, s.LockHeldBy.OperationID, s.LockHeldBy.PID)
	}
	if s.Following != nil {
		// A download fetches what this points at.
		channel = s.Following.Channel
	}
	return strings.Join([]string{s.InstallationID, current, staged, lock, strconv.FormatBool(s.Stopped != nil), channel}, "\x00")
}

var identityFields = []string{"the installation", "its current release", "its staged release", "its lock", "whether it is stopped",
	"the channel it follows"}

// voided says why a review no longer stands at the hand-over: the
// installation changed (RFC 0073 decision 44), or the line that would run is
// not the one reviewed, as when whether it needs sudo changed.
func voided(review tty.ConsoleReview, status ops.Status, offered tty.ConsoleAction) error {
	// A command that changes nothing had no review to have read the
	// installation (row 32).
	if what := changed(review.Identity, identityOf(status)); what != "" && !offered.Direct && !managing(offered) {
		return fmt.Errorf("not run: %s since the review", what)
	}
	if offered.Direct && offered.Does != review.Action.Does {
		// A download's says the channel it fetches from, whole: its line names none.
		return errors.New("not run: the channel it follows changed since")
	}
	if was, now := review.Action.Change, offered.Change; was != nil && now != nil && was.Old != now.Old {
		// What the review said it changes from, and how to undo it.
		return fmt.Errorf("not run: %s changed since the review", now.Name)
	}
	if !slices.Equal(review.Action.Removes, offered.Removes) ||
		review.Prune != nil && !slices.Equal(review.Prune.Removed, offered.Removes) {
		// Since it was offered for its review, or since its dry run.
		return errors.New("not run: which releases are old changed since the review")
	}
	if offered.Line != review.Action.Line {
		return fmt.Errorf("not run: the command is now `%s`, not the one reviewed", offered.Line)
	}
	return nil
}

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
// shell between. It gets no context: the command owns its cancellation. Under
// sudo it is sudo -n: sudo -v has asked for the password already, on a
// terminal of its own (spec 0085 row 2).
func delegated(exe string, scope, args []string, sudo bool) *exec.Cmd {
	argv := append(slices.Clip(scope), args...)
	if sudo {
		return exec.Command("sudo", append([]string{"-n", exe}, argv...)...) //nolint:gosec // an allowlisted argv for this executable, under sudo (decision 12)
	}
	return exec.Command(exe, argv...) //nolint:gosec // an allowlisted argv for this executable
}

// dryRun is the review: the command's own --dry-run, with nothing on its
// standard input, so a prompt fails rather than waits. A dry run that runs
// and refuses is a review that did not pass; only one that could not run is
// an error.
//
// It runs with --json --verbose, whose envelope carries the events the
// command printed and the plan's step ids. The review shows those events as
// the command prints them off a terminal, through the same presenter, then
// its refusal as printError writes it, then what it wrote to standard error,
// so it reads as the dry run typed (RFC 0073 decision 41); the step ids are
// what the console times and places. Output that is not an envelope is shown
// as it was printed.
func dryRun(ctx context.Context, exe string, scope, args []string, sudo bool) (tty.ConsoleReview, error) {
	argv := append(append(slices.Clip(scope), "--dry-run", "--json", "--verbose"), args...)
	cmd := exec.CommandContext(ctx, exe, argv...) //nolint:gosec // as delegated
	if sudo {
		if err := elevatable(exe); err != nil {
			return tty.ConsoleReview{}, err
		}
		// sudo -v has asked already (spec 0085 row 39).
		cmd = exec.CommandContext(ctx, "sudo", append([]string{"-n", exe}, argv...)...) //nolint:gosec // as delegated
	}
	out, errs := &capped{limit: consoleEnvelopeLimit}, &capped{limit: consolePlanLimit}
	cmd.Stdout, cmd.Stderr = out, errs
	cmd.WaitDelay = time.Second
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil, errors.As(err, &exit) && ctx.Err() == nil:
		if out.cut {
			// Not read whole, so not reviewed: its steps and its end
			// are what was cut.
			return tty.ConsoleReview{Plan: fmt.Sprintf("the dry run printed more than the console reads, %d MiB; "+
				"run it typed to see it\n", consoleEnvelopeLimit>>20) + errs.String()}, nil
		}
		review, ok := reviewOf(out.buf.Bytes())
		stderr := errs.String()
		if !ok {
			review.Plan = out.buf.String()
		} else {
			stderr = besideEnvelope(stderr)
		}
		review.Plan = shownPlan(review.Plan) + stderr
		review.Passed = err == nil
		return review, nil
	case ctx.Err() != nil:
		return tty.ConsoleReview{}, fmt.Errorf("the dry run did not finish: %w", ctx.Err())
	default:
		return tty.ConsoleReview{}, fmt.Errorf("the dry run did not start: %w", err)
	}
}

// reviewOf reads a dry run's envelope: what it printed, and its plan's
// steps. ok is false for output that is not one.
func reviewOf(stdout []byte) (review tty.ConsoleReview, ok bool) {
	var env struct {
		OK     *bool           `json:"ok"`
		Error  *domain.Error   `json:"error"`
		Events []events.Event  `json:"events"`
		Data   json.RawMessage `json:"data"`
	}
	if json.Unmarshal(stdout, &env) != nil || env.OK == nil {
		return tty.ConsoleReview{}, false
	}
	// A result that is not an object names no product.
	var data struct {
		Product string           `json:"product"`
		Removed *[]string        `json:"removed"`
		Images  *ops.ImagesPrune `json:"images"`
	}
	if json.Unmarshal(env.Data, &data) == nil {
		review.Product = data.Product
		if data.Removed != nil && data.Images != nil {
			// A prune prints no event: its result is its plan.
			var prune ops.PruneResult
			if json.Unmarshal(env.Data, &prune) == nil {
				review.Prune = &prune
			}
		}
	}
	var printed strings.Builder
	p := plain.New(&printed, false)
	for _, e := range env.Events {
		p.Handle(e)
		if e.Kind != events.KindPlan {
			continue
		}
		review.Steps = make([]tty.ReviewStep, 0, len(e.Plan))
		for _, s := range e.Plan {
			review.Steps = append(review.Steps, tty.ReviewStep{ID: s.ID, Description: s.Description, WillRun: s.WillRun})
		}
	}
	if env.Error != nil {
		writeError(&printed, env.Error)
	}
	if review.Prune != nil {
		// As the command typed prints it.
		printed.WriteString(pruneSummary(*review.Prune) + "\n")
	}
	review.Plan = printed.String()
	return review, true
}

// besideEnvelope is what a dry run wrote to standard error that its envelope
// does not carry. --verbose streams each event there as JSONL, with its log
// line: the envelope holds the events, and the review shows them once.
func besideEnvelope(stderr string) string {
	var kept strings.Builder
	for line := range strings.SplitAfterSeq(stderr, "\n") {
		t := strings.TrimSpace(line)
		if tty.LogLine.MatchString(t) || strings.HasPrefix(t, "{") && json.Valid([]byte(t)) {
			continue
		}
		kept.WriteString(line)
	}
	return kept.String()
}

// shownPlan is a review's text as the console draws it: its first 64 KiB, to
// the end of a line, and a word that the rest was cut.
func shownPlan(text string) string {
	if len(text) <= consolePlanLimit {
		return text
	}
	text = text[:consolePlanLimit]
	if i := strings.LastIndexByte(text, '\n'); i > 0 {
		text = text[:i]
	}
	return text + "\n… (cut at 64 KiB)\n"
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
