package launchd

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/adapters/launchctl"
	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// labelPrefix begins every label morzer writes, its own jobs' and a release's
// services' alike.
const labelPrefix = "dev.morzer."

// Label is a service's label. The dot after the installation is one no
// installation's name holds, so no service's label is another installation's,
// nor one of the supervisor's jobs (§5.5).
func Label(product, service string) string { return labelPrefix + product + "." + service }

// record is what the manager keeps beside a service's plist, for Installed
// to read back: the definition written, and the one last loaded (U3).
type record struct {
	Digest      string        `json:"digest"`
	DependsOn   []string      `json:"depends_on,omitempty"`
	StopTimeout time.Duration `json:"stop_timeout,omitempty"`
	// Kickstart says loading the plist does not run the service.
	Kickstart bool `json:"kickstart,omitempty"`
	// Loaded is the digest of the plist last bootstrapped. Missing, it is
	// empty, which restarts the service: a crash between a bootstrap and
	// this record costs one restart (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, U3).
	Loaded string `json:"loaded,omitempty"`
	// Program is the file the plist runs, which collection keeps while the
	// service is installed (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, row 41's departure).
	Program string `json:"program,omitempty"`
	// User and Group own the service's log, which a load creates again
	// when it is gone.
	User  string `json:"user,omitempty"`
	Group string `json:"group,omitempty"`
	// Plist is the digest of the plist Write wrote. One on disk that is not
	// it was edited, and the next Up writes it again (decision 26).
	Plist string `json:"plist,omitempty"`
	// StopDisabled says morzer's stop disabled the label, which the next Up
	// enables again; a label disabled without it is the operator's (#775).
	StopDisabled bool `json:"stop_disabled,omitempty"`
}

// manager is one installation's services under launchd (nativeplan.Manager).
// A plist launchd starts at boot is in daemonDir; every other is in ownDir,
// which launchd does not read at boot, beside each service's record
// (decision 28).
type manager struct {
	ctl       launchctl.Client
	product   string
	daemonDir string
	ownDir    string
	logDir    string

	// ids is the uid and gid a service's user and group are, to whom its
	// log file is given before it loads (U13).
	ids func(ctx context.Context, user, group string) (uid, gid int, err error)

	// poll is how often a bootout is asked after, and grace how long past
	// a service's stop timeout one may take.
	poll, grace time.Duration
}

var _ nativeplan.Manager = (*manager)(nil)

func (m *manager) label(service string) string { return Label(m.product, service) }

func (m *manager) bootPlist(service string) string {
	return filepath.Join(m.daemonDir, m.label(service)+".plist")
}

func (m *manager) ownPlist(service string) string {
	return filepath.Join(m.ownDir, m.label(service)+".plist")
}

func (m *manager) recordPath(service string) string {
	return filepath.Join(m.ownDir, m.label(service)+".json")
}

func (m *manager) logPath(service string) string {
	return filepath.Join(m.logDir, m.label(service)+".log")
}

// services is the installation's services, by the plists in either
// directory, each with whether launchd starts it at boot.
func (m *manager) services() (map[string]bool, error) {
	out := map[string]bool{}
	prefix := labelPrefix + m.product + "."
	for _, dir := range []string{m.ownDir, m.daemonDir} {
		entries, err := os.ReadDir(dir)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, domain.Internal(err, "cannot list %s", dir)
		}
		for _, e := range entries {
			core, ok := strings.CutSuffix(e.Name(), ".plist")
			if !ok {
				continue
			}
			service, ok := strings.CutPrefix(core, prefix)
			if !ok || service == "" || strings.Contains(service, ".") {
				continue
			}
			if dir == m.daemonDir {
				if _, held, err := m.holder(core, nil); err != nil {
					return nil, err
				} else if held {
					continue // another installation's (#857)
				}
			}
			out[service] = out[service] || dir == m.daemonDir
		}
	}
	return out, nil
}

