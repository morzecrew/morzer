// Package cli builds the cobra command tree and wires dependencies.
//
// This is the only place adapters are named. Everything below it speaks to
// ports, which is what makes replacing Compose or SOPS a change to this file
// plus one new package.
package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/dnshint"
	"github.com/morzecrew/morzer/internal/adapters/health"
	"github.com/morzecrew/morzer/internal/adapters/hooks"
	managerfeed "github.com/morzecrew/morzer/internal/adapters/managerfeed/github"
	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	"github.com/morzecrew/morzer/internal/adapters/render/gotemplate"
	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	launchdruntime "github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	scmruntime "github.com/morzecrew/morzer/internal/adapters/runtime/scm"
	"github.com/morzecrew/morzer/internal/adapters/runtime/scm/runner"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	signminisign "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	"github.com/morzecrew/morzer/internal/adapters/source"
	"github.com/morzecrew/morzer/internal/adapters/source/https"
	"github.com/morzecrew/morzer/internal/adapters/source/local"
	"github.com/morzecrew/morzer/internal/adapters/source/oci"
	"github.com/morzecrew/morzer/internal/adapters/supervisor/systemd"
	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/gitrepo"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/adapters/target/s3"
	"github.com/morzecrew/morzer/internal/adapters/target/sftp"
	"github.com/morzecrew/morzer/internal/adapters/verify"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/adapters/verify/minisign"
	"github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/jsonout"
	"github.com/morzecrew/morzer/internal/ui/plain"
)

// BuildInfo is stamped in at link time.
type BuildInfo struct {
	Version string
	Commit  string
	Date    string
}

// globalFlags are the flags every command honours.
type globalFlags struct {
	json      bool
	dryRun    bool
	yes       bool
	force     bool
	timeout   time.Duration
	verbose   bool
	quiet     bool
	logFormat string
	noColor   bool
	plainOut  bool
	resume    bool
	wait      bool
	configDir string
	product   string
	root      string
}

// App holds everything a command needs, assembled once in PersistentPreRunE.
type App struct {
	Build  BuildInfo
	Flags  globalFlags
	Mode   ui.Mode
	Stream ui.Streams

	Deps *ops.Deps

	// sourceCredentials is what the HTTPS source sends each server. Built
	// with the source and kept with it across a rewire, so a credential
	// `init` holds for its first fetch still answers after it (RFC 0038).
	sourceCredentials *ops.SourceCredentials

	json  *jsonout.Presenter
	plain *plain.Presenter
	log   *slog.Logger
	// logTo is where log records go, each with its own time, when every
	// line is stamped (domain.StampLinesEnv); nil sends them to Stream.Err
	// untimed.
	logTo io.Writer
	// stampers time stdout's and stderr's lines, and are turned off for
	// --json, whose envelope is one document.
	stampers []*ui.Stamper
	// taskLog is where a scheduled task's run writes, opened once the tree's
	// guard passes; nil outside a task.
	taskLog *taskLog

	// bus and redactor are retained so a command that learns the product
	// name only from its arguments -- `init` -- can rebuild the adapters
	// against the corrected paths.
	bus      *events.Bus
	redactor *logging.Redactor

	// command is the invoked path, recorded in the JSON envelope.
	command string

	// returnsData is set by `rollback --restore`, which reads a backup back
	// as `restore` does (#806), where `rollback` alone does not: the one
	// command whose answer to movesVolumeData is in a flag.
	returnsData bool

	// machineProducts is every product with installation state under the
	// resolved root, as discovery found it, sorted. Held because "this
	// machine has no installation", "it has three and you named none" and
	// "it has three and none is called that" are different answers to the
	// same failed lookup, and nothing at the point of failure can tell them
	// apart without the inventory.
	machineProducts []string

	// bundleRuntimes are the adapters a `release` command reads a bundle's
	// files with, set where the runtimes are wired.
	bundleRuntimes []ports.Runtime

	// machineInventory is why that list is empty, when it is empty because
	// nobody could read it.
	//
	// Path resolution cannot refuse on it: it runs for every command, and
	// `morzer version` on a machine whose /etc this process may not read is
	// still a question with an answer. But a command that is about to act on
	// *one* installation, chosen from an inventory nobody could take, would
	// otherwise proceed against the placeholder layout and report that no
	// installation exists — which is the same wrong answer the ambiguity
	// refusal was written to stop, arriving by the other road.
	machineInventory error

	// consoleStarted says the console's command got past its setup, so an
	// error from here on is the console's own, not a reason for bare
	// `morzer` to fall back to help.
	consoleStarted bool

	// cancelOperation cancels the context every command runs under. It is
	// what the live view's Ctrl-C invokes: raw mode suppresses the SIGINT
	// main's handler listens for, so the keystroke has to reach the same
	// cancellation by another road.
	cancelOperation context.CancelFunc

	// jsonData and jsonRecord carry a command's result to the envelope
	// writer. They are fields rather than return values because cobra's
	// RunE signature returns only an error.
	jsonData   any
	jsonRecord *domain.OperationRecord

	// jsonStreamed marks a command that has already written its own
	// machine-readable output, one object per line, and must not have an
	// envelope appended to it.
	//
	// The single documented exception to the one-object contract, and it
	// belongs to `morzer logs`: a stream has no end at which to write an
	// envelope. Set once the first record is about to go out, so a command
	// that failed before streaming anything still gets its `ok:false` --
	// after that the exit code is what says whether the stream ended
	// cleanly, and the diagnostic is on stderr where a consumer parsing
	// lines will not meet it.
	jsonStreamed bool
}

// CommandTree returns the command tree with nothing wired.
//
// It exists for the documentation checker, which walks the tree to assert that
// every command and every flag is mentioned by some page. Building the tree is
// pure -- adapters are constructed in PersistentPreRunE, which this never runs
// -- so reading the CLI surface needs neither a machine with docker on it nor
// an installation to point at.
func CommandTree() *cobra.Command {
	return newRootCommand(&App{Stream: ui.DefaultStreams()})
}

// Execute builds the command tree and runs it, returning the process exit
// code.
//
// Exit-code mapping happens in exactly one place -- here -- so a new error
// type cannot accidentally acquire a new exit code by being handled somewhere
// else.
func Execute(ctx context.Context, build BuildInfo, args []string) int {
	// A service's runner, which SCM starts as the service's own account, is
	// handed over first: no wiring, no elevated guard, and no cleanup of the
	// manager's own binary (RFC 0074 p5#7).
	if len(args) > 0 && args[0] == runner.Command {
		return runner.Main(args[1:], os.Stderr)
	}
	removeOldManager()
	return ExecuteWith(ctx, build, args, ui.DefaultStreams())
}

