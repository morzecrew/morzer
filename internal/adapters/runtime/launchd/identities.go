package launchd

import (
	"context"
	"errors"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

var (
	_ ports.HostReleaser     = (*Runtime)(nil)
	_ ports.HostSecretReader = (*Runtime)(nil)
)

// ReadsSecretsOnHost marks that each service opens its secret file on the
// host, as the user it runs as.
func (*Runtime) ReadsSecretsOnHost() {}

// dsclPath is the directory services command line, through which the adapter
// creates, marks and deletes a service's user and group (decision 19).
const dsclPath = "/usr/bin/dscl"

// mark is the attribute, on a user's or group's own record, that says the
// adapter created it: it lists the installations that name the identity,
// comma-separated, since an installation's name holds no comma
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, U7's second attempt).
const mark = "dsAttrTypeNative:dev.morzer.created"

// topID is the id an identity is created with, or the highest below it no
// user or group holds: below 500 is where macOS keeps its own.
const topID = 499

const (
	users  = "Users"
	groups = "Groups"
)

// directory is what the host's directory services hold: each user's and
// group's id, each user's primary group, and the installations in the mark
// of each that carries one.
type directory struct {
	ids     map[string]map[string]int
	primary map[string]int
	marks   map[string]map[string][]string
}

func (r *Runtime) dscl(ctx context.Context, args ...string) (string, error) {
	res, err := r.runner.Run(ctx, exec.Command{
		Argv:          append([]string{dsclPath, "."}, args...),
		Timeout:       30 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return "", domain.RuntimeError(err, "dscl %s failed", strings.Join(args, " "))
	}
	return res.Stdout, nil
}

// readDirectory lists each kind's ids and marks, a name and a value a line.
func (r *Runtime) readDirectory(ctx context.Context) (directory, error) {
	d := directory{ids: map[string]map[string]int{}, marks: map[string]map[string][]string{}}
	for kind, attr := range map[string]string{users: "UniqueID", groups: "PrimaryGroupID"} {
		var err error
		if d.ids[kind], err = r.listIDs(ctx, kind, attr); err != nil {
			return directory{}, err
		}
		out, err := r.dscl(ctx, "-list", "/"+kind, mark)
		if err != nil {
			return directory{}, err
		}
		d.marks[kind] = map[string][]string{}
		for _, line := range strings.Split(out, "\n") {
			if f := strings.Fields(line); len(f) == 2 {
				d.marks[kind][f[0]] = strings.Split(f[1], ",")
			}
		}
	}
	var err error
	d.primary, err = r.listIDs(ctx, users, "PrimaryGroupID")
	return d, err
}

// listIDs is each record of kind holding attr, with attr's number.
func (r *Runtime) listIDs(ctx context.Context, kind, attr string) (map[string]int, error) {
	out, err := r.dscl(ctx, "-list", "/"+kind, attr)
	if err != nil {
		return nil, err
	}
	ids := map[string]int{}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) == 2 {
			if id, err := strconv.Atoi(f[1]); err == nil {
				ids[f[0]] = id
			}
		}
	}
	return ids, nil
}

// groupWithID is the name of the group whose id is gid, or "".
func (d directory) groupWithID(gid int) string {
	for name, id := range d.ids[groups] {
		if id == gid {
			return name
		}
	}
	return ""
}

// free is the highest id below topID no user or group holds, or 0.
func (d directory) free() int {
	used := map[int]bool{}
	for _, kind := range d.ids {
		for _, id := range kind {
			used[id] = true
		}
	}
	for id := topID; id > 0; id-- {
		if !used[id] {
			return id
		}
	}
	return 0
}

// identities gives each service of p the user and group it names (decision
// 19). One the host has without the mark is the host's own, and left as it
// is; one with the mark gains product in it. A missing one is created when
// create, its name beginning with an underscore, and refused otherwise.
// Without create it only refuses, as Validate does.
//
// A service that names no group runs as its user's primary group. A user
// created for one gets a group of its own name; one the adapter made before
// keeps its primary group, whose mark follows the user's whether or not the
// service names a group as well (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 19's entry from
// the review of #641).
func (r *Runtime) identities(ctx context.Context, product string, p nativeplan.Plan, create bool) error {
	if create {
		unlock, err := r.hostLock(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = unlock() }()
	}
	d, err := r.readDirectory(ctx)
	if err != nil {
		return err
	}
	for _, name := range slices.Sorted(maps.Keys(p.Services)) {
		s := p.Services[name]
		group := s.Group
		_, known := d.ids[users][s.User]
		var primary string
		if gid, ok := d.primary[s.User]; ok && d.marks[users][s.User] != nil {
			primary = d.groupWithID(gid)
		}
		if group == "" && strings.HasPrefix(s.User, "_") {
			group = primary
			if !known {
				group = s.User
			}
		}
		if primary != "" && primary != group {
			if err := r.identity(ctx, d, product, groups, primary, nil, create); err != nil {
				return err
			}
		}
		// The group first, since a user created takes its id.
		if group != "" {
			if err := r.identity(ctx, d, product, groups, group, nil, create); err != nil {
				return err
			}
		}
		attrs := []string{"UserShell", "/usr/bin/false", "NFSHomeDirectory", "/var/empty", "IsHidden", "1"}
		if gid, ok := d.ids[groups][group]; ok {
			attrs = append(attrs, "PrimaryGroupID", strconv.Itoa(gid))
		}
		if err := r.identity(ctx, d, product, users, s.User, attrs, create); err != nil {
			return err
		}
	}
	return nil
}