// holder is the root of another installation's tree whose job launchd holds
// under label, as print reports it in props, or loads at boot, and false where
// none is: a tree under --root keeps the labels the machine's installation
// uses (#857). A plist in the directory every installation shares is told by
// the log it names, and a job loaded from elsewhere by its plist's path.
func (m *manager) holder(label string, props map[string]string) (string, bool, error) {
	boot := filepath.Join(m.daemonDir, label+".plist")
	data, err := os.ReadFile(boot) //nolint:gosec // a plist of a label morzer writes
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return "", false, domain.Internal(err, "cannot read %s", boot)
	}
	varDir := filepath.Dir(m.logDir)
	if root, ok := nativehost.Elsewhere(standardOut(data), varDir, m.product); ok {
		return root, true, nil
	}
	root, ok := nativehost.Elsewhere(props["path"], varDir, m.product)
	return root, ok, nil
}

// refuseHeld refuses, before anything is written, a service of p, or a label
// of extra, that launchd holds for another installation (#857).
func (m *manager) refuseHeld(ctx context.Context, p nativeplan.Plan, extra ...string) error {
	labels := make([]string, 0, len(p.Services)+len(extra))
	for _, service := range slices.Sorted(maps.Keys(p.Services)) {
		labels = append(labels, m.label(service))
	}
	for _, label := range append(labels, extra...) {
		props, _, err := m.ctl.Print(ctx, label)
		if err != nil {
			return err
		}
		root, held, err := m.holder(label, props)
		if err != nil {
			return err
		}
		if held {
			return nativehost.Held("launchd", label, root, m.product,
				"boot it out with `sudo launchctl bootout system/"+label+"` and delete its plist")
		}
	}
	return nil
}

// ProbeTrees refuses a tree whose product launchd runs, or loads at boot, for
// an installation in another tree: a label names the product alone, and so
// does the disable launchctl keeps for it, so the two trees would share both
// (#872). A job whose plist is in no tree, as one an operator loaded, is no
// other tree's.
func (r *Runtime) ProbeTrees(ctx context.Context, paths domain.Paths) error {
	if r.runner == nil {
		return nil
	}
	m := r.manager(ports.RuntimeConfig{Product: paths.Product})
	m.logDir = paths.LogsDir() // the tree asked about, which holder reads
	labels, err := r.productLabels(ctx, m.product)
	if err != nil {
		return err
	}
	for _, label := range labels {
		props, _, err := m.ctl.Print(ctx, label)
		if err != nil {
			return err
		}
		root, held, err := m.holder(label, props)
		if err != nil {
			return err
		}
		if held {
			return nativehost.Runs("launchd", label, root, m.product,
				"boot it out with `sudo launchctl bootout system/"+label+"` and delete its plist")
		}
	}
	return nil
}

// productLabels is each label of product's that launchd holds, or loads at
// boot from the directory every installation shares, sorted and once each.
func (r *Runtime) productLabels(ctx context.Context, product string) ([]string, error) {
	prefix := labelPrefix + product + "."
	entries, err := os.ReadDir(r.daemonDir)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, domain.Internal(err, "cannot list %s", r.daemonDir)
	}
	labels, err := launchctl.New(r.runner, launchctl.Path).Labels(ctx)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		if label, ok := strings.CutSuffix(e.Name(), ".plist"); ok {
			labels = append(labels, label)
		}
	}
	labels = slices.DeleteFunc(labels, func(l string) bool { return !strings.HasPrefix(l, prefix) })
	slices.Sort(labels)
	return slices.Compact(labels), nil
}

func (m *manager) read(service string) record {
	var r record
	if data, err := os.ReadFile(m.recordPath(service)); err == nil {
		_ = json.Unmarshal(data, &r) // one that does not read is empty, as missing
	}
	return r
}

func (m *manager) write(service string, r record) error {
	data, err := json.Marshal(r)
	if err != nil {
		return domain.Internal(err, "cannot encode service %q's record", service)
	}
	return atomicfs.WriteFile(m.recordPath(service), append(data, '\n'), 0o644)
}

// Installed reads each service's plist and record, and asks launchd whether
// it runs. A label disabled is held: an Up enables the labels morzer's stop
// disabled before it converges, so every disabled label it meets is the
// operator's (decision 27, #775).
func (m *manager) Installed(ctx context.Context) ([]nativeplan.Installed, error) {
	jobs, err := m.jobs(ctx)
	if err != nil || len(jobs) == 0 {
		return nil, err
	}
	out := make([]nativeplan.Installed, len(jobs))
	for i, j := range jobs {
		out[i] = j.Installed
	}
	return out, nil
}

