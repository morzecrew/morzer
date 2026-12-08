package launchd

import (
	"context"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.HostChecker = (*Runtime)(nil)

// unread is the remedy when a check could not read what it checks: the
// release's files, which `release verify` reads, or launchd, which answers
// only root.
const unread = "`morzer release verify` names what is wrong with the release's files; launchctl answers only root"

// HostChecks are doctor's checks of what launchd needs of the host (decisions
// 26 and 27): each service's user and group exist, what the services run is
// there and replaceable by no other user, and no service is held disabled by
// the operator.
func (r *Runtime) HostChecks(cfg ports.RuntimeConfig, stopped bool) []ports.HostCheck {
	return []ports.HostCheck{
		{
			ID:          "launchd.identities",
			Description: "each service's user and group exist",
			Run:         func(ctx context.Context) (string, []string, string) { return r.checkIdentities(ctx, cfg) },
		},
		{
			ID:          "launchd.programs",
			Description: "what the services run is here, and no other user can replace it",
			Run:         func(ctx context.Context) (string, []string, string) { return r.checkPrograms(ctx, cfg) },
		},
		{
			ID:          "launchd.held",
			Description: "no service is held disabled",
			WarnOnly:    true,
			Run: func(ctx context.Context) (string, []string, string) {
				return r.checkHeld(ctx, cfg, stopped)
			},
		},
	}
}

func (r *Runtime) checkIdentities(ctx context.Context, cfg ports.RuntimeConfig) (string, []string, string) {
	p, err := r.plan(cfg)
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	var problems []string
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		if _, _, err := r.ids(ctx, s.User, s.Group); err != nil {
			problems = append(problems, fmt.Sprintf("service %s: %s", name, domain.AsError(err).Message))
		}
	}
	return fmt.Sprintf("%d service(s) have their user and group", len(p.Services)), problems,
		"`morzer apply` creates a missing user or group whose name begins with an underscore; create any other"
}

func (r *Runtime) checkPrograms(ctx context.Context, cfg ports.RuntimeConfig) (string, []string, string) {
	p, err := r.plan(cfg)
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	paths := r.installation(cfg)
	var problems []string
	for _, dir := range []string{imagesDir(paths), programsDir(paths)} {
		if _, err := os.Stat(dir); err == nil {
			problems = append(problems, replaceable(dir)...)
		}
	}
	store := nativepayload.New(imagesDir(paths))
	for _, image := range payloads(p) {
		if _, found, err := store.Lookup(image, cfg.Images[image], r.platform); err != nil || !found {
			problems = append(problems, fmt.Sprintf("image %s has no payload for %s/%s here",
				image, r.platform.OS, r.platform.Architecture))
		}
	}
	m := r.manager(cfg)
	installed, err := m.services()
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	for _, service := range slices.Sorted(maps.Keys(installed)) {
		program := m.read(service).Program
		if program == "" {
			problems = append(problems, fmt.Sprintf("service %s has no record of what it runs", service))
		} else if _, err := os.Stat(program); err != nil {
			problems = append(problems, fmt.Sprintf("service %s runs %s, which is gone", service, program))
		}
	}
	return "every program the services run is here, and the manager's alone", problems,
		"run `morzer apply`, which puts each back; a directory another user can write to is to be fixed by hand"
}

// shownUnder is how many of what is under a directory doctor names before
// it counts the rest.
const shownUnder = 10

// replaceable is why another user could replace path or what is under it:
// it, a directory above it or anything below it owned by neither root nor
// the manager, or writable by group or others without the sticky bit. A
// symbolic link is not followed; what it names is checked where it is.
func replaceable(path string) []string {
	var out []string
	euid := os.Geteuid()
	for dir := filepath.Clean(path); ; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return append(out, fmt.Sprintf("cannot read %s: %v", dir, err))
		}
		out = append(out, exposure(dir, info, euid)...)
		if dir == filepath.Dir(dir) {
			break
		}
	}
	var under []string
	err := filepath.WalkDir(path, func(p string, e fs.DirEntry, err error) error {
		if err != nil {
			under = append(under, fmt.Sprintf("cannot read %s: %v", p, err))
			return nil
		}
		if p == filepath.Clean(path) || e.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		info, err := e.Info()
		if err != nil {
			under = append(under, fmt.Sprintf("cannot read %s: %v", p, err))
			return nil
		}
		under = append(under, exposure(p, info, euid)...)
		return nil
	})
	if err != nil {
		under = append(under, fmt.Sprintf("cannot read %s: %v", path, err))
	}
	if len(under) > shownUnder {
		under = append(under[:shownUnder], fmt.Sprintf("and %d more under %s", len(under)-shownUnder, path))
	}
	return append(out, under...)
}

// exposure is why another user could replace path, from its info.
func exposure(path string, info fs.FileInfo, euid int) []string {
	var out []string
	if uid, _ := atomicfs.Owner(info); uid != 0 && uid != euid {
		out = append(out, fmt.Sprintf("%s is owned by uid %d", path, uid))
	}
	if info.Mode().Perm()&0o022 != 0 && info.Mode()&os.ModeSticky == 0 {
		out = append(out, fmt.Sprintf("%s is writable by %s", path, writers(info.Mode())))
	}
	return out
}

func writers(mode os.FileMode) string {
	var who []string
	if mode&0o020 != 0 {
		who = append(who, "its group")
	}
	if mode&0o002 != 0 {
		who = append(who, "every user")
	}
	return strings.Join(who, " and ")
}

func (r *Runtime) checkHeld(ctx context.Context, cfg ports.RuntimeConfig, stopped bool) (string, []string, string) {
	if stopped {
		return "the installation is stopped, so its services are held by morzer", nil, ""
	}
	m := r.manager(cfg)
	jobs, err := m.jobs(ctx)
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	var problems []string
	for _, j := range jobs {
		if j.Held {
			problems = append(problems, fmt.Sprintf("service %s is disabled (launchctl disable system/%s), "+
				"so apply leaves it as it is", j.Service, m.label(j.Service)))
		}
	}
	return "no service is held disabled", problems,
		"if it was not meant to stay down, `sudo launchctl enable system/<label>`, then `morzer apply`"
}