// ExecuteWith runs the CLI against the given streams.
//
// The seam the command tests drive: they invoke exactly what an operator's
// shell invokes -- flag parsing, argument validation, confirmations, the error
// formatter and the exit-code mapping -- and read back what was written, rather
// than calling the operation underneath and assuming the wiring above it works.
func ExecuteWith(ctx context.Context, build BuildInfo, args []string, streams ui.Streams) int {
	// A caller that named only the writers gets the process's own input, so
	// adding In to Streams did not silently turn `secret set` into a nil
	// dereference for anyone already calling this.
	if streams.In == nil {
		streams.In = os.Stdin
	}
	var (
		logTo    io.Writer
		stampers []*ui.Stamper
	)
	stamp := os.Getenv(domain.StampLinesEnv) == "1"
	// A scheduled task's run on Windows writes its output, stamped, to the
	// log the task names, once the tree's guard passes.
	var tasklog *taskLog
	if path := taskLogPath(args); path != "" {
		tasklog = &taskLog{path: path}
		defer tasklog.close()
		streams.Out, streams.Err, stamp = tasklog, tasklog, true
	}
	if stamp {
		logTo = streams.Err
		out, errOut := ui.StampLines(streams.Out, time.Now), ui.StampLines(streams.Err, time.Now)
		streams.Out, streams.Err = out, errOut
		stampers = []*ui.Stamper{out, errOut}
	}
	// Derived here so the live view can cancel it; see App.cancelOperation.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	app := &App{Build: build, Stream: streams, cancelOperation: cancel, logTo: logTo, stampers: stampers, taskLog: tasklog}

	// Recorded before any manifest is read, so a release built for a newer
	// manager reports that rather than an unknown field. A build with no
	// stamped version -- `go run`, a test binary -- parses to zero, and the
	// check is skipped rather than guessed at.
	if v, err := domain.ParseVersion(build.Version); err == nil {
		release.SetManagerVersion(v)
	}

	root := newRootCommand(app)

	// A flag error names the help rather than printing it. The whole usage
	// used to follow, some thirty lines that buried the one flag that was
	// wrong, and under --json it was prose on stderr beside the envelope.
	//
	// It is also where a flag error is *typed*. Deciding that from the
	// message text afterwards means matching substrings against every error
	// the program can produce, and "invalid argument" is what a kernel says
	// about EINVAL as readily as what cobra says about --timeout=soon.
	root.SetFlagErrorFunc(func(cmd *cobra.Command, ferr error) error {
		return domain.Usage("%s", ferr.Error()).
			WithHint("run `%s --help` for its flags", cmd.CommandPath())
	})
	nameArguments(root)

	// A group runs nothing itself, so cobra answers it with its help before
	// any argument check -- and checks arguments against subcommands for the
	// root alone. `release verfy` printed the group's help on stdout and
	// exited 0, and a script's typo read as success. The help func is the one
	// place that sees the group with its arguments parsed; it cannot return
	// an error, so it leaves one here.
	var groupErr error
	// Bare `morzer` at a terminal opens the console (RFC 0083 §5.1), decided
	// here, where the root's flags are parsed and its setup has not run: a
	// run that falls back to help runs nothing new, so a bad persistent
	// flag value still prints help and exits 0.
	var bare bool
	help := root.HelpFunc()
	root.SetHelpFunc(func(cmd *cobra.Command, args []string) {
		typed := cmd.Flags().Args()
		asked, _ := cmd.Flags().GetBool("help")
		if cmd.Runnable() || !cmd.HasSubCommands() || asked {
			help(cmd, args)
			return
		}
		if len(typed) == 0 && cmd == root && cmd.Flags().Parsed() && app.consoleApplies() {
			bare = true
			return
		}
		if len(typed) == 0 {
			// The group alone is a person asking what is in it, unless the
			// output is for a program: help text on stdout under --json, at
			// exit 0, was prose where a script expected an object. Parsed
			// flags tell this run apart from `morzer help <group>`, which
			// reaches here without parsing the group's.
			if !app.Flags.json || !cmd.Flags().Parsed() {
				help(cmd, args)
				return
			}
			var names []string
			for _, sub := range cmd.Commands() {
				if sub.IsAvailableCommand() {
					names = append(names, sub.Name())
				}
			}
			groupErr = domain.Usage("%q requires a subcommand", cmd.CommandPath()).
				WithHint("one of: %s; run `%s --help` for what each does",
					strings.Join(names, ", "), cmd.CommandPath())
			return
		}
		hint := fmt.Sprintf("run `%s --help` for its commands", cmd.CommandPath())
		// Cobra's own default, which it applies only on the root's path.
		if cmd.SuggestionsMinimumDistance <= 0 {
			cmd.SuggestionsMinimumDistance = 2
		}
		if s := cmd.SuggestionsFor(typed[0]); len(s) > 0 {
			hint = fmt.Sprintf("did you mean `%s %s`? %s", cmd.CommandPath(), s[0], hint)
		}
		groupErr = domain.Usage("unknown command %q for %q", typed[0], cmd.CommandPath()).
			WithHint("%s", hint)
	})

	root.SetArgs(args)
	root.SetOut(app.Stream.Out)
	root.SetErr(app.Stream.Err)

	// Cobra prints usage on its own for flag errors; suppressing that here
	// keeps the error path going through one formatter.
	root.SilenceErrors = true
	root.SilenceUsage = true

	err := classifyCLIError(root.ExecuteContext(ctx))
	if err == nil {
		err = groupErr
	}
	if err == nil && bare {
		// As `morzer tui`: its setup, its scope, its refusals. A setup that
		// fails before the console starts falls back to today's help: bare
		// `morzer` did not ask for the console (RFC 0083 T1).
		root.SetArgs(append([]string{"tui"}, args...))
		err = classifyCLIError(root.ExecuteContext(ctx))
		if err != nil && !app.consoleStarted {
			help(root, args)
			err = nil
		}
	}

	// A source that downloaded something holds a temporary copy of it. The
	// command is over, so it goes -- before the JSON envelope is written,
	// because that is the last thing this process does.
	app.closeSources()

	// A failure before the presenter existed still owes the caller an
	// envelope. The presenter is built in PersistentPreRunE, which never
	// runs for an unknown flag, an unknown command, or an invalid
	// --log-format -- so exactly the mistakes a script makes were the ones
	// that produced no `ok:false` at all, and a consumer parsing stdout got
	// empty input rather than an error it could read.
	if err != nil && app.json == nil && wantsJSON(app.Flags.json, flagLookup(root, args), args) {
		app.unstamp()
		app.json = jsonout.New(jsonout.Options{
			Out:            app.Stream.Out,
			ManagerVersion: app.Build.Version,
			APIVersions:    apiVersionStrings(),
		})
		// Nor did anything name the command. Find resolves it as far as
		// the arguments go, the way cobra did before failing, whatever
		// the failure: `morzer` for a mistyped command, the command
		// itself for a mistyped flag.
		if found, _, _ := root.Find(args); found != nil && app.command == "" {
			app.command = found.CommandPath()
		}
	}

	if app.json != nil && !app.jsonStreamed {
		// In JSON mode the envelope is the whole output, including for
		// errors, so it is written here rather than per-command.
		if writeErr := app.json.Write(app.command, app.jsonData, app.jsonRecord, err); writeErr != nil {
			fmt.Fprintf(app.Stream.Err, "cannot write json output: %v\n", writeErr)
			return domain.ExitInternal
		}
		return exitCodeFor(err)
	}

	// A container's own non-zero exit is not reported again: `morzer exec`
	// has already passed the command's stderr through, and a manager
	// sentence under it would be this program taking the credit for
	// somebody else's error message.
	if err != nil && !silentFailure(err) {
		app.printError(err)
	}
	return exitCodeFor(err)
}

// wantsJSON reports whether the caller asked for machine-readable output.
//
// The parsed flag is the answer whenever parsing got that far. It does not,
// when the failure *is* the parse: cobra stops at the first unknown flag, so
// `morzer --wat --json` never records it. The raw arguments are the only
// remaining evidence, and the cost of reading them wrong is an error envelope
// where a plain error would have gone -- on a run that has already failed.
func wantsJSON(parsed bool, lookup func(string) *pflag.Flag, args []string) bool {
	if parsed {
		return true
	}
	// The last assignment wins, because that is what cobra would have done
	// with them: `--json=true --json=false` asked for plain output, and
	// returning on the first truthy one would have overruled the operator's
	// own correction.
	wants := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		// Everything after the terminator is an operand, not a flag:
		// `morzer --wat -- --json` asked for plain output and a literal
		// argument that happens to look like a flag.
		if arg == "--" {
			break
		}
		if arg == "--json" {
			wants = true
			continue
		}
		// The same spellings cobra's own boolean parser takes:
		// --json=1, --json=TRUE, --json=t.
		if value, ok := strings.CutPrefix(arg, "--json="); ok {
			if parsed, err := strconv.ParseBool(value); err == nil {
				wants = parsed
			}
			continue
		}
		// A flag that takes a value eats the token after it, so in
		// `--timeout --json` the operator never asked for JSON -- cobra
		// read it as the duration, and failing on that is what brought
		// the run here. Counting it would answer a malformed command
		// line with an envelope nobody requested.
		//
		// Long spellings only: every shorthand this CLI defines is a
		// boolean, and a boolean eats nothing. A value-taking shorthand
		// would need the same treatment, which is what the test below
		// pinning `--dry-run` is there to make visible.
		if name, ok := strings.CutPrefix(arg, "--"); ok && !strings.Contains(name, "=") {
			if f := lookup(name); f != nil && f.Value.Type() != "bool" {
				i++
			}
		}
	}
	return wants
}

// flagLookup resolves a long flag name the way cobra would for these arguments:
// against the command they select, falling back to the root's persistent set.
//
// It has to work when parsing has already failed, which is the only time
// wantsJSON runs -- so it goes through Find, which resolves the command from the
// positional arguments alone and does not care that a flag further along is
// unknown.
func flagLookup(root *cobra.Command, args []string) func(string) *pflag.Flag {
	target := root
	if found, _, err := root.Find(args); err == nil && found != nil {
		target = found
	}
	return func(name string) *pflag.Flag {
		if f := target.Flags().Lookup(name); f != nil {
			return f
		}
		return root.PersistentFlags().Lookup(name)
	}
}