// enableStopped enables each label morzer's stop disabled among the services
// in scope, then clears the mark, so a crash between the two costs an enable
// of an enabled label. One out of scope keeps its mark for a later Up.
func (m *manager) enableStopped(ctx context.Context, scope map[string]bool) error {
	services, err := m.services()
	if err != nil {
		return err
	}
	for _, service := range slices.Sorted(maps.Keys(services)) {
		r := m.read(service)
		if !r.StopDisabled || !scope[service] {
			continue
		}
		if err := m.ctl.Enable(ctx, m.label(service)); err != nil {
			return err
		}
		r.StopDisabled = false
		if err := m.write(service, r); err != nil {
			return err
		}
	}
	return nil
}

// job is an installed service with what launchd's `print` said of it.
type job struct {
	nativeplan.Installed
	props  map[string]string
	loaded bool
}

// jobs is each installed service, sorted, as launchd reports it.
func (m *manager) jobs(ctx context.Context) ([]job, error) {
	services, err := m.services()
	if err != nil || len(services) == 0 {
		return nil, err
	}
	disabled, err := m.ctl.Disabled(ctx)
	if err != nil {
		return nil, err
	}
	var out []job
	for _, service := range slices.Sorted(maps.Keys(services)) {
		r := m.read(service)
		props, loaded, err := m.ctl.Print(ctx, m.label(service))
		if err != nil {
			return nil, err
		}
		if _, held, err := m.holder(m.label(service), props); err != nil {
			return nil, err
		} else if held {
			continue // another installation's (#857)
		}
		i := nativeplan.Installed{
			Service: service, Digest: r.Digest, DependsOn: r.DependsOn,
			Running: loaded && props["state"] == "running",
			AtBoot:  services[service], Held: disabled[m.label(service)],
		}
		path := m.ownPlist(service)
		if i.AtBoot {
			path = m.bootPlist(service)
		}
		// Write records the program of every definition, which collection
		// reads, so a record naming none is not what Write wrote either.
		if data, err := os.ReadFile(path); err != nil || digest(data) != r.Plist || r.Program == "" { //nolint:gosec // a plist of the installation's own
			i.Digest = "" // not what Write wrote, so written again
		}
		if i.Running {
			i.Loaded = r.Loaded
		}
		out = append(out, job{Installed: i, props: props, loaded: loaded})
	}
	return out, nil
}

// Write replaces a service's plist, in the directory its kind says, and its
// record. A running service keeps the plist it was loaded from, and one moved
// between the two directories keeps running: launchd addresses a loaded job
// by its label (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 28's entries).
func (m *manager) Write(ctx context.Context, def nativeplan.Definition) error {
	log := m.logPath(def.Service)
	data, err := render(m.label(def.Service), log, log, def)
	if err != nil {
		return err
	}
	if err := m.logFile(ctx, def.User, def.Group, filepath.Base(log), false); err != nil {
		return err
	}
	to, other := m.ownPlist(def.Service), m.bootPlist(def.Service)
	if def.AtBoot {
		to, other = other, to
	}
	if err := atomicfs.WriteFile(to, data, 0o644); err != nil {
		return err
	}
	if err := os.Remove(other); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.Internal(err, "cannot remove %s", other)
	}
	r := m.read(def.Service)
	r.Digest, r.DependsOn, r.StopTimeout, r.Program = def.Digest, def.DependsOn, def.StopTimeout, def.Program
	r.User, r.Group, r.Plist = def.User, def.Group, digest(data)
	r.Kickstart = !startsAtLoad(def)
	return m.write(def.Service, r)
}

