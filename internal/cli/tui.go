package cli

import (
	"context"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/spf13/cobra"

	"github.com/morzecrew/morzer/internal/cli/restart"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/ui"
	"github.com/morzecrew/morzer/internal/ui/theme"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// newTUICommand is `morzer tui`, the operator console of RFC 0073.
func newTUICommand(app *App) *cobra.Command {
	var rosterFile string
	cmd := &cobra.Command{
		Use:   "tui",
		Short: "Observe this machine's installations in an interactive console",
		Long: "Open a console that lists the installations on this machine and shows the one\n" +
			"chosen, or all of them: its status, services, releases, backups, activity,\n" +
			"configuration and sync, each read again on its own. Its logs (l), doctor (d)\n" +
			"and the fleet's rows on its targets (r on the Fleet tab) are read only when\n" +
			"asked for, the rows verified against the roster --expect names. `morzer` with\n" +
			"no command opens the same console at a terminal.\n\n" +
			"Its reads change nothing. Its buttons and Ctrl+P run a backup, a restart, an\n" +
			"update or a rollback for you: it shows the command's own --dry-run first, then\n" +
			"runs the command as you would type it, which takes the lock and journals, and\n" +
			"shows its steps as they run. h hides them, o shows them again, and the command\n" +
			"goes on if the console quits.\n\n" +
			"On a machine with no installation it opens on setting one up: init, or\n" +
			"installation import from an export or a backup, reviewed the same way and\n" +
			"handed the terminal. Ctrl+P offers it on any other machine.\n\n" +
			"It needs an interactive terminal, and is refused under --json, --plain, CI\n" +
			"and TERM=dumb. --product or --config chooses an installation first.",
		Example: "  morzer tui\n" +
			"  morzer --product example tui\n" +
			"  morzer tui --expect ./roster.yaml",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			app.consoleStarted = true
			roster, err := readRosterFile(rosterFile)
			if err != nil {
				return err
			}
			return app.console(cmd.Context(), roster)
		},
	}
	cmd.Flags().StringVar(&rosterFile, "expect", "",
		"roster of the installations, and the key each signs its row with, for the fleet panel")
	return cmd
}

// consoleApplies reports whether bare `morzer` opens the console, before the
// run's setup resolves its mode: under the conditions `morzer tui` refuses
// without, it falls back to help instead (RFC 0083 §5.1).
func (a *App) consoleApplies() bool {
	mode := ui.ResolveMode(ui.ModeOptions{
		JSON:   a.Flags.json,
		Plain:  a.Flags.plainOut,
		Quiet:  a.Flags.quiet,
		Stdout: a.Stream.Out,
		Stderr: a.Stream.Err,
	})
	return mode == ui.ModeRich && !a.Flags.quiet && ui.IsTerminal(a.Stream.In)
}

// console runs the console, after refusing every run it cannot draw on, as
// `status --watch` refuses them and for the same reasons (RFC 0073 decision 11).
func (a *App) console(ctx context.Context, roster domain.FleetRoster) error {
	// Read once, and unset, so a command the console starts never sees it
	// (spec 0085 row 35).
	at, err := a.runConsole(ctx, roster, restart.Take())
	if err != nil || at == "" {
		return err
	}
	// What the command closes on its way out, which the exec skips.
	a.closeSources()
	return restart.Into(at)
}