// closeSources releases anything a release source or a backup target is
// holding: a downloaded bundle, an SSH connection.
//
// Only the network transports have anything to release, so this is a type
// assertion rather than a port method: making every source implement Close so
// one of them can would be ceremony imposed on the simple case by the complex
// one.
func (a *App) closeSources() {
	if a.Deps == nil {
		return
	}
	for what, holder := range map[string]any{
		"a release source": a.Deps.Source,
		"a backup target":  a.Deps.Targets,
	} {
		closer, ok := holder.(io.Closer)
		if !ok {
			continue
		}
		if err := closer.Close(); err != nil && a.log != nil {
			a.log.Debug("cannot clean up "+what, "error", err)
		}
	}
}

// nameArguments rewords every command's argument-count refusal as a sentence
// naming what the command takes, read off its usage line. Cobra says "accepts 1
// arg(s), received 0", a count an operator then has to map back to `<path>`.
// A validator that already returns a typed error keeps its own words.
func nameArguments(cmd *cobra.Command) {
	for _, sub := range cmd.Commands() {
		nameArguments(sub)
	}
	check := cmd.Args
	if check == nil {
		return
	}
	cmd.Args = func(c *cobra.Command, args []string) error {
		err := check(c, args)
		var typed *domain.Error
		if err == nil || errors.As(err, &typed) {
			return err
		}
		hint := fmt.Sprintf("run `%s --help` for what each one is", c.CommandPath())
		takes := strings.TrimSpace(strings.TrimPrefix(c.Use, c.Name()))
		// Counted, never quoted: a stray argument may be a secret typed in the
		// wrong place.
		if takes == "" {
			return domain.Usage("%s takes no arguments, and was given %d",
				c.CommandPath(), len(args)).WithHint("%s", hint)
		}
		return domain.Usage("%s takes %s, and was given %d argument(s)",
			c.CommandPath(), takes, len(args)).WithHint("%s", hint)
	}
}

// classifyCLIError maps cobra's own parse failures onto the usage exit code.
//
// Cobra reports an unknown flag or an unknown subcommand as a plain error with
// no sentinel, which would otherwise fall through to "internal error" (1) and
// tell an operator their typo was a bug in the manager. The mapping lives here
// because this is the one place exit codes are decided.
func classifyCLIError(err error) error {
	if err == nil {
		return nil
	}
	// A typed error already knows its own exit code.
	var typed *domain.Error
	if errors.As(err, &typed) {
		return err
	}

	// What is left after the FlagErrorFunc has typed the flag failures:
	// command resolution and argument-count validation, which cobra
	// returns directly with no sentinel to match on.
	//
	// Prefix, never substring. Cobra composes these messages itself, so
	// they begin with the phrase; an operational error that merely
	// *contains* one -- "open /etc/demo: invalid argument", which is how
	// EINVAL reads -- is not a typo, and reporting it as exit 2 would send
	// an operator looking for a flag they spelled correctly.
	msg := err.Error()
	for _, prefix := range []string{
		"unknown command",
		"unknown subcommand",
		"unknown flag",
		"unknown shorthand flag",
		"accepts ",
		"requires at least",
		// MarkFlagsMutuallyExclusive violations, e.g. -v with -q.
		"if any flags in the group",
	} {
		if strings.HasPrefix(msg, prefix) {
			return domain.Usage("%s", msg).
				WithHint("run `morzer --help`, or `morzer <command> --help`")
		}
	}
	return err
}

// printError renders a failure for a human.
//
// Message says what happened, hint says what to do about it. Both are printed;
// an error without its remedy is a support ticket.
func (a *App) printError(err error) {
	writeError(a.Stream.Err, domain.AsError(err))
}

// writeError is printError to w: the console's review prints a dry run's
// refusal with it, as the command typed would.
func writeError(w io.Writer, e *domain.Error) {
	fmt.Fprintf(w, "\nerror: %s\n", e.Message)
	if e.Hint != "" {
		fmt.Fprintf(w, "hint:  %s\n", e.Hint)
	}
	if e.OpID != "" {
		fmt.Fprintf(w, "       operation %s", e.OpID)
		if e.StepID != "" {
			fmt.Fprintf(w, ", step %s", e.StepID)
		}
		_, _ = fmt.Fprintln(w)
	}
}

