package ops

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
)

// ManagerCheck compares the running manager with the newest published one
// that carries an archive for this platform (RFC 0046 §5.1). `version --check
// --json` carries it, so the shape is stable.
type ManagerCheck struct {
	Running string `json:"running"`

	// Newest is the newest release that publishes an archive for this
	// platform: the one this manager can update to.
	Newest string `json:"newest"`

	// URL is the newest release's page, where its notes are.
	URL string `json:"url"`

	// DevBuild is a manager with no release version, which has nothing to
	// compare and is never outdated (decision 12).
	DevBuild bool `json:"dev_build"`

	// Outdated is a newer release published; any newer one counts
	// (decision 3).
	Outdated bool `json:"outdated"`

	// Supported is the running manager on the newest published release's
	// minor line, at or past its first release, which is what SECURITY.md
	// supports, whatever platforms that release carries an archive for. A
	// build ahead of that line is not a supported release.
	Supported bool `json:"supported"`

	// Upgrade is the command that moves this binary to the newest release,
	// present when it is outdated.
	Upgrade string `json:"upgrade,omitempty"`
}

// CheckManager asks the release feed for the newest manager this platform has
// an archive for and compares it with this one: a newer release without one is
// an upgrade the installer refuses. It needs no installation and no consent:
// callers that run unprompted check `manager.check` first.
func CheckManager(ctx context.Context, d *Deps) (ManagerCheck, error) {
	if d.ManagerFeed == nil {
		return ManagerCheck{}, domain.Internal(nil, "this build has no release feed to ask")
	}
	host := d.host()
	latest, newest, err := d.ManagerFeed.Newest(ctx, host.Platform, host.Architecture)
	if err != nil {
		return ManagerCheck{}, err
	}

	running := d.ManagerVersion
	out := ManagerCheck{
		Running: running.String(),
		Newest:  newest.Version.String(),
		URL:     newest.URL,
		// A dev or snapshot build reaches this layer as 0.0.0, which no
		// release is.
		DevBuild: !running.GreaterThan(domain.MustParseVersion("0.0.0")),
	}
	if out.DevBuild {
		return out, nil
	}
	out.Outdated = newest.Version.GreaterThan(running)
	// Against the newest release whatever it carries: one with no archive
	// for this platform still ships the fixes an older one lacks.
	line := latest.Version.MinorLine()
	out.Supported = running.MinorLine().Equal(line) && !running.LessThan(line)
	if out.Outdated {
		script, version, signed, dir, quote := "install.sh", " --version ", " --require-signature", " --dir ", domain.ShellQuote
		if d.platform() == "windows" {
			script, version, signed, dir, quote = "install.ps1", " -Version ", " -RequireSignature", " -Dir ", domain.PowerShellQuote
		}
		out.Upgrade = script + version + out.Newest + signed
		if d.ManagerPath != "" {
			out.Upgrade += dir + quote(filepath.Dir(d.ManagerPath))
			// install.ps1 writes morzer.exe alone, into a folder with no ;
			// or %: a manager it cannot replace is moved by its own
			// self-update, which keeps its name.
			if d.platform() == "windows" && orInstallPs1(filepath.Dir(d.ManagerPath), filepath.Base(d.ManagerPath)) == "" {
				out.Upgrade = "& " + domain.PowerShellQuote(d.ManagerPath) + " self-update --to " + out.Newest
			}
		}
	}
	return out, nil
}

// Summary is the one line that says where this manager stands.
func (c ManagerCheck) Summary() string {
	switch {
	case c.DevBuild:
		return fmt.Sprintf("a dev build, with no version to compare; %s is the newest release", c.Newest)
	case c.Running == c.Newest && !c.Supported:
		return fmt.Sprintf("%s is running and no longer supported; no newer release publishes an archive for this platform yet", c.Running)
	case c.Running == c.Newest:
		return fmt.Sprintf("%s is the newest release", c.Running)
	case !c.Outdated:
		return fmt.Sprintf("%s is ahead of the newest release, %s", c.Running, c.Newest)
	case c.Supported:
		return fmt.Sprintf("%s is running and still supported; %s is the newest release", c.Running, c.Newest)
	default:
		return fmt.Sprintf("%s is running and no longer supported; %s is the newest release", c.Running, c.Newest)
	}
}

// checkManagerVersion is `manager.version`: whether a newer manager is
// published, asked only when the installation consented with `manager.check`,
// because the scheduled `doctor` would otherwise contact GitHub unprompted.
func (d *Deps) checkManagerVersion(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "manager.version",
		Category:    preflight.CategoryManager,
		Description: "a newer manager is published",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			if !inst.Update.ManagerCheck {
				return preflight.OK("not checked: manager.check is off")
			}
			if d.ManagerFeed == nil {
				return preflight.OK("this build has no release feed to ask")
			}

			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			res, err := CheckManager(probeCtx, d)
			if err != nil {
				// Never "up to date": an operator would act on an
				// answer nobody gave.
				return preflight.Warn("run `morzer version --check` for the detail",
					"cannot check for a newer manager: %s", domain.AsError(err).Message)
			}
			if res.Outdated {
				return preflight.Warn("upgrade with "+res.Upgrade, "%s", res.Summary())
			}
			return preflight.OK("%s", res.Summary())
		},
	}
}

// checkManagerBinary is `manager.binary`: whether the binary the installed
// units run is one only root can replace. They run it as root, so a copy another
// user could swap is a way to root at the next timer tick. Fatal, and only in
// the production layout, as the refusal to write such a unit is.
func (d *Deps) checkUnitsManagerBinary(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "manager.binary",
		Category:    preflight.CategoryManager,
		Description: "only root can replace the manager the units run",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			// A user's manager may not answer this shell and still run
			// the units it has at its next start, so a user installation's
			// are read whatever Available says.
			if !d.unitsRun() || d.Supervisor == nil || (!d.Paths.UserLayout() && !d.Supervisor.Available(ctx)) {
				return preflight.OK("no systemd units to check")
			}
			paths, err := d.Supervisor.UnitsManagerPaths(ctx, inst.Product)
			if err != nil {
				// Unknown is not safe: an unattended doctor would
				// pass a check it never made.
				return preflight.Fail("run `"+d.systemctl()+" cat` on the product's units",
					"cannot read the binary the units run: %s", domain.AsError(err).Message)
			}
			uid, user := d.unitUser()
			for _, path := range paths {
				who, err := d.replaceableByOthers(path, uid)
				if err != nil {
					return preflight.Fail("reinstall the manager, then run `init --repair` with it",
						"the units run %s, which cannot be checked: %s", path, domain.AsError(err).Message)
				}
				if who != "" {
					hint := d.managerInstallHint("run `init --repair`")
					if hint == "" {
						hint = fmt.Sprintf("install the manager where only root can replace it with "+
							"`curl -fsSL https://morzecrew.github.io/morzer/install.sh | sudo sh -s -- --version %s "+
							"--dir /usr/local/bin`, then run `sudo /usr/local/bin/morzer init --repair`", d.ManagerVersion)
					}
					return preflight.Fail(hint, "the units run %s as %s, and %s", path, user, who)
				}
			}
			if len(paths) == 0 {
				return preflight.OK("no units installed")
			}
			if user != "root" {
				return preflight.OK("only root and %s can replace %s", user, strings.Join(paths, ", "))
			}
			return preflight.OK("only root can replace %s", strings.Join(paths, ", "))
		},
	}
}
