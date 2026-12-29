package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	goruntime "runtime"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/internal/ui/tty"
)

// The setup screen's controller (spec 0083 §5.6). The answers become an argv
// from the allowlist's two setup commands, init and installation import (row
// 11), under the console's --root and never its --config: setup makes an
// installation, and --config names one that exists. The argv is reviewed with
// its own --dry-run and handed the terminal as any other command; init asks
// its trust question there itself (decision 17), and nothing secret is typed
// into the console (decision 3).

// setup is the setup screen's half, or none under --config.
func (c *consoleScopes) setup() tty.ConsoleSetup {
	if c.only != "" {
		return tty.ConsoleSetup{}
	}
	scope := c.rootArgs()
	return tty.ConsoleSetup{
		Release: func(_ context.Context, path string) (tty.SetupRelease, error) {
			// A local bundle only: a registry's is not fetched before
			// a review (p4#6).
			ref, err := ports.ParseRef(path)
			if err != nil || !ref.IsLocal() {
				return tty.SetupRelease{}, err
			}
			manifest, err := release.ManifestAt(ref.Location)
			if err != nil {
				return tty.SetupRelease{}, err
			}
			return tty.SetupRelease{
				Profiles: manifest.ProfileNamesOn(goruntime.GOOS),
				Runtimes: runtimesHere(manifest, goruntime.GOOS),
			}, nil
		},
		Runtimes: func(ctx context.Context) ([]ops.RuntimeFound, error) {
			return ops.RuntimesFound(ctx, c.machine), nil
		},
		Checks: func(ctx context.Context, a tty.SetupAnswers) ([]events.CheckResult, error) {
			return ops.InitToolChecks(ctx, c.machine, a.Init), nil
		},
		Action: func(a tty.SetupAnswers) (tty.ConsoleAction, error) {
			return setupAction(a, scope, c.machine.Paths)
		},
	}
}

// rootArgs is the console's --root, as setup's scope.
func (c *consoleScopes) rootArgs() []string {
	if c.app.Flags.root == "" {
		return nil
	}
	root, _ := filepath.Abs(c.app.Flags.root)
	return []string{"--root=" + root}
}

// setupAction is the command the answers make. Every value is in its flag's
// --flag=value word, and a path or an id after --, so an answer that starts
// with a dash stays a value.
func setupAction(a tty.SetupAnswers, scope []string, machine domain.Paths) (tty.ConsoleAction, error) {
	var (
		args            []string
		label, does, to string
	)
	if err := setupLogins(a); err != nil {
		return tty.ConsoleAction{}, err
	}
	switch a.Kind {
	case tty.SetupNew, tty.SetupJoin:
		if a.Init.Product != "" {
			if err := domain.ValidateProductName(a.Init.Product); err != nil {
				return tty.ConsoleAction{}, err
			}
		}
		to = a.Init.Product
		args = append([]string{"init"}, initArgs(a.Init)...)
		label = "set up " + a.Init.Product
		does = "creates " + a.Init.Product + " and stages its release, to start with apply"
	case tty.SetupExport:
		args = []string{"installation", "import", "--identity=" + a.Identity, "--", a.Export}
		label, does = "rebuild from "+filepath.Base(a.Export), "takes over the installation the export describes"
	case tty.SetupBackup:
		args = []string{"installation", "import", "--from-backup", "--identity=" + a.Identity}
		if a.Target != "" {
			args = append(args, "--target="+a.Target)
		}
		if a.CredentialsFile != "" {
			args = append(args, "--credentials-file="+a.CredentialsFile)
		}
		if a.Backup != "" {
			args = append(args, "--", a.Backup)
		}
		label, does = "rebuild from a backup", "takes over the installation the backup carries"
	default:
		return tty.ConsoleAction{}, errors.New("not a setup the console offers")
	}
	if machine.UserLayout() {
		// Without --root on Linux the tree follows the user, and the
		// review names it (decision 12).
		does += ", in your own tree, " + machine.Root()
	}
	action := tty.ConsoleAction{Label: label, Args: args, Line: commandLine(scope, args), Does: does, Setup: true}
	if setupNeedsSudo(machine.For(to)) {
		action.Sudo, action.Line = true, "sudo "+action.Line
	}
	return action, nil
}

// setupLogins refuses an address with a login in it: nothing secret is typed into the
// console (spec 0085 decision 2), and the command it builds would show it. Each says
// where the login goes instead, for ssh its key: no target logs in there by password.
func setupLogins(a tty.SetupAnswers) error {
	scheme := func(address string) string {
		s, _, _ := strings.Cut(strings.ToLower(address), ":")
		return s
	}
	login := func(address string) string {
		if strings.HasSuffix(scheme(address), "ssh") {
			return "the SSH private key and known_hosts"
		}
		return "it"
	}
	release := "a registry takes it from `docker login`"
	if scheme(a.Init.ReleasePath) == "https" {
		release = "give it to `morzer init` with --source-secret-file"
	}
	return cmp.Or(
		refuseLogin("the release's address", a.Init.ReleasePath, release),
		refuseLogin("the repository's address", a.Init.SyncTarget,
			"put "+login(a.Init.SyncTarget)+" in the secret sync.credentials names, once the installation exists"),
		refuseLogin("the target's address", a.Target, "put "+login(a.Target)+" in the credentials file"),
	)
}