func newRootCommand(app *App) *cobra.Command {
	root := &cobra.Command{
		Use:   "morzer",
		Short: "Manage a self-hosted product on a single machine",
		Long: "morzer installs, configures, updates, backs up and diagnoses a\n" +
			"self-hosted product deployed with Docker Compose on one Linux machine.\n\n" +
			"The unit of delivery is a release bundle; the unit of management is an\n" +
			"installation. Every mutating command takes a lock, journals what it did,\n" +
			"and can be planned first with --dry-run.",
		SilenceErrors: true,
		SilenceUsage:  true,
		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			app.command = cmd.CommandPath()
			if err := app.setup(cmd.Context()); err != nil {
				return err
			}
			if app.json != nil {
				// The --json envelope names the proxy that carried the
				// last request to a target, by position (#492).
				presenter := app.json
				cmd.SetContext(ports.WithProxyObserver(cmd.Context(), func(position int, _ string, _ bool) {
					presenter.Proxied(position)
				}))
			}
			if app.Flags.verbose && app.log != nil {
				// Which proxy carried each new connection to a target,
				// at the verbose level only (RFC 0066 decision 17).
				log := app.log
				cmd.SetContext(ports.WithProxyObserver(cmd.Context(), func(position int, proxyURL string, reused bool) {
					if !reused && position > 0 {
						log.Debug("reached a backup target through a proxy", "proxy", proxyURL, "position", position)
					}
				}))
			}
			return app.confirmInstallationChosen(cmd)
		},
	}

	// `--version` is near-universal convention and cobra provides it from
	// the Version field. The guard keeps CommandTree() -- built with an
	// empty BuildInfo for the documentation checker -- identical to what it
	// was, while every real invocation has a version ("dev" at minimum).
	if app.Build.Version != "" {
		root.Version = app.Build.Version
		root.SetVersionTemplate("{{.Name}} {{.Version}}\n")
	}

	f := &app.Flags
	pf := root.PersistentFlags()
	pf.BoolVar(&f.json, "json", false, "machine-readable output; stdout carries exactly one JSON object")
	pf.BoolVar(&f.dryRun, "dry-run", false, "plan only, make no changes")
	pf.BoolVar(&f.yes, "yes", false, "assume yes for confirmations (destructive actions still need --force)")
	pf.BoolVar(&f.force, "force", false, "confirm a destructive operation")
	pf.DurationVar(&f.timeout, "timeout", 0, "overall time budget for the operation")
	pf.BoolVarP(&f.verbose, "verbose", "v", false, "verbose output")
	pf.BoolVarP(&f.quiet, "quiet", "q", false, "errors only")
	pf.StringVar(&f.logFormat, "log-format", "text", "log format: text or json")
	pf.BoolVar(&f.noColor, "no-color", false, "disable styling")
	// The help text names the automatic cases because otherwise this flag
	// ends up in every systemd unit and CI job by superstition.
	pf.BoolVar(&f.plainOut, "plain", false,
		"line-oriented output; already automatic under CI, systemd, TERM=dumb and without a terminal")
	pf.BoolVar(&f.resume, "resume", false, "continue an interrupted operation")
	pf.BoolVar(&f.wait, "wait", false, "wait for the deployment lock instead of failing")
	pf.StringVar(&f.configDir, "config", "", "path to installation.yaml")
	pf.StringVar(&f.product, "product", "", "product name (inferred from the installation when omitted)")
	_ = root.RegisterFlagCompletionFunc("product", app.completeProducts)

	// --root relocates the whole layout. It exists so the test suite and
	// the acceptance scenario can exercise the real code paths without
	// root and without touching the host's /etc.
	pf.StringVar(&f.root, "root", "", "prefix for all managed paths (for testing)")
	_ = pf.MarkHidden("root")
	// Read by ExecuteWith before parsing; declared so cobra accepts it.
	pf.String(taskLogFlag, "", "append this run's output, its lines stamped, to a scheduled task's log")
	_ = pf.MarkHidden(taskLogFlag)

	// Stating the contract beats resolving the conflict silently: before
	// this, `-v -q` meant quiet and nothing said so.
	root.MarkFlagsMutuallyExclusive("verbose", "quiet")

	// Registration order is the display order, here and in every subcommand
	// list. Cobra sorts alphabetically by default, which in a group of three
	// puts `apply` before `init` -- converge before create, on the screen
	// whose whole job is telling a new operator what to run first. The
	// subcommand lists this also unsorts are already written in a deliberate
	// order (`release`: inspect, author, distribute), and alphabetical was
	// never a decision anyone made there either.
	//
	// It is a package-level switch in cobra, so it applies to every command
	// tree in the process, including an embedder's own. Cobra offers no
	// per-command equivalent; setting it here rather than in main keeps the
	// binary and CommandTree() -- which the documentation checker walks --
	// rendering the same help.
	cobra.EnableCommandSorting = false

	// Ordered by when an operator meets them, not alphabetically. The first
	// screen of `--help` is the only documentation many operators read, and
	// an alphabetical list puts `release` between `init` and `restore` while
	// saying nothing about which three commands are needed on day one.
	//
	// Cobra places a command with no GroupID in an "Additional Commands"
	// section at the bottom, which is where its generated `help` and
	// `completion` belong. TestEveryCommandIsGrouped keeps anything else
	// from landing there quietly.
	for _, g := range []struct{ id, title string }{
		{groupStart, "Getting started:"},
		{groupOperate, "Operating:"},
		{groupData, "Data:"},
		{groupBundles, "Bundles:"},
		{groupMachine, "Machine:"},
	} {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
	}

	// The scope beside the group, for the same reason: both are properties
	// of the whole list, and both are wrong in a way nothing else notices.
	// A subtree that is uniform declares once here and its children inherit;
	// `release` and `installation` hold commands of both kinds and declare
	// per command in their own files.
	root.AddCommand(
		grouped(groupStart, machineScope(newInitCommand(app))),
		grouped(groupStart, installationScope(newApplyCommand(app))),
		grouped(groupStart, installationScope(newStatusCommand(app))),

		grouped(groupOperate, installationScope(newUpdateCommand(app))),
		grouped(groupOperate, installationScope(newRollbackCommand(app))),
		grouped(groupOperate, installationScope(newStopCommand(app))),
		grouped(groupOperate, installationScope(newStartCommand(app))),
		grouped(groupOperate, installationScope(newRestartCommand(app))),
		grouped(groupOperate, installationScope(newConfigCommand(app))),
		grouped(groupOperate, installationScope(newSecretCommand(app))),
		grouped(groupOperate, installationScope(newNotifyCommand(app))),
		// Beside config, whose operation it runs with a change made
		// elsewhere (RFC 0057).
		grouped(groupOperate, installationScope(newSyncCommand(app))),
		grouped(groupOperate, machineScope(newDoctorCommand(app))),
		// Beside doctor: both are where an operator looks after
		// something went wrong, one at the machine and one at the past.
		grouped(groupOperate, installationScope(newHistoryCommand(app))),
		// After history: the console shows status, releases, backups and
		// history together, for every installation on the machine (RFC 0073).
		grouped(groupOperate, machineScope(newTUICommand(app))),

		// The four that reach into what is running, after the ones that
		// change it: an operator meets `update` and `doctor` first, and
		// these are what they run when the answer was not there.
		grouped(groupOperate, installationScope(newLogsCommand(app))),
		grouped(groupOperate, installationScope(newPsCommand(app))),
		grouped(groupOperate, installationScope(newStatsCommand(app))),
		grouped(groupOperate, installationScope(newMetricsCommand(app))),
		grouped(groupOperate, installationScope(newExecCommand(app))),
		// Beside exec, which runs an operator's command: this runs one the
		// release declares, and an operator reaching for one should find
		// the other.
		grouped(groupOperate, installationScope(newTaskCommand(app))),

		// And the one that packages all of the above for somebody who is
		// not at this terminal, which is where an operator looks after
		// the four above have not answered it.
		grouped(groupOperate, perCommandScope(newSupportCommand(app))),

		grouped(groupData, perCommandScope(newAttestCommand(app))),
		grouped(groupData, installationScope(newBackupCommand(app))),
		grouped(groupData, installationScope(newRestoreCommand(app))),

		grouped(groupBundles, perCommandScope(newReleaseCommand(app))),

		grouped(groupMachine, newListCommand(app, "ls")),
		// Beside `ls`, whose names it checks: the session-wide answer to
		// "which installation" that `--product` gives one command.
		grouped(groupMachine, newShellCommand(app)),
		grouped(groupMachine, perCommandScope(newInstallationCommand(app))),
		// Beside `ls`, which is the same question one scope out: `ls`
		// answers "what is on this machine", `fleet` answers "what is on
		// the machines", and an operator who has found one is looking
		// for the other.
		grouped(groupMachine, perCommandScope(newFleetCommand(app))),
		// Beside fleet, whose rows it reads: the authority's side of
		// desired state, which acts through documents the machines pull
		// (RFC 0057 §5.11).
		grouped(groupMachine, machineScope(newStateCommand(app))),
		grouped(groupMachine, machineScope(newVersionCommand(app))),
		grouped(groupMachine, machineScope(newSelfUpdateCommand(app))),
	)

	// `completion install` hangs off the command cobra generates, which
	// cobra creates lazily on first use. Asking for it here is what makes
	// it exist in time to be extended -- and what makes it exist for
	// CommandTree(), which the documentation checker walks without ever
	// running anything.
	root.InitDefaultCompletionCmd()
	for _, sub := range root.Commands() {
		if strings.Fields(sub.Use)[0] == "completion" {
			sub.AddCommand(newCompletionInstallCommand(app))
		}
	}
	return root
}

// The groups of the top-level help, as identifiers rather than repeated
// strings: a typo'd GroupID is a command cobra silently drops to the bottom of
// the list.
const (
	groupStart   = "start"
	groupOperate = "operate"
	groupData    = "data"
	groupBundles = "bundles"
	groupMachine = "machine"
)

// Scope declares what a command acts on, which decides whether it may run on a
// machine holding several installations that nobody chose between.
//
// RFC 0020 §9 left this open, and the gap was real: the ambiguity refusal fired
// where an installation was *loaded*, so `release list` and `secret list` --
// which read the store and the secret state without loading one -- answered
// about the placeholder layout and reported "no releases are installed" on a
// machine holding three. The two alternatives were a maintained list of commands
// that need an installation, and refusing during path resolution, which would
// refuse `morzer version` on a machine with two installations.
//
// This is the third: the scope is declared where the command is built, and
// TestEveryCommandDeclaresItsScope refuses a command that declares nothing. A
// list nobody can forget to append to, because the compiler's own tree is what
// is walked.
//
// Undeclared resolves to installation scope, which is the safe direction: a new
// command is refused on an ambiguous machine until somebody says it is about the
// machine. The test is what stops that default from being how scope is chosen.
const (
	scopeAnnotation = "morzer.scope"

	// scopeMachine is a command that acts on the host, on a file, or on an
	// installation it names itself. It runs whatever the machine holds.
	scopeMachine = "machine"

	// scopeInstallation is a command that acts on one installation, which
	// therefore has to be the one the operator meant.
	scopeInstallation = "installation"

	// scopeDelegated is a parent whose children declare their own, because
	// the subtree holds commands of both kinds: `release show ./bundle`
	// inspects a directory while `release list` reads this installation's
	// store.
	//
	// Not a scope a command runs under -- scopeOf walks past it, so a child
	// that declares nothing still falls through to the safe default, and
	// TestEveryCommandDeclaresItsScope still fails that child. What it
	// declares is ownership: this command is one of ours, which is the
	// question IsGenerated asks.
	scopeDelegated = "per-command"
)

// machineScope marks a command that needs no installation chosen for it.
func machineScope(cmd *cobra.Command) *cobra.Command {
	return withScope(cmd, scopeMachine)
}

// installationScope marks a command that acts on one installation.
func installationScope(cmd *cobra.Command) *cobra.Command {
	return withScope(cmd, scopeInstallation)
}

// perCommandScope marks a parent whose subtree declares per command.
func perCommandScope(cmd *cobra.Command) *cobra.Command {
	return withScope(cmd, scopeDelegated)
}

func withScope(cmd *cobra.Command, scope string) *cobra.Command {
	if cmd.Annotations == nil {
		cmd.Annotations = map[string]string{}
	}
	cmd.Annotations[scopeAnnotation] = scope
	return cmd
}

// scopeOf resolves the scope a command runs under.
//
// Inherited from the nearest ancestor that declares one, so `release verify` and
// `release list` can differ while `secret` declares once for eight subcommands.
// A command that declares nothing and inherits nothing is installation-scoped:
// the refusal is the safe answer, and a command that should not be refused says
// so in one word.
func scopeOf(cmd *cobra.Command) string {
	for c := cmd; c != nil; c = c.Parent() {
		scope, ok := c.Annotations[scopeAnnotation]
		if !ok || scope == scopeDelegated {
			// A delegating parent answers nothing about its
			// children: that is what delegating means, and reading
			// it as a scope would give every child of `release` one
			// nobody chose.
			continue
		}
		return scope
	}
	return scopeInstallation
}

