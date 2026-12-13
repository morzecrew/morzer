package quadlet

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.NetworkInspector = (*Runtime)(nil)

// NetworkAttachments reports each container that is not one of the
// installation's services on a network the next Up re-creates: another
// installation's, one of no installation, or one of its own one-shots, which
// is on the network only while it runs and is never stopped under it. Podman
// refuses to remove a network a container is on, running or not (#477).
//
// Up re-creates every changed network whatever services it names, so the
// services are not read.
func (r *Runtime) NetworkAttachments(
	ctx context.Context, cfg ports.RuntimeConfig, _ []string,
) ([]ports.NetworkAttachment, error) {
	b, err := checkBundle(cfg)
	if err != nil {
		return nil, err
	}
	dir, err := r.unitDir(cfg.Product)
	if err != nil {
		return nil, err
	}
	before, err := installed(dir, cfg.Product)
	if err != nil {
		return nil, err
	}
	changed, err := r.changedNetworks(ctx, b, before, cfg.Env)
	if err != nil {
		return nil, err
	}
	_, others, err := r.attachedTo(ctx, changed, b, before)
	return others, err
}

// changedNetwork is a network Up removes and has its unit create again: the
// unit as declared now, and the name the network exists under.
type changedNetwork struct {
	unit unitFile
	name string
}

// changedNetworks are the bundle's networks that exist with a definition
// other than the one their files and values now give. A network unit runs
// `podman network create --ignore`, which keeps an existing network as it is,
// so Up removes these and creates them again (.telltale/logs/quadlet-network.md, step
// 0). One created without the definition label counts as changed, and so does
// one created from a declared file under a name the file no longer gives: its
// unit would never create the new one. That one is found by the file it was
// created from, so a rename that failed half-way is found again (round 6), and
// by the name the installed file gave it, for one created before the label
// (round 7).
func (r *Runtime) changedNetworks(ctx context.Context, b, before bundle, env map[string]string) ([]changedNetwork, error) {
	declared, files, renamed := map[string]unitFile{}, map[string]unitFile{}, map[string]unitFile{}
	for _, u := range b.units {
		if u.kind != kindNetwork {
			continue
		}
		declared[networkName(u)] = u
		files[u.name] = u
		if old, ok := before.file(u.name); ok && networkName(old) != networkName(u) {
			renamed[networkName(old)] = u
		}
	}
	if len(declared) == 0 {
		return nil, nil
	}
	res, err := r.podmanRun(ctx, time.Minute, "network", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, wrapExit(err, "cannot list this user's networks", "check that Podman runs for this user")
	}
	labelled, err := r.podmanRun(ctx, time.Minute, "network", "ls", "--filter", "label="+fileLabel, "--format", "{{.Name}}")
	if err != nil {
		return nil, wrapExit(err, "cannot list this user's networks", "check that Podman runs for this user")
	}
	var names []string
	for _, name := range strings.Fields(res.Stdout) {
		_, isDeclared := declared[name]
		_, isRenamed := renamed[name]
		if isDeclared || isRenamed {
			names = append(names, name)
		}
	}
	names = append(names, strings.Fields(labelled.Stdout)...)
	names = slices.Compact(slices.Sorted(slices.Values(names)))
	if len(names) == 0 {
		return nil, nil
	}
	res, err = r.podmanRun(ctx, time.Minute, append([]string{"network", "inspect", "--format",
		"{{.Name}}\t{{index .Labels \"" + definitionLabel + "\"}}\t{{index .Labels \"" + fileLabel + "\"}}"},
		names...)...)
	if err != nil {
		return nil, wrapExit(err, "cannot inspect the networks "+strings.Join(names, ", "), "")
	}
	var out []changedNetwork
	for line := range strings.SplitSeq(strings.TrimRight(res.Stdout, "\n"), "\n") {
		name, labels, _ := strings.Cut(line, "\t")
		label, file, _ := strings.Cut(labels, "\t")
		if u, ok := declared[name]; ok {
			if label != definition(u, env, "", nil) {
				out = append(out, changedNetwork{unit: u, name: name})
			}
		} else if u, ok := files[file]; ok {
			out = append(out, changedNetwork{unit: u, name: name})
		} else if u, ok := renamed[name]; ok {
			out = append(out, changedNetwork{unit: u, name: name})
		}
	}
	return out, nil
}