// refuseLogin refuses a login in address. A user alone is one too, where a token can
// stand, but over ssh it is only a name. What may be a login in an address that does not
// parse is refused with it, `https:user:pass@host` and `user:pass@host` among them; a
// path like those is taken with ./ before it.
func refuseLogin(what, address, instead string) error {
	if ports.RedactRefCredentials(address) == ports.UnparseableRef {
		return domain.Usage("%s cannot be read, and may carry a login: write it without one, and %s", what, instead)
	}
	u, err := url.Parse(strings.TrimSpace(address))
	if err != nil || u.User == nil {
		return nil
	}
	if _, password := u.User.Password(); !password && strings.HasSuffix(u.Scheme, "ssh") {
		return nil
	}
	return domain.Usage("%s carries a login, which the command would show: leave it out, and %s", what, instead)
}

// setupNeedsSudo is decision 12 for an installation not made yet (p4#9): root
// the console does not have, in the system tree, where its user cannot write
// the nearest directory that exists on the way to the new var directory.
func setupNeedsSudo(paths domain.Paths) bool {
	if effectiveUID() == 0 || paths.UserLayout() {
		return false
	}
	for dir := paths.VarDir; ; dir = filepath.Dir(dir) {
		if _, err := os.Stat(dir); err == nil {
			return !writable(dir)
		}
		if dir == filepath.Dir(dir) {
			return true
		}
	}
}

// setupAllowed is the allowlist's two setup commands, and nothing that would
// name an installation the console's scope does not.
func setupAllowed(args []string) error {
	ok := len(args) > 0 && args[0] == "init" ||
		len(args) > 1 && args[0] == "installation" && args[1] == "import"
	for _, a := range args {
		if a == "--" {
			break
		}
		if strings.HasPrefix(a, "--config") || strings.HasPrefix(a, "--root") {
			ok = false
		}
	}
	if !ok {
		return fmt.Errorf("not run: `%s` is not a setup the console offers", strings.Join(args, " "))
	}
	return nil
}

// machineIdentity is what a setup was planned against: the installations on
// the machine, each by product and where it is.
func (c *consoleScopes) machineIdentity(ctx context.Context) (string, error) {
	entries, err := ops.ListInstallations(ctx, c.machine, ops.ListOptions{})
	if err != nil {
		return "", err
	}
	var out []string
	for _, e := range entries {
		out = append(out, e.Product+"@"+e.Path)
	}
	slices.Sort(out)
	return strings.Join(out, " "), nil
}

// reviewSetup is a setup's dry run, as the console's user.
func (c *consoleScopes) reviewSetup(ctx context.Context, exe string, action tty.ConsoleAction) (tty.ConsoleReview, error) {
	if err := setupAllowed(action.Args); err != nil {
		return tty.ConsoleReview{}, err
	}
	identity, err := c.machineIdentity(ctx)
	if err != nil {
		return tty.ConsoleReview{}, err
	}
	review, err := dryRun(ctx, exe, c.rootArgs(), action.Args, false)
	if err != nil {
		return tty.ConsoleReview{}, err
	}
	// An import's answers do not name its product, and its dry run does:
	// the line it reviews needs sudo where that product's tree needs root
	// (#777), and the hand-over asks again of the same product.
	if sudo := setupNeedsSudo(c.machine.Paths.For(setupProduct(action.Args, review.Product))); sudo != action.Sudo {
		action.Sudo, action.Line = sudo, commandLine(c.rootArgs(), action.Args)
		if sudo {
			action.Line = "sudo " + action.Line
		}
	}
	review.Action, review.Identity = action, identity
	return review, nil
}

// handOverSetup runs a reviewed setup when the machine is still the one it
// was planned against and whether it needs sudo has not changed.
func (c *consoleScopes) handOverSetup(ctx context.Context, exe string, review tty.ConsoleReview) (tty.HandOverCommand, error) {
	action := review.Action
	if err := setupAllowed(action.Args); err != nil {
		return nil, err
	}
	identity, err := c.machineIdentity(ctx)
	if err != nil {
		return nil, err
	}
	if identity != review.Identity {
		return nil, errors.New("not run: the installations on this machine changed since the review")
	}
	sudo := setupNeedsSudo(c.machine.Paths.For(setupProduct(action.Args, review.Product)))
	line := commandLine(c.rootArgs(), action.Args)
	if sudo {
		line = "sudo " + line
	}
	if line != action.Line {
		return nil, fmt.Errorf("not run: the command is now `%s`, not the one reviewed", line)
	}
	return &handOver{cmd: delegated(exe, c.rootArgs(), action.Args, sudo), line: line}, nil
}

// setupProduct is the product a setup makes: the one init names, or the one
// an import's dry run named, where it is a name init would take; else "",
// which holds the sudo check to the var directory every product shares.
func setupProduct(args []string, reviewed string) string {
	if p := productOf(args); p != "" {
		return p
	}
	if domain.ValidateProductName(reviewed) != nil {
		return ""
	}
	return reviewed
}

// productOf is the product an init names, "" for an import, whose product is
// the export's.
func productOf(args []string) string {
	for _, a := range args {
		if a == "--" {
			break
		}
		if p, ok := strings.CutPrefix(a, "--product="); ok {
			return p
		}
	}
	return ""
}

// runtimesHere are the runtimes a release runs on platform, as its runs_on
// says; where it runs none of them there, every one it declares, so the
// review shows init's refusal rather than a list of runtimes it never named.
func runtimesHere(m domain.Manifest, platform string) []string {
	names := m.DeclaredRuntimes().Names()
	here := slices.DeleteFunc(slices.Clone(names), func(n string) bool { return m.RuntimeRefusal(n, platform) != nil })
	if len(here) == 0 {
		return names
	}
	return here
}