// IsGenerated reports whether cobra built this command rather than this
// project.
//
// Asked by everything that walks the tree -- the documentation checker, the
// generated command index, the grouping and scope tests -- so all of them
// cover exactly the same set. It used to be a list of names, `help` and
// `completion`, kept in three places; that list was fine until `completion`
// grew a subcommand this project *does* own, at which point a name check would
// have dropped `completion install` from the index and from coverage without
// saying so.
//
// The declaration is the scope annotation, which every command this project
// registers carries and cobra's own commands do not. It is not a second marker
// to keep in step: TestEveryCommandDeclaresItsScope already fails a command of
// ours that has no scope, so a command that reads as generated here is a
// command that fails there.
func IsGenerated(cmd *cobra.Command) bool {
	for c := cmd; c != nil; c = c.Parent() {
		if _, ok := c.Annotations[scopeAnnotation]; ok {
			return false
		}
	}
	return true
}

// confirmInstallationChosen refuses an installation-scoped command on a machine
// whose installations nobody chose between.
//
// Here rather than inside each operation, because the question is about the
// *command*, and asking it once is what makes the answer uniform. The lifecycle
// layer keeps its own copy of the refusal for the lookup path: an embedder
// assembling ops.Deps directly never passes through here, and the two commands
// that select their own installation mid-run -- `init`, `installation import` --
// are past this point when they do it.
func (a *App) confirmInstallationChosen(cmd *cobra.Command) error {
	// cobra's completion request is answered before any installation is
	// chosen -- choosing one is what `--product <Tab>` is for. It is
	// generated, so it carries no scope of its own to say so.
	if scopeOf(cmd) == scopeMachine || cmd.Name() == cobra.ShellCompRequestCmd {
		return nil
	}
	// The inventory first, because a lookup that could not be taken is not
	// the same as one that came back empty. Without this the placeholder
	// layout answered on behalf of a machine nobody could read: `status` on
	// a /etc this process may not open reported "no installation found at
	// /etc/morzer" and advised `morzer init`, which is advice to create one
	// beside however many are already there.
	if a.machineInventory != nil {
		return a.machineInventory
	}
	return a.Deps.RequireInstallationChosen()
}

// grouped assigns a command to a section of `--help`.
//
// A helper rather than a field set at each constructor, because the grouping is
// a property of the *listing*, decided here where the whole list is visible --
// and a constructor that carried its own GroupID would put the ordering
// decision in thirteen files.
func grouped(id string, cmd *cobra.Command) *cobra.Command {
	cmd.GroupID = id
	return cmd
}

// unstamp leaves --json's output as its contract has it, one document, where
// every line would otherwise name its time (domain.StampLinesEnv).
func (a *App) unstamp() {
	for _, s := range a.stampers {
		s.Off()
	}
}

// setup resolves the output mode, builds the logger, and wires every adapter.
func (a *App) setup(ctx context.Context) error {
	f := a.Flags

	// The injected streams, not the process's own descriptors: an embedder
	// running against buffers must not get the live renderer because the
	// terminal *this process* was started from happens to be one.
	a.Mode = ui.ResolveMode(ui.ModeOptions{
		JSON:   f.json,
		Plain:  f.plainOut,
		Quiet:  f.quiet,
		Stdout: a.Stream.Out,
		Stderr: a.Stream.Err,
	})
	if a.Mode == ui.ModeJSON {
		a.unstamp()
	}

	// The logger writes to stderr always. stdout is the result.
	var logFormat logging.Format
	switch f.logFormat {
	case "text":
		logFormat = logging.FormatText
	case "json":
		logFormat = logging.FormatJSON
	default:
		// A typo silently meaning "text" would hold until the day
		// someone greps the logs it should have structured.
		return domain.Usage("invalid --log-format %q", f.logFormat).
			WithHint("valid formats: text, json")
	}
	logWriter := a.Stream.Err
	if a.logTo != nil {
		logWriter = a.logTo
	}
	if a.Mode == ui.ModeJSON && !f.verbose {
		// In JSON mode the envelope is the contract; log narration on
		// stderr would be noise for a consumer that is not reading it.
		logWriter = io.Discard
	}

	logger, redactor := logging.New(logging.Options{
		Level:   logging.ParseLevel(f.verbose, f.quiet),
		Format:  logFormat,
		Writer:  logWriter,
		AddTime: a.logTo != nil,
	})
	a.log = logger

	bus := events.NewBus()
	a.bus = bus
	bus.OnPanic(func(r any) {
		// A presenter that panics is logged and dropped. The operation
		// continues: a terminal resized into nonsense must not abort an
		// update that is midway through migrating a database.
		logger.Error("a presenter panicked and was dropped", "panic", r)
	})
	// The log mirror of the event stream is subscribed only when it is not
	// duplicating a presenter: in JSON mode nothing else narrates, and
	// under --verbose the operator asked for the detail. Subscribing it
	// unconditionally would print every step twice.
	if f.verbose || a.Mode == ui.ModeJSON {
		bus.Subscribe(logging.EventSink(logger))
	}

	switch a.Mode {
	case ui.ModeJSON:
		a.json = jsonout.New(jsonout.Options{
			Out:            a.Stream.Out,
			EventStream:    eventStreamWriter(a.Stream.Err, f.verbose),
			IncludeEvents:  f.verbose,
			ManagerVersion: a.Build.Version,
			APIVersions:    apiVersionStrings(),
		})
		bus.Subscribe(a.json)
	default:
		// ModeRich falls back to plain until the Bubble Tea renderer
		// lands. The information is identical; only the motion is
		// missing.
		if !f.quiet {
			a.plain = plain.New(a.Stream.Err, f.verbose)
			bus.Subscribe(a.plain)
		}
	}

	return a.wire(ctx, bus, redactor, logger)
}

// eventStreamWriter returns the JSONL event destination, or nil when events
// are not being streamed.
func eventStreamWriter(stderr io.Writer, verbose bool) io.Writer {
	if !verbose {
		return nil
	}
	return stderr
}

func apiVersionStrings() []string {
	out := make([]string, len(domain.SupportedAPIVersions))
	for i, v := range domain.SupportedAPIVersions {
		out[i] = string(v)
	}
	return out
}

// wire assembles the dependency graph.
//
// This function is the architecture made concrete: every adapter is named
// exactly once, and everything downstream receives interfaces.
func (a *App) wire(ctx context.Context, bus *events.Bus, redactor *logging.Redactor, logger *slog.Logger) error {
	a.redactor = redactor

	paths, err := a.resolvePaths(ctx)
	if err != nil {
		return err
	}
	if err := guardMachineTree(a.command, paths); err != nil {
		return err
	}
	if a.taskLog != nil {
		a.taskLog.open()
	}
	return a.wireAt(ctx, paths, bus, redactor, logger)
}