// identity gives one user or group; attrs are the pairs it is created with
// beside its id, name and password. The id is written last, so a record that
// holds one is complete, and one the mark is on but no id is one a creation
// left part way, finished as ours.
func (r *Runtime) identity(ctx context.Context, d directory, product, kind, name string, attrs []string, create bool) error {
	marked, isMarked := d.marks[kind][name]
	_, known := d.ids[kind][name]
	switch {
	case known && !isMarked:
		return nil
	case !isMarked && !strings.HasPrefix(name, "_"):
		return domain.ValidationError(nil, "the service %s %q does not exist on this host", noun(kind), name).
			WithHint("launchd creates a missing user or group only when its name begins with an underscore; "+
				"create %s, or name one that does", name)
	case !create, known && slices.Contains(marked, product):
		return nil
	}
	if !slices.Contains(marked, product) {
		marked = append(slices.Clone(marked), product)
	}
	record := "/" + kind + "/" + name
	var steps [][]string
	if !known {
		steps = append(steps, []string{"-create", record})
	}
	// The mark before the rest, so a creation that fails part way leaves
	// a record this adapter finishes, and removes.
	steps = append(steps, []string{"-create", record, mark, strings.Join(marked, ",")})
	id := d.ids[kind][name]
	if !known {
		if id = d.free(); id == 0 {
			return domain.RuntimeError(nil, "no id below 500 is free for the service %s %q", noun(kind), name)
		}
		idAttr := "UniqueID"
		if kind == groups {
			idAttr = "PrimaryGroupID"
		}
		pairs := append(append([]string{"RealName", "morzer service " + name, "Password", "*"}, attrs...), idAttr, strconv.Itoa(id))
		for i := 0; i+1 < len(pairs); i += 2 {
			steps = append(steps, []string{"-create", record, pairs[i], pairs[i+1]})
		}
	}
	for _, args := range steps {
		if _, err := r.dscl(ctx, args...); err != nil {
			return err
		}
	}
	d.ids[kind][name], d.marks[kind][name] = id, marked
	return nil
}

// hostLock holds the host's identities while they are read and changed, so
// two installations applying at once cannot give one free id to two of them,
// nor one's removal rewrite a mark another's Up is adding to. It locks the
// directory every installation's boot plists share, which leaves no file in
// it, and waits for another holder until ctx ends (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the
// unlisted entry from the review of #641).
func (r *Runtime) hostLock(ctx context.Context) (func() error, error) {
	if err := atomicfs.MkdirAll(r.daemonDir, 0o755); err != nil {
		return nil, err
	}
	for {
		unlock, err := lock.Directory(r.daemonDir)
		if !errors.Is(err, domain.ErrLocked) {
			return unlock, err
		}
		select {
		case <-ctx.Done():
			return nil, domain.Interrupted("waiting for another installation to finish with the host's users and groups")
		case <-time.After(r.poll):
		}
	}
}

// noun is "user" or "group".
func noun(kind string) string { return strings.ToLower(strings.TrimSuffix(kind, "s")) }

// ReleaseHost takes product off the mark of each user and group carrying it,
// and deletes one whose mark is then empty, users first, since a user's group
// may be among them (decision 19). An identity without the mark is the
// host's own and is never changed.
func (r *Runtime) ReleaseHost(ctx context.Context, product string) error {
	unlock, err := r.hostLock(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = unlock() }()
	if left, err := r.jobsLeft(ctx, product); err != nil || left {
		return err
	}
	d, err := r.readDirectory(ctx)
	if err != nil {
		return err
	}
	for _, kind := range []string{users, groups} {
		for _, name := range slices.Sorted(maps.Keys(d.marks[kind])) {
			marked := d.marks[kind][name]
			left := slices.DeleteFunc(slices.Clone(marked), func(s string) bool { return s == product })
			if len(left) == len(marked) {
				continue
			}
			args := []string{"-delete", "/" + kind + "/" + name}
			if len(left) > 0 {
				args = []string{"-create", "/" + kind + "/" + name, mark, strings.Join(left, ",")}
			}
			if _, err := r.dscl(ctx, args...); err != nil {
				return err
			}
		}
	}
	return nil
}

// jobsLeft says launchd holds, or loads at boot, a job of product's after an
// installation's own are down: another tree's, under --root or the machine's,
// whose services run as the users and groups the product's mark names (#857).
// A service's label is dev.morzer.<product>.<service>; the manager's own boot
// job, dev.morzer.<product>, runs as root and is no service's (#881).
func (r *Runtime) jobsLeft(ctx context.Context, product string) (bool, error) {
	prefix := labelPrefix + product + "."
	entries, err := os.ReadDir(r.daemonDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return false, domain.Internal(err, "cannot list %s", r.daemonDir)
	}
	for _, e := range entries {
		if label, ok := strings.CutSuffix(e.Name(), ".plist"); ok && strings.HasPrefix(label, prefix) {
			return true, nil
		}
	}
	labels, err := launchctl.New(r.runner, launchctl.Path).Labels(ctx)
	if err != nil {
		return false, err
	}
	return slices.ContainsFunc(labels, func(l string) bool { return strings.HasPrefix(l, prefix) }), nil
}