// onNetwork lists the containers on a network, running or not: `podman
// network inspect` names only running ones, and a stopped one blocks a
// removal as much (.telltale/logs/quadlet-network.md, step 0).
func (r *Runtime) onNetwork(ctx context.Context, network string) ([]string, error) {
	res, err := r.podmanRun(ctx, time.Minute, "ps", "--all", "--filter", "network="+network, "--format", "{{.Names}}")
	if err != nil {
		return nil, wrapExit(err, "cannot list the containers on the network "+network,
			"check that Podman runs for this user")
	}
	return strings.Fields(res.Stdout), nil
}

// services maps the container of each of the installation's services, as
// declared and as installed, to its unit. A one-shot is not one: stopping its
// container would end a migration or a task under it.
func services(bundles ...bundle) map[string]unitFile {
	out := map[string]unitFile{}
	for _, b := range bundles {
		for _, u := range b.containers() {
			if !u.oneshot() {
				out[b.containerName(u)] = u
			}
		}
	}
	return out
}

// oneOff reports a container of one of the installation's one-off runs: a
// one-shot's own, or the copy a run starts of any of its units, named after
// the unit (oneshot.go).
func oneOff(name string, bundles ...bundle) bool {
	for _, b := range bundles {
		for _, u := range b.containers() {
			if u.oneshot() && name == b.containerName(u) ||
				strings.HasPrefix(name, strings.TrimSuffix(u.name, ".container")+"-run-") {
				return true
			}
		}
	}
	return false
}

// attachedTo lists what is on each changed network: the units of the
// installation's services there, by network, and every other container, its
// own one-off runs marked.
func (r *Runtime) attachedTo(
	ctx context.Context, changed []changedNetwork, bundles ...bundle,
) (map[string][]string, []ports.NetworkAttachment, error) {
	own := services(bundles...)
	units := map[string][]string{}
	var others []ports.NetworkAttachment
	for _, c := range changed {
		network := c.name
		names, err := r.onNetwork(ctx, network)
		if err != nil {
			return nil, nil, err
		}
		for _, name := range names {
			if c, ok := own[name]; ok {
				units[network] = append(units[network], c.unitName())
			} else {
				others = append(others, ports.NetworkAttachment{
					Network: network, Container: name, OneOff: oneOff(name, bundles...),
				})
			}
		}
	}
	return units, others, nil
}

// recreateNetworks removes each changed network and has its unit create it
// again, the installation's services on it stopped first. It looks again
// before stopping anything, and refuses as the check does when anything else
// is on one. Never with -f, which would take another installation's
// container with it: Podman's refusal is the last guard, for a container that
// attaches after the look, and the services stopped are then started again
// before the failure is returned. It returns the units it stopped.
func (r *Runtime) recreateNetworks(ctx context.Context, changed []changedNetwork, bundles ...bundle) ([]string, error) {
	units, others, err := r.attachedTo(ctx, changed, bundles...)
	if err != nil {
		return nil, err
	}
	if len(others) > 0 {
		return nil, ports.RefuseNetworkAttachments(others)
	}
	var stopped []string
	for _, c := range changed {
		network := c.name
		stopped = append(stopped, units[network]...)
		if err := r.unitCommand(ctx, "stop", units[network]); err != nil {
			return stopped, r.startAgain(ctx, stopped, err)
		}
		if _, err := r.podmanRun(ctx, time.Minute, "network", "rm", network); err != nil {
			return stopped, r.startAgain(ctx, stopped, wrapExit(err,
				"cannot re-create the network "+network+" with its new options",
				"a container that is not this installation's may be on it: run `podman ps --all --filter network="+
					network+"`, disconnect or remove it, and run the operation again"))
		}
		if err := r.unitCommand(ctx, "restart", []string{c.unit.unitName()}); err != nil {
			return stopped, r.startAgain(ctx, stopped, err)
		}
	}
	return stopped, nil
}

// startAgain starts the units a failed Up stopped, so the failure leaves none
// of them down, and returns err with any failure to start them. It runs on a
// context of its own, bounded as a unit command is, so an interrupt that ended
// the Up does not end the recovery too.
func (r *Runtime) startAgain(ctx context.Context, units []string, err error) error {
	if len(units) == 0 {
		return err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), unitTimeout)
	defer cancel()
	if startErr := r.unitCommand(ctx, "start", units); startErr != nil {
		return errors.Join(err, startErr)
	}
	return err
}