// wireAt builds the dependency graph against a specific path layout.
//
// It is separate from wire because the layout is derived from the product
// name, and `init` only learns that name from its own arguments -- after the
// persistent pre-run has already wired everything against a placeholder. Every
// adapter holds its paths at construction, so correcting the layout means
// rebuilding them, not just swapping a struct field.
func (a *App) wireAt(ctx context.Context, paths domain.Paths, bus *events.Bus, redactor *logging.Redactor, logger *slog.Logger) error {

	// On a Mac every docker command runs a CLI only root can replace, and
	// every process finds it first (RFC 0055 decisions 18, 21 and 22).
	runner, engineCLI, beforeHook := engineRunner(exec.New(), paths)
	stateStore := state.New(paths)
	locker := lock.ForLayout(paths)
	toolRegistry := tools.NewRegistry(runner)

	// Subprocess output is forwarded to the bus so the live view can tail
	// it. The adapters never learn what a presenter is.
	outputSink := func(line exec.Line) {
		bus.Publish(events.StepOutput("", "", line.Text))
	}

	runtime := compose.New(runner,
		compose.WithOutputSink(outputSink),
		compose.WithRedaction(redactor.Values()),
		// The escape hatch RFC 0010 §5.4 asks for, for the operator whose
		// registry does not carry busybox. An environment variable rather
		// than a flag or a state field: the backup that needs it is the
		// scheduled one, and a systemd `Environment=` override reaches
		// that without regenerating a unit or migrating any state.
		compose.WithHelperImage(os.Getenv(VolumeHelperImageEnv)),
		ingestRelay(paths),
	)
	// Every runtime this host can run, the incumbent first as the default.
	// The installation a command is on picks among them by the name it
	// records (RFC 0023 G5), below.
	// Built ahead of the runtimes, since a native one waits on each
	// service's checks itself (RFC 0074 §5.4).
	waiter := health.NewWaiter(
		health.NewHTTP(),
		health.NewTCP(),
		health.NewCommand(runner, redactor.Values()),
	)
	runtimes := append([]ports.Runtime{runtime},
		hostRuntimes(runner, outputSink, redactor.Values(), os.Geteuid(), paths, waiter)...)
	// What a `release` command reads a bundle's files with: an adapter of
	// every runtime this build has, whichever this host or user can run,
	// since reading a runtime's files runs none of it. A release checked
	// on a Mac, or as root in a build container, is checked as on Linux.
	// launchd's adapter reads its files here before any host runs them
	// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, what P2 registers).
	a.bundleRuntimes = []ports.Runtime{runtime, quadlet.New(runner), launchdruntime.New(), scmruntime.New()}
	var deps *ops.Deps
	storeOpts := []sopsage.Option{
		sopsage.WithLocker(locker),
		// Asked at each render too: under launchd each service passes
		// through the directory to its own file.
		sopsage.WithRenderDirMode(func() fs.FileMode { return deps.SecretsDirMode() }),
		sopsage.WithRenderReaders(func(ctx context.Context, services []string) ([]string, error) {
			return deps.SecretReaders(ctx, services)
		}),
	}
	if engineUser != nil {
		// Asked at each render, of the runtime the installation selected:
		// one with no engine gives no secret to the engine's user (RFC 0074
		// decision 15).
		storeOpts = append(storeOpts, sopsage.WithRenderOwner(func() (int, int, error) {
			return deps.RenderOwner()
		}))
	}
	diskEncrypted := diskEncryption(runner, paths)
	if diskEncrypted != nil {
		// The installation's setting is read at each render, through the
		// deps built below.
		storeOpts = append(storeOpts, sopsage.WithRenderGate(func(ctx context.Context) error {
			return deps.RefuseUnencryptedDisk(ctx)
		}))
	}
	secrets := sopsage.New(runner, paths.SecretsFile(), paths.AgeIdentityFile(), storeOpts...)
	hookOpts := []hooks.Option{hooks.WithOutputSink(outputSink), hooks.WithRedaction(redactor.Values())}
	if beforeHook != nil {
		// A hook waits for a settled docker CLI only under a runtime that
		// has an engine (RFC 0074 decision 15), and under any runtime while
		// a plugin a docker CLI would run could be replaced.
		hookOpts = append(hookOpts, hooks.WithBefore(func(ctx context.Context) error {
			return beforeHook(ctx, deps.SelectedEngineUser() != nil)
		}))
	}
	hookRunner := hooks.NewRunner(runner, hookOpts...)

	// One registry, indexed by reference scheme. Adding a transport is a new
	// adapter and one more argument here; nothing above this line changes.
	//
	// Kept across a rewire: no source depends on a product's paths, and a
	// network one holds the bundle it downloaded for this command, so
	// `init --release oci://…` reads the product's name and stages the
	// bundle from one download (#297).
	sources := ports.ReleaseSource(nil)
	if a.Deps != nil && a.Deps.Source != nil {
		sources = a.Deps.Source
	} else {
		// The HTTPS source asks for a server's credential per request,
		// through whichever Deps this App holds by then (RFC 0038).
		a.sourceCredentials = ops.NewSourceCredentials(func() *ops.Deps { return a.Deps })
		registry, err := source.NewRegistry(local.New(), https.New(https.WithCredentials(a.sourceCredentials)), oci.New())
		if err != nil {
			return err
		}
		sources = registry
	}

	// The same shape again, for the other direction: where a backup goes
	// once it has been taken.
	targets, err := target.NewRegistry(localdir.New(), sftp.New(), s3.New())
	if err != nil {
		return err
	}
	// And a git repository, which holds sync documents and fleet rows and
	// never backups, so only the object half reaches it (RFC 0069).
	objects, err := target.NewObjects(targets, gitrepo.New())
	if err != nil {
		return err
	}

	deps = &ops.Deps{
		Paths:         paths,
		State:         stateStore,
		Locker:        locker,
		EngineUser:    engineUser,
		DiskEncrypted: diskEncrypted,
		RunDirWriters: runDirWriters(runner),
		InitrdNetwork: initrdNetwork(runner),
		EngineCLI:     engineCLI,
		// The same constructor, for the installations this command is
		// not pointed at. `ls` derives one layout per product it finds
		// on the machine, so the set is not known here -- but the
		// adapter still is, which is the whole rule this file keeps.
		StateFor: func(p domain.Paths) ports.StateStore { return state.New(p) },
		// And their locks, for the one command that holds all of them.
		LockerFor: func(p domain.Paths) ports.Locker { return lock.ForLayout(p) },
		// And their supervisors, for the catch-up that command runs.
		SupervisorFor: func(p domain.Paths) ports.Supervisor { return newSupervisor(runner, p) },
		Runtime:       runtime,
		Runtimes:      runtimes,
		// Every adapter, whichever this host drives, for the platforms
		// each runs on: `init` counts by them (RFC 0084 decision 12).
		KnownRuntimes: a.bundleRuntimes,
		Secrets:       secrets,
		Source:        sources,
		Targets:       targets,
		// The same registry again, seen through the half of it that
		// holds things which are not backups, with the stores that hold
		// nothing else. Two fields, because a build that pushes backups
		// and not attestations is a decision somebody could want to make.
		Objects: objects,
		// All three, always. The checksum verifier answers "is this the
		// artifact I was told to expect"; minisign answers "did a key
		// this machine trusts publish it"; ML-DSA asks the same of a
		// post-quantum key, beside minisign and never instead (RFC 0078
		// row 2). A build with only the first could not make
		// require_signature mean anything.
		Verifier: verify.NewChain(checksum.New(), minisign.New(), mldsa.New()),
		// This machine's own key, which is a different thing from the
		// verifier above it despite the shared format: that one checks
		// a vendor's signature over a release, and this one signs
		// statements about this installation. RFC 0028 §2.
		Signer:         signminisign.New(paths.SigningKeyFile(), paths.Product),
		SuiteSigner:    signmldsa.New(paths.SigningKeyPQFile(), domain.SuiteMLDSA65),
		Checker:        mldsa.NewChecker(signminisign.NewChecker()),
		Hints:          dnshint.New(),
		Renderer:       gotemplate.New(),
		Supervisor:     newSupervisor(runner, paths),
		Hooks:          hookRunner,
		Tools:          toolRegistry,
		Bus:            bus,
		ManagerPath:    systemd.ManagerPath(),
		ManagerVersion: parseBuildVersion(a.Build.Version),
		ManagerFeed:    managerfeed.New(),
		// The only key a self-update trusts is the one compiled in.
		ManagerUnpacker: signed.New(runner),
		Redactor:        redactor,
		TargetPrefix:    a.Flags.root,
		// What the CLI found on the machine and whether the operator
		// named one, so a lookup that comes back empty can say which of
		// several situations it is in.
		MachineProducts: a.machineProducts,
		ProductNamed:    a.installationChosen(),
	}

	// Before anything below copies Runtime: the adapter is the one the
	// installation records, or the default with none yet.
	deps.SelectRuntime(ctx)

	// Notification targets live in the installation, which does not exist
	// during `init`, so this is best-effort and lazy in the same sense the
	// backup engine is. No installation, no targets, or a target that will
	// not resolve all leave Notifier nil -- and ops.notify's nil check is
	// then the path every installation that asked for nothing exercises.
	if inst, err := stateStore.LoadInstallation(ctx); err == nil {
		deps.Notifier = a.buildNotifiers(ctx, inst, secrets)
	}

	deps.Health = waiter
	deps.Engine = engine.New(stateStore, bus)

	// The backup engine needs a release and an installation, which do not
	// exist during `init`. It is attached lazily by the commands that need
	// it, so `init` and `doctor` on a bare machine still work.
	a.Deps = deps
	return nil
}

// VolumeHelperImageEnv names an image to read and write volumes through,
// instead of the digest-pinned busybox the manager defaults to.
//
// For the operator whose registry does not carry busybox, or whose air-gapped
// mirror carries something else. Any image with a POSIX `tar`, `du` and `sh`
// will do. Empty or unset means the default.
const VolumeHelperImageEnv = "MORZER_VOLUME_HELPER_IMAGE"

