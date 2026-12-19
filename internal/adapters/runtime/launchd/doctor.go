package launchd

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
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
	for _, dir := range []string{nativehost.ImagesDir(paths), nativehost.ProgramsDir(paths)} {
		_, err := os.Stat(dir)
		switch {
		case err == nil:
			problems = append(problems, replaceable(dir)...)
		case !errors.Is(err, fs.ErrNotExist):
			problems = append(problems, fmt.Sprintf("cannot check %s: %v", dir, err))
		}
	}
	store := nativepayload.New(nativehost.ImagesDir(paths))
	for _, image := range nativehost.Payloads(p) {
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
		} else if who := judged(program); who != "" && !slices.Contains(problems, who) {
			problems = append(problems, who)
		}
	}
	return "every program the services run is here, and the manager's alone", problems,
		"run `morzer apply`, which puts each back; a directory another user can write to is to be fixed by hand"
}

// shownUnder is how many of what is under a directory doctor names before
// it counts the rest.
const shownUnder = 10

// replaceable is why another user could replace path or what is under it,
// each entry judged by atomicfs.ReplaceableByOthers, which reads a Mac's ACLs
// as well as owners and modes: path and every directory above it, then, when
// those are sound, each entry below it. A link below it is not followed: what
// a service runs is judged through its links by checkPrograms.
func replaceable(path string) []string {
	if who := judged(path); who != "" {
		return []string{who}
	}
	var under []string
	err := filepath.WalkDir(path, func(p string, e fs.DirEntry, err error) error {
		switch {
		case err != nil:
			under = append(under, fmt.Sprintf("cannot read %s: %v", p, err))
		case p != filepath.Clean(path) && e.Type()&fs.ModeSymlink == 0:
			if who := judged(p); who != "" {
				under = append(under, who)
			}
		}
		return nil
	})
	if err != nil {
		under = append(under, fmt.Sprintf("cannot read %s: %v", path, err))
	}
	if len(under) > shownUnder {
		under = append(under[:shownUnder], fmt.Sprintf("and %d more under %s", len(under)-shownUnder, path))
	}
	return under
}

// judged is why another user could replace path, or "".
func judged(path string) string {
	who, err := atomicfs.ReplaceableByOthers(path, os.Geteuid())
	if err != nil {
		return fmt.Sprintf("cannot read %s: %s", path, domain.AsError(err).Message)
	}
	return who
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