// logFile creates the log file name under the log directory, or keeps the
// one there, emptied when fresh, as user's and group's at 0600: launchd opens
// it as the service's user, so one it cannot open would keep the service from
// starting (U13).
func (m *manager) logFile(ctx context.Context, user, group, name string, fresh bool) error {
	uid, gid, err := m.ids(ctx, user, group)
	if err != nil {
		return err
	}
	if err := atomicfs.MkdirAll(m.logDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(m.logDir)
	if err != nil {
		return domain.Internal(err, "cannot open %s", m.logDir)
	}
	defer func() { _ = root.Close() }()
	path := filepath.Join(m.logDir, name)
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if fresh {
		flags = os.O_CREATE | os.O_WRONLY | os.O_TRUNC
	}
	f, err := root.OpenFile(name, flags, 0o600)
	if err != nil {
		return domain.Internal(err, "cannot create %s", path)
	}
	defer func() { _ = f.Close() }()
	if err := f.Chown(uid, gid); err != nil {
		return domain.Internal(err, "cannot give %s to %d:%d", path, uid, gid)
	}
	if err := f.Chmod(0o600); err != nil {
		return domain.Internal(err, "cannot set %s to 0600", path)
	}
	return nil
}

// Start loads a service that is not running, from the plist on disk.
func (m *manager) Start(ctx context.Context, service string) error { return m.load(ctx, service) }

// Restart loads the service's plist again: a bootout, a wait until launchd no
// longer has the label, and a bootstrap, since `kickstart -k` restarts a job
// with the definition launchd already holds (U12).
func (m *manager) Restart(ctx context.Context, service string) error { return m.load(ctx, service) }

// load bootstraps the service's plist, booting out what launchd holds under
// its label first and creating its log again if it is gone, kickstarts one
// that loading does not run, and records the digest it loaded.
func (m *manager) load(ctx context.Context, service string) error {
	r := m.read(service)
	if err := m.unload(ctx, service, r); err != nil {
		return err
	}
	if err := m.logFile(ctx, r.User, r.Group, filepath.Base(m.logPath(service)), false); err != nil {
		return err
	}
	path := m.bootPlist(service)
	if _, err := os.Stat(path); err != nil {
		path = m.ownPlist(service)
	}
	if err := m.ctl.Bootstrap(ctx, path); err != nil {
		return err
	}
	if r.Kickstart {
		if err := m.ctl.Kickstart(ctx, m.label(service), false); err != nil {
			return err
		}
	}
	r.Loaded = r.Digest
	return m.write(service, r)
}

// unload boots the service out, if launchd has it, and waits until launchd
// no longer does: bootout returns at once, and a bootstrap while the process
// is still exiting fails (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, the third spike).
func (m *manager) unload(ctx context.Context, service string, r record) error {
	return m.bootout(ctx, m.label(service), "service "+strconv.Quote(service), r.StopTimeout)
}

// bootout boots label out, if launchd has it, and waits until launchd no
// longer does, for at most timeout, or exitTimeOut when it is not above zero,
// and the grace after it.
func (m *manager) bootout(ctx context.Context, label, what string, timeout time.Duration) error {
	if _, loaded, err := m.ctl.Print(ctx, label); err != nil || !loaded {
		return err
	}
	if err := m.ctl.Bootout(ctx, label); err != nil {
		// Gone between the two calls is what was asked for.
		if _, loaded, perr := m.ctl.Print(ctx, label); perr != nil || loaded {
			return err
		}
		return nil
	}
	budget := timeout
	if budget <= 0 {
		budget = exitTimeOut
	}
	budget += m.grace
	wait, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	for {
		_, loaded, err := m.ctl.Print(wait, label)
		if err == nil && !loaded {
			return nil
		}
		if err != nil && wait.Err() == nil {
			return err
		}
		select {
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return domain.RuntimeError(nil, "%s did not stop within %s of its bootout", what, budget)
		case <-time.After(m.poll):
		}
	}
}

// Remove boots the service out, clears any disable on its label, and removes
// its plist and record. Its log file stays, for `installation remove` (U11).
func (m *manager) Remove(ctx context.Context, service string) error {
	if err := m.unload(ctx, service, m.read(service)); err != nil {
		return err
	}
	if err := m.ctl.Enable(ctx, m.label(service)); err != nil {
		return err
	}
	for _, path := range []string{m.bootPlist(service), m.ownPlist(service), m.recordPath(service)} {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.Internal(err, "cannot remove %s", path)
		}
	}
	return nil
}