// ProductEnv selects an installation for a shell session.
//
// Below both flags and above discovery: `--product` and `--config` override it,
// which is what makes it usable in the case it exists for -- a session pinned to
// one installation where a single command needs another. It reaches nothing that
// is not this process: the generated systemd units pass --config, which outranks
// it, so setting it globally does not redirect anybody's timers.
//
// Deliberately not a `morzer use` that writes a selection to disk. That is
// kubectl's context, and its failure mode is why operators wrap kubectl in
// scripts that print the context in the prompt: a mutable global that decides
// which deployment a destructive command hits. A variable dies with the shell
// that set it.
const ProductEnv = "MORZER_PRODUCT"

// backupEngineOption adjusts how the backup adapter is wired.
//
// Variadic rather than a parameter, because a dozen commands attach the engine
// and exactly one of them -- `morzer backup` -- has anything to say about it.
type backupEngineOption func(*hookbackup.Config)

// withDowntime decides whether the backup may stop services to read a volume
// the release has not declared safe to read live.
func withDowntime(allowed bool) backupEngineOption {
	return func(cfg *hookbackup.Config) { cfg.AllowDowntime = allowed }
}

// movesVolumeData reports whether the invoked command writes a backup or reads
// one back, and so must not run against an engine that has silently lost the
// ability to do either.
//
// Keyed on the invoked command path rather than on an option the caller passes.
// A dozen commands attach the engine and every one of them that must stay
// tolerant already discards the error with `_ =`, so a new parameter would mean
// editing all of them to say "no change" -- and the two that must not proceed
// would be the two easiest to forget the day a thirteenth caller is added.
// Naming them in one place is the smaller change and the one that stays true.
func movesVolumeData(commandPath string) bool {
	// The path is "<root> <command> [subcommand...]". `backup` on its own
	// is the command that takes a backup; `backup list`, `backup verify`,
	// `backup fetch` and the rest only read, and are meant to work on an
	// installation too broken to resolve.
	parts := strings.Fields(commandPath)
	// `installation remove` attaches a backup engine only for --backup,
	// which takes the backup `morzer backup` takes.
	if len(parts) == 3 && parts[1] == "installation" && parts[2] == "remove" {
		return true
	}
	if len(parts) != 2 {
		return false
	}
	switch parts[1] {
	case "backup", "restore":
		return true
	case "update":
		// `update` takes the pre-update backup, and that one matters
		// most of all: it is what a rollback restores from when the new
		// release turns out to be wrong. A silently volume-less copy
		// there is a rollback that returns the database and none of the
		// files, discovered at the worst moment.
		//
		// `rollback` is deliberately absent -- it only lists backups to
		// name one in a refusal, and must keep working on exactly the
		// broken installation this guards against.
		return true
	default:
		return false
	}
}

// attachBackupEngine wires the backup adapter once a release is known.
func (a *App) attachBackupEngine(ctx context.Context, opts ...backupEngineOption) error {
	d := a.Deps

	inst, err := d.State.LoadInstallation(ctx)
	if err != nil {
		return err
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return err
	}
	if current.IsZero() {
		return domain.InstallationError(domain.ErrReleaseNotFound,
			"no release is installed").
			WithHint("install one with `morzer update <bundle>`")
	}
	rel, err := release.Load(current.Root)
	if err != nil {
		return err
	}

	// The runtime, so a backup can read the project's named volumes and a
	// restore can write them back.
	//
	// A project configuration that will not assemble -- a parameter the
	// release no longer declares, a profile with no Compose file -- leaves
	// two choices, and which is right depends on what is about to happen.
	// Handing the engine no runtime disables volume capture entirely and
	// says nothing: a release with a backup hook would then produce a backup
	// holding that hook's database dump, none of the project's named
	// volumes, and a success message. The operator finds out during a
	// restore, which is the one moment nothing can be done about it.
	//
	// So the two commands that move volume data refuse, carrying the
	// configuration error that caused it. Everything else stays tolerant,
	// because a configuration that will not resolve is exactly when `backup
	// list`, `doctor` and `status` have to keep answering -- doctor reports
	// this same failure by name in backup.volume-coverage.
	runtimeConfig, cfgErr := d.RuntimeConfigFor(rel, inst)
	runtime := d.Runtime
	if cfgErr != nil {
		if movesVolumeData(a.command) || a.returnsData {
			return cfgErr
		}
		runtime = nil
	}

	cfg := hookbackup.Config{
		Hooks:          d.Hooks,
		Release:        rel,
		Installation:   inst,
		Paths:          d.Paths,
		ManagerVersion: a.Build.Version,

		Runtime:       runtime,
		RuntimeConfig: runtimeConfig,

		// The default, and the safe one: an undeclared volume is
		// captured with its services stopped rather than skipped. See
		// `morzer backup --no-downtime` for the other choice.
		AllowDowntime: true,

		// The identity document the backup carries, built by the same
		// function `installation export` uses. One producer, which is
		// the whole point: the backup used to copy the operator-facing
		// installation.yaml, and `doctor` ships a check for that file
		// disagreeing with the authoritative state.
		Export: func(ctx context.Context) (domain.InstallationExport, bool, error) {
			return ops.ExportForBackup(ctx, d)
		},

		// A backup is encrypted to whoever can already read this
		// deployment's secrets -- this machine's key plus whatever
		// offline and operator keys have been added.
		Recipients: func(ctx context.Context) ([]string, error) {
			return ops.BackupRecipients(ctx, d)
		},
	}

	for _, opt := range opts {
		opt(&cfg)
	}

	d.Backup = hookbackup.New(cfg)
	return nil
}

// chosenProduct is the product the operator named, or "" when nobody did. The
// paths fall back to a placeholder then, which names no installation's backups
// on a target (.telltale/specs/0062-backups-of-each-installation-under-a-prefix-of-its-own/phases/p1.yaml). When somebody did, it is the product the
// paths resolved to, so --config wins over MORZER_PRODUCT here as it does
// there.
func (a *App) chosenProduct() string {
	if !a.installationChosen() {
		return ""
	}
	return a.Deps.Paths.Product
}

// installationChosen reports whether the operator said which installation this
// command means, by any of the three documented routes.
//
// One reader for the three, because the question the refusal asks is "did
// anybody choose", not "which flag was passed" -- and a route left out of this
// answer is a session that selected an installation and is then told to select
// one.
func (a *App) installationChosen() bool {
	return a.Flags.product != "" || a.Flags.configDir != "" || os.Getenv(ProductEnv) != ""
}

// resolvePaths determines the on-disk layout.
//
// The product name comes from the installation when one exists, from --product
// otherwise. That ordering matters: a machine with an installation must not
// have its paths changed by a mistyped flag.
func (a *App) resolvePaths(ctx context.Context) (domain.Paths, error) {
	if a.Flags.configDir != "" {
		return a.pathsFromConfig()
	}

	product, fromEnv := a.Flags.product, false
	if product == "" {
		// An environment variable a flag overrides is the ordinary
		// shape, and it is not in the --product/--config exclusion:
		// refusing it there would make the variable useless in exactly
		// the case it exists for -- a shell session pinned to one
		// installation where a single command needs another.
		product, fromEnv = os.Getenv(ProductEnv), os.Getenv(ProductEnv) != ""
	}

	// Recorded whether or not it is used, because the *number* of
	// installations is what makes an unfound one ambiguous rather than
	// absent, and the lifecycle layer is where that difference is reported
	// (ops.Deps.MachineProducts). The --config branch above records it too,
	// against the root it derives: both flags name an installation, so both
	// must be able to say what the machine has when it does not have that
	// one.
	root := a.Flags.root
	user := root == "" && a.managesUserTree()
	if user {
		root = userTree()
	}
	// The machine's root when no flag names one: "" on Linux and a Mac,
	// %ProgramData%\morzer on Windows, where "" would read \etc on the
	// current drive.
	a.discoverProducts(cmp.Or(root, domain.MachineRoot()))

	if product == "" && len(a.machineProducts) == 1 {
		// Exactly one, or the operator must say which: guessing between
		// two installations is how a command acts on the wrong
		// deployment.
		product = a.machineProducts[0]
	}
	if product == "" {
		// No installation to name, or more than one and no flag. A
		// placeholder keeps `init`, `version` and `release verify`
		// working -- they touch no installation, and refusing them here
		// would make an ambiguous machine unable to run the commands
		// that would resolve the ambiguity. A command that does need one
		// fails when it reads it, with the alternatives named.
		product = "morzer"
	}
	if err := domain.ValidateProductName(product); err != nil {
		if fromEnv {
			// Where it came from, because an operator who set the
			// variable in a profile weeks ago is otherwise told that
			// a name they did not type on this command line is
			// invalid.
			return domain.Paths{}, domain.AsError(err).
				WithHint("%s names %q; unset it, or pass --product",
					ProductEnv, product)
		}
		return domain.Paths{}, err
	}

	switch {
	case user:
		return userPaths(product)
	case root != "":
		return domain.PathsUnder(root, product), nil
	}
	return domain.DefaultPaths(product), nil
}