// runConsole is the console, ended: where to restart it, when the operator
// chose to restart into a newer morzer.
func (a *App) runConsole(ctx context.Context, roster domain.FleetRoster, resume string) (string, error) {
	if a.Mode == ui.ModeJSON {
		return "", domain.Usage("tui and --json cannot be combined").
			WithHint("the console is for a person; `morzer ls --json` and `morzer status --json` are the machine-readable reads")
	}
	// Keys as well as a screen: with input that is not a terminal, nothing
	// could move the console or end it with q.
	if !a.rich() || a.terminalInput() == nil {
		return "", domain.Usage("tui needs a terminal").
			WithHint("run `morzer ls` and `morzer status` for the same reports as plain text")
	}

	// A named installation that is not there is refused here, before the
	// screen is taken, with the error `status` gives for the same flag.
	selected := a.chosenProduct()
	if selected != "" {
		if exists, err := a.Deps.State.InstallationExists(ctx); err != nil || !exists {
			if _, statusErr := ops.GetStatus(ctx, a.Deps); statusErr != nil {
				return "", statusErr
			}
		}
	}

	a.plain.Mute()
	defer a.plain.Unmute()

	// Wiring a product logs, a notify target it dropped for one, and a line
	// written while the console has the terminal is drawn over it. The
	// console notifies nobody, so it reads with nothing logged; put back
	// after the scopes close, when no read can still be wiring.
	logger := a.log
	a.log = slog.New(slog.DiscardHandler)
	defer func() { a.log = logger }()

	themeFile := consoleThemeFile(a.Deps.Paths.Root())
	scopes := newConsoleScopes(a)
	scopes.roster = roster
	// Bubble Tea returns without waiting for the reads still out, and the
	// command then reads a.Deps on its way out (closeSources): no read may
	// swap it from here on.
	defer scopes.close()
	var restartAt string
	err := tty.Console(ctx, tty.ConsoleOptions{
		Output:  a.Stream.Err,
		Input:   a.terminalInput(),
		Theme:   a.theme(),
		Reads:   scopes.reads(),
		Act:     scopes.act(),
		Setup:   scopes.setup(),
		Select:  selected,
		Host:    consoleHost(a.Build.Version),
		Version: a.Build.Version,
		Path:    a.Deps.ManagerPath,
		Resume:  resume,
		Restart: func(at string) { restartAt = at },
		LoadTheme: func() (theme.ConsoleTheme, error) {
			return loadConsoleTheme(themeFile)
		},
		SaveTheme: func(t theme.ConsoleTheme) error { return saveConsoleTheme(themeFile, t) },
		LoadWidth: func() (tty.DetailWidth, error) { return loadDetailWidth(themeFile) },
		SaveWidth: func(w tty.DetailWidth) error { return saveDetailWidth(themeFile, w) },
		Editor:    scopes.editor(themeFile),
	})
	return restartAt, err
}

// consoleHost is the console's host strip: the machine's name, its OS and
// morzer's version, read once (RFC 0083 §5.3). A released version is `v` and
// its number, as the brand already names morzer (spec 0085 row 23).
func consoleHost(version string) []string {
	var out []string
	if h, err := os.Hostname(); err == nil && h != "" {
		out = append(out, h)
	}
	if osName := hostOSName(); osName != "" {
		out = append(out, osName)
	}
	if version != "" && version[0] >= '0' && version[0] <= '9' {
		version = "v" + version
	}
	if version != "" {
		out = append(out, version)
	}
	return out
}

// hostOSName is "ubuntu 24.04" from /etc/os-release, or the platform's name
// where there is none, as on a Mac.
func hostOSName() string {
	data, err := os.ReadFile("/etc/os-release")
	if err != nil {
		if runtime.GOOS == "darwin" {
			return "macos"
		}
		return runtime.GOOS
	}
	var id, version string
	for _, line := range strings.Split(string(data), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch v = strings.Trim(v, `"'`); k {
		case "ID":
			id = v
		case "VERSION_ID":
			version = v
		}
	}
	return strings.TrimSpace(id + " " + version)
}

// consoleScopes is the console's read adapter: one set of dependencies per
// installation, built once and read through from then on (RFC 0073 decision 5).
//
// Building is serial, because the only builder is wireAt and it assigns the
// App's own fields. Reading is not: a *ops.Deps, once built, is safe to read
// from several goroutines, and the console reads at most four things at once.
type consoleScopes struct {
	app     *App
	machine *ops.Deps
	// only is the installation --config named. The console shows it alone,
	// because a configuration outside the standard layout is a scope the
	// machine's listing may not find, and showing the machine instead would
	// widen what the operator asked for (RFC 0073 §5.1).
	only string
	// roster is what the fleet panel verifies rows against; empty, it says
	// it cannot authenticate any.
	roster domain.FleetRoster

	mu     sync.Mutex
	scopes map[string]*consoleScope
	closed bool

	// newer is the manager release this console's check found newer than
	// the one running, "" before one did: the allowlist offers self-update
	// to it alone (spec 0085 row 34).
	managerMu sync.Mutex
	newer     string

	// edited are the files an editor was given, each with its directory, until its
	// review is cancelled or its run has ended (spec 0087 row 27).
	editedMu   sync.Mutex
	edited     map[string]string
	editedGone bool
}

// checkManager asks whether a newer manager is published, as `version
// --check` does, and keeps what it found for the allowlist. Unasked, it asks
// only where an installation on this machine consented with manager.check,
// because the console would otherwise contact GitHub unprompted (spec 0046
// decision 2, spec 0085 row 34).
func (c *consoleScopes) checkManager(ctx context.Context, asked bool) (tty.ManagerFound, error) {
	found := c.managerConsent(ctx)
	if !asked && len(found.AskedBy) == 0 {
		found.NotAsked = true
		return found, nil
	}
	res, err := ops.CheckManager(ctx, c.machine)
	if err != nil {
		return found, err
	}
	if res.Outdated {
		found.Newer = res.Newest
	}
	c.managerMu.Lock()
	c.newer = found.Newer
	c.managerMu.Unlock()
	return found, nil
}

