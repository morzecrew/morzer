package scm

import (
	"context"
	"fmt"
	"os"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.HostChecker = (*Runtime)(nil)

// unread is the remedy when a check could not read what it checks.
const unread = "`morzer release verify` names what is wrong with the release's files; SCM answers only an elevated prompt"

// HostChecks are doctor's checks of what scm needs of the host (rows 26, 27,
// 118): what the services run is here, each service's own account is in the
// installation's group, which reads the secrets that name no service, and no
// service is held disabled by the operator. Who can replace it is the machine tree's check, which every
// elevated command runs first (RFC 0079 decision 32).
func (r *Runtime) HostChecks(cfg ports.RuntimeConfig, stopped bool) []ports.HostCheck {
	return []ports.HostCheck{
		{
			ID:          "scm.programs",
			Description: "what the services run is here",
			Run:         func(context.Context) (string, []string, string) { return r.checkPrograms(cfg) },
		},
		{
			ID:          "scm.accounts",
			Description: "each service's account is in the installation's group",
			Run:         func(context.Context) (string, []string, string) { return r.checkAccounts(cfg, stopped) },
		},
		{
			ID:          "scm.held",
			Description: "no service is held disabled",
			WarnOnly:    true,
			Run:         func(context.Context) (string, []string, string) { return r.checkHeld(cfg, stopped) },
		},
	}
}

func (r *Runtime) checkPrograms(cfg ports.RuntimeConfig) (string, []string, string) {
	if err := r.onWindows(); err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	p, err := r.plan(cfg)
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	var problems []string
	store := nativepayload.New(nativehost.ImagesDir(r.installation(cfg)))
	for _, image := range nativehost.Payloads(p) {
		if _, found, err := store.Lookup(image, cfg.Images[image], r.platform); err != nil || !found {
			problems = append(problems, fmt.Sprintf("image %s has no payload for %s/%s here",
				image, r.platform.OS, r.platform.Architecture))
		}
	}
	m := r.manager(cfg)
	units, err := m.units()
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	for _, u := range units {
		rec := m.read(u.Service)
		switch {
		case rec.Program == "":
			problems = append(problems, fmt.Sprintf("service %s has no record of what it runs", u.Service))
		case !exists(rec.Program):
			problems = append(problems, fmt.Sprintf("service %s runs %s, which is gone", u.Service, rec.Program))
		case !exists(rec.Runner):
			problems = append(problems, fmt.Sprintf("service %s is run by %s, which is gone", u.Service, rec.Runner))
		}
	}
	return "every program the services run is here", problems, "run `morzer apply`, which puts each back"
}

// checkAccounts fails while the installation's group is gone, or a
// service's own account is out of it: the service then reads no secret that
// names no service. A LocalSystem service joins no group (row 118).
func (r *Runtime) checkAccounts(cfg ports.RuntimeConfig, stopped bool) (string, []string, string) {
	if err := r.onWindows(); err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	m := r.manager(cfg)
	units, err := m.units()
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	group := groupName(m.product)
	// apply is refused while the installation is stopped; start is the way
	// back, and puts the accounts back as apply does.
	remedy := "run `morzer apply`, which makes the group again and puts each account back in it"
	if stopped {
		remedy = "run `morzer start`, which makes the group again and puts each account back in it"
	}
	var problems []string
	found := false
	for _, u := range units {
		if rec := m.read(u.Service); rec.Account != "" || rec.Program == "" {
			continue // LocalSystem, or never written
		}
		if !found {
			found = true
			sid, err := m.host.Group(group, false)
			if err != nil {
				e := domain.AsError(err)
				if e.Hint != "" {
					return "", []string{e.Message}, e.Hint // a group morzer did not create, named with its remedy
				}
				return "", []string{e.Message}, unread
			}
			if sid == "" {
				return "", []string{fmt.Sprintf("the group %s is gone, so services read no secret that names none", group)}, remedy
			}
		}
		in, err := m.host.Member(group, serviceSID(m.name(u.Service)))
		if err != nil {
			return "", []string{domain.AsError(err).Message}, unread
		}
		if !in {
			problems = append(problems, fmt.Sprintf("service %s's account is not in the group %s", u.Service, group))
		}
	}
	return "each service's account is in the group " + group, problems, remedy
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return path != "" && err == nil
}

func (r *Runtime) checkHeld(cfg ports.RuntimeConfig, stopped bool) (string, []string, string) {
	if stopped {
		return "the installation is stopped, so its services are held by morzer", nil, ""
	}
	if err := r.onWindows(); err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	m := r.manager(cfg)
	units, err := m.units()
	if err != nil {
		return "", []string{domain.AsError(err).Message}, unread
	}
	var problems []string
	for _, u := range units {
		if u.Held {
			problems = append(problems, fmt.Sprintf("service %s is disabled (Set-Service %s -StartupType Disabled), "+
				"so apply leaves it as it is", u.Service, m.name(u.Service)))
		}
	}
	return "no service is held disabled", problems,
		"if it was not meant to stay down, `Set-Service <name> -StartupType Manual`, then `morzer apply`"
}