// managesUserTree reports whether a command no flag points at manages the user
// layout: run by anyone but root, when the user's tree holds an installation or
// the command is `init` (RFC 0023 row 31). A tree that cannot be read, or that
// holds a directory that cannot be, counts as holding one, so discovery
// reports why rather than the system layout being managed instead.
func (a *App) managesUserTree() bool {
	tree := userTree()
	if tree == "" {
		return false
	}
	if a.command == "morzer init" {
		return true
	}
	inv, err := ops.DiscoverProducts(tree)
	return err != nil || len(inv.Products) > 0 || len(inv.Undecidable) > 0
}

// pathsFromConfig derives the layout from an explicit installation.yaml.
//
// The file itself is a report rather than a control -- nothing reads it back --
// so what --config selects is the *layout it sits in*: /etc/<product> names the
// product, and whatever precedes it is the root. That is exactly what the
// generated systemd units pass, and until now the flag was parsed and
// discarded: a unit naming one installation ran against whichever one discovery
// happened to find, and exited 0 having managed the wrong deployment.
//
// A path that does not fit the layout is refused rather than guessed at. The
// manager owns four directories derived from one name; a lone file somewhere
// else does not tell it where the other three are.
func (a *App) pathsFromConfig() (domain.Paths, error) {
	path, err := filepath.Abs(a.Flags.configDir)
	if err != nil {
		return domain.Paths{}, domain.Usage("cannot resolve --config %q", a.Flags.configDir)
	}

	const wrongShape = "--config names the installation file inside the layout, " +
		"e.g. /etc/demo/installation.yaml. Use --root to relocate the layout itself."

	if filepath.Base(path) != domain.InstallationFileName {
		return domain.Paths{}, domain.Usage("--config must name a %s file", domain.InstallationFileName).
			WithHint("%s", wrongShape)
	}

	etcProduct := filepath.Dir(path)
	product := filepath.Base(etcProduct)
	etc := filepath.Dir(etcProduct)
	if filepath.Base(etc) != "etc" {
		return domain.Paths{}, domain.Usage("--config %q is not inside an etc/<product> directory", path).
			WithHint("%s", wrongShape)
	}
	if err := domain.ValidateProductName(product); err != nil {
		return domain.Paths{}, err
	}

	root := filepath.Dir(etc)
	if root == string(filepath.Separator) {
		root = ""
	}

	// Two flags naming different deployments is a question, not something
	// to resolve by precedence: whichever one lost would be acted on
	// silently.
	if a.Flags.product != "" && a.Flags.product != product {
		return domain.Paths{}, domain.Usage(
			"--product %s and --config %s name different installations",
			a.Flags.product, path).
			WithHint("pass one or the other")
	}
	if a.Flags.root != "" {
		// Normalised on both sides: --root / and a config under /etc are
		// the same layout, and the empty root above is how that layout
		// is spelled here.
		given, err := filepath.Abs(a.Flags.root)
		if err != nil || filepath.Clean("/"+given) != filepath.Clean("/"+root) {
			return domain.Paths{}, domain.Usage(
				"--root %s and --config %s name different installations",
				a.Flags.root, path).
				WithHint("pass one or the other")
		}
	}

	// The same inventory the discovery branch records, against the root this
	// path sits in. Without it a --config naming an installation the machine
	// does not have was answered as a bare machine -- `morzer init` -- while
	// the identical --product was answered with the names it does have. The
	// systemd units pass --config, so the wrong half of that pair is the one
	// an operator reads after a unit fails.
	a.discoverProducts(root)

	switch {
	case root == "":
		return domain.DefaultPaths(product), nil
	case isUserTree(root):
		// What the user's own units pass. The tree is the user layout,
		// whose render directory is the user's tmpfs, not <tree>/run.
		return userPaths(product)
	}
	return domain.PathsUnder(root, product), nil
}

// confirmProductMatchesConfig refuses a command whose --config and whose
// command-local --product name different installations.
//
// The root's own --product is compared inside pathsFromConfig, during the
// persistent pre-run. A command with a --product of its own -- `init` has one,
// because it may learn the name from a bundle -- is parsed into a different
// variable and is not visible there, so `morzer --config /etc/demo/... init
// --product other` selected demo and then rewired to other.
func (a *App) confirmProductMatchesConfig(product string) error {
	if a.Flags.configDir == "" || product == "" {
		return nil
	}
	path, err := filepath.Abs(a.Flags.configDir)
	if err != nil {
		return domain.Usage("cannot resolve --config %q", a.Flags.configDir)
	}
	if named := filepath.Base(filepath.Dir(path)); named != product {
		return domain.Usage("--product %s and --config %s name different installations",
			product, path).
			WithHint("pass one or the other")
	}
	return nil
}

// discoverProducts records the machine's inventory, and why it is empty when
// nobody could take it.
//
// The enumeration itself belongs to the lifecycle layer, where `ls` reports it
// and where an unreadable /etc is an error rather than an empty machine. Path
// resolution cannot refuse on that half: it runs for every command, including
// the ones that touch no installation, so a /etc this process may not read must
// not stop `morzer version` from answering.
//
// So it is *held* rather than dropped, and confirmInstallationChosen is where it
// is asked -- at the one point that already knows whether this command is about
// an installation.
func (a *App) discoverProducts(root string) {
	inv, err := ops.DiscoverProducts(root)

	// Products only. A directory discovery could not open is not an
	// installation this command could act on either, and counting it would
	// tell an unprivileged operator that a machine with one deployment has
	// four -- `/etc` holds several root-only directories on any real host.
	// `morzer ls` is where they are reported.
	a.machineProducts, a.machineInventory = inv.Products, err
}

func parseBuildVersion(s string) domain.Version {
	v, err := domain.ParseVersion(s)
	if err != nil {
		// A dev build ("dev", "0.0.0-snapshot") is not a semantic
		// version. Reporting 0.0.0 keeps min_manager_version checks
		// conservative rather than crashing on startup.
		return domain.MustParseVersion("0.0.0")
	}
	return v
}

// operationOptions maps global flags onto lifecycle options.
func (a *App) operationOptions() ops.Options {
	return ops.Options{
		DryRun:  a.Flags.dryRun,
		Resume:  a.Flags.resume,
		Yes:     a.Flags.yes,
		Force:   a.Flags.force,
		Wait:    a.Flags.wait,
		Timeout: a.Flags.timeout,
	}
}

// finish records a command's result for the JSON envelope and prints the human
// summary.
func (a *App) finish(result ops.Result) {
	if a.json != nil {
		// Only when there is one. A command may have rendered its report
		// already -- `release verify` prints what it verified and then
		// finishes with a summary -- and an unconditional assignment
		// here replaced that payload with the nil of a Result that
		// carries only a sentence. The summary is narration; the report
		// is the answer, and narration must never outrank it.
		if result.Data != nil {
			a.jsonData = result.Data
		}
		if result.Record.ID != "" {
			rec := result.Record
			a.jsonRecord = &rec
		}
		if result.Facts != nil {
			a.json.SetFacts(result.Facts)
		}
		return
	}
	if result.Summary != "" && !a.Flags.quiet {
		fmt.Fprintf(a.Stream.Err, "\n%s\n", result.Summary)
	}
}

// rewireForProduct rebuilds the dependency graph for a named product.
//
// Adapters capture their paths at construction -- the secret store holds the
// path to the age identity, the state store holds the manager directory -- so
// a product name learned after the pre-run has to rebuild them rather than
// merely reassign Deps.Paths. Getting this wrong is silent and confusing: the
// paths look right in the struct while the adapters still read the old ones.
func (a *App) rewireForProduct(ctx context.Context, product string) error {
	if err := domain.ValidateProductName(product); err != nil {
		return err
	}
	return a.wireAt(ctx, a.pathsFor(product), a.bus, a.redactor, a.log)
}

// pathsFor is the layout product's installation has: the one this command
// resolved, for another product.
func (a *App) pathsFor(product string) domain.Paths {
	return a.Deps.Paths.For(product)
}

// stateFor is product's state: the wired one for the product wired, and the one
// rewireForProduct would wire for another.
func (a *App) stateFor(product string) ports.StateStore {
	if product == a.Deps.Paths.Product {
		return a.Deps.State
	}
	return state.New(a.pathsFor(product))
}