// managerConsent is the installations on this machine with manager.check on, those
// whose setting cannot be read, and whether there may be others; and with it on
// nowhere, the one to turn it on for, whose settings are read if any are.
func (c *consoleScopes) managerConsent(ctx context.Context) tty.ManagerFound {
	var found tty.ManagerFound
	if c.machine.StateFor == nil {
		return found
	}
	machine, whole := c.machinePaths(ctx)
	found.Partial = !whole
	var off []string
	for _, paths := range machine {
		switch inst, err := c.machine.StateFor(paths).LoadInstallation(ctx); {
		case err != nil:
			found.Unread = append(found.Unread, paths.Product)
		case inst.Update.ManagerCheck:
			found.AskedBy = append(found.AskedBy, paths.Product)
		default:
			off = append(off, paths.Product)
		}
	}
	if off = append(off, found.Unread...); len(off) > 0 && len(found.AskedBy) == 0 {
		found.TurnOn = off[0]
	}
	return found
}

// close waits for a build in progress and refuses every later one, so nothing
// swaps a.Deps once the console has returned. A build is local reads, so the
// wait is short.
func (c *consoleScopes) close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	c.removeEdited("")
}

// consoleScope is one installation's wiring, and the installation and current
// release it was wired from: "" for one that could not be read then.
type consoleScope struct {
	deps    *ops.Deps
	id      string
	release string
}

func newConsoleScopes(a *App) *consoleScopes {
	c := &consoleScopes{app: a, machine: a.Deps, scopes: map[string]*consoleScope{}}
	if a.Flags.configDir != "" {
		c.only = a.Deps.Paths.Product
	}
	return c
}

// onlyScope is the listing's row for product, or a row naming where its
// configuration is when the listing did not find it.
func onlyScope(entries []ops.InstallationEntry, product, etc string) []ops.InstallationEntry {
	for _, e := range entries {
		if e.Product == product {
			return []ops.InstallationEntry{e}
		}
	}
	return []ops.InstallationEntry{{Product: product, Path: etc}}
}

func (c *consoleScopes) reads() tty.ConsoleReads {
	return tty.ConsoleReads{
		Inventory: func(ctx context.Context) ([]ops.InstallationEntry, error) {
			entries, err := ops.ListInstallations(ctx, c.machine, ops.ListOptions{})
			if c.only == "" {
				return entries, err
			}
			// The listing only marks the named row, and it is the
			// machine's: one that fails leaves the row unmarked, and
			// the status read says what the installation's own state
			// is.
			return onlyScope(entries, c.only, c.machine.Paths.EtcDir), nil
		},
		// A row of the installations table, from the installation's
		// state and journal alone: no runtime, no backup target, so
		// every row can be read on every refresh (RFC 0083 decision 2).
		Summary: func(ctx context.Context, product string) (ops.Summary, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.Summary{}, err
			}
			sum, err := ops.Summarize(ctx, s.deps)
			if err == nil && sum.InstallationID != s.id {
				// Replaced under its name, as status finds it: the state
				// is read afresh, and what the console reads next, as its
				// logs, is read through the runtime wired here.
				_, err = c.scope(ctx, product, true)
			}
			return sum, err
		},
		Status: func(ctx context.Context, product string) (ops.Status, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.Status{}, err
			}
			status, err := ops.GetStatus(ctx, s.deps)
			if err == nil && (status.InstallationID != s.id || currentDigest(status) != s.release) {
				// Not what the scope was wired from: removed and
				// initialised again, unreadable then, or given another
				// release. The state is read afresh, but the runtime,
				// the notifiers and the backup engine status's last
				// backup comes from were chosen when the scope was
				// wired, so it is wired again and asked once more.
				if s, err = c.scope(ctx, product, true); err != nil {
					return ops.Status{}, err
				}
				status, err = ops.GetStatus(ctx, s.deps)
			}
			return status, err
		},
		Releases: func(ctx context.Context, product string) ([]ops.ReleaseEntry, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return nil, err
			}
			entries, err := ops.InstalledReleases(ctx, s.deps)
			if err != nil {
				return nil, err
			}
			return entries, ops.MarkOld(ctx, s.deps, entries)
		},
		Backups: func(ctx context.Context, product string) ([]ports.BackupRef, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return nil, err
			}
			engine, err := c.backupEngine(ctx, s)
			if err != nil {
				return nil, err
			}
			return engine.List(ctx)
		},
		History: func(ctx context.Context, product string) (ops.History, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.History{}, err
			}
			return ops.ListHistory(ctx, s.deps, defaultHistoryLimit)
		},
		Logs: func(ctx context.Context, product, service string) (string, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return "", err
			}
			var services []string
			if service != "" {
				services = []string{service}
			}
			return ops.LogTail(ctx, s.deps, defaultLogTail, services...)
		},
		Doctor: func(ctx context.Context, product string) (ops.DoctorReport, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.DoctorReport{}, err
			}
			// With the backup engine the scope was wired with, which
			// is wired again once a release lands (status's rewire).
			return ops.LocalDoctor(ctx, s.deps)
		},
		Config: func(ctx context.Context, product string) (tty.ConsoleConfig, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return tty.ConsoleConfig{}, err
			}
			var out tty.ConsoleConfig
			if out.Settings, err = ops.ListSettings(ctx, s.deps); err != nil {
				return out, err
			}
			out.Command = commandLine(c.scopeArgs()(product), []string{"config"})
			if needsSudo(s.deps.Paths) {
				out.Command = "sudo " + out.Command
			}
			// Its own error: with no release there are the settings still.
			out.Parameters, out.ParametersErr = ops.ConfigList(ctx, s.deps)
			return out, nil
		},
		Drift: func(ctx context.Context, product string) (ops.ConfigDiffReport, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.ConfigDiffReport{}, err
			}
			return ops.ConfigDiff(ctx, s.deps)
		},
		Sync: func(ctx context.Context, product string) (ops.SyncStatusReport, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.SyncStatusReport{}, err
			}
			return ops.SyncStatus(ctx, s.deps)
		},
		Unset: func(ctx context.Context, product string) ([]string, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return nil, err
			}
			return ops.UnsetSecrets(ctx, s.deps)
		},
		Manager: c.checkManager,
		// `fleet ls` with no target: the rows on this installation's own
		// targets, or its git sync repository when it has one, read with
		// its own stored credentials through the scope wired for it, and
		// verified against the roster (§5.9, §10). The release source,
		// whose credential lookup follows the App, is never touched.
		Fleet: func(ctx context.Context, product string) (ops.FleetReport, error) {
			s, err := c.scope(ctx, product, false)
			if err != nil {
				return ops.FleetReport{}, err
			}
			return ops.FleetList(ctx, s.deps, ops.FleetListOptions{Roster: c.roster})
		},
	}
}

// backupEngine attaches a backup engine for one backups read, as `backup list`
// does before every listing (RFC 0073 decision 22): attached once, an
// installation that had no release when it was first read would say so after
// its first release landed. Attached to a copy of the scope's dependencies, so
// a status read holding the scope never sees its engine replaced.
func (c *consoleScopes) backupEngine(ctx context.Context, s *consoleScope) (ports.BackupEngine, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil, context.Canceled
	}
	a := c.app
	saved := a.Deps
	defer func() { a.Deps = saved }()
	d := *s.deps
	a.Deps = &d
	if err := a.attachBackupEngine(ctx); err != nil {
		return nil, err
	}
	return d.Backup, nil
}

// scope returns product's dependencies, building them the first time and when
// rebuild says the installation behind the name changed.
func (c *consoleScopes) scope(ctx context.Context, product string, rebuild bool) (*consoleScope, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if s, ok := c.scopes[product]; ok && !rebuild {
		return s, nil
	}
	if c.closed {
		return nil, context.Canceled
	}

	// wireAt replaces a.Deps, and the command's own wiring is put back
	// after, so nothing else in this run reads an installation it did not
	// resolve.
	a := c.app
	saved := a.Deps
	defer func() { a.Deps = saved }()

	// What it is wired from, read before the wiring: an installation
	// replaced in between then differs from it at the next status read,
	// and is wired again, rather than its runtime being kept under the
	// replacement's ID.
	s := &consoleScope{}
	st := a.stateFor(product)
	if inst, err := st.LoadInstallation(ctx); err == nil {
		s.id = inst.ID
	}
	if current, err := st.CurrentRelease(ctx); err == nil {
		s.release = current.Digest
	}

	if err := a.rewireForProduct(ctx, product); err != nil {
		return nil, err
	}
	s.deps = a.Deps
	// Named by the inventory, so the several-installations refusal --
	// which is about an operator who named none -- does not apply.
	s.deps.ProductNamed = true
	// For status's last backup, as `status` attaches it, and tolerated as
	// `status` tolerates it. The backups panel attaches its own per read.
	_ = a.attachBackupEngine(ctx)
	c.scopes[product] = s
	return s, nil
}

// currentDigest is the release status found current, "" for none.
func currentDigest(s ops.Status) string {
	if s.CurrentRelease == nil {
		return ""
	}
	return s.CurrentRelease.Digest
}
