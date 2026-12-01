package quadlet

import (
	"context"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.NetworkInspector = (*Runtime)(nil)

// NetworkAttachments reports each container that is not one of the
// installation's own on a network the next Up re-creates. Podman refuses to
// remove a network a container is on, running or not, and by then the
// installation's own containers on it are stopped (#477).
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
	changed, err := r.changedNetworks(ctx, b, cfg.Env)
	if err != nil {
		return nil, err
	}
	own := ownContainers(b, before)
	var out []ports.NetworkAttachment
	for _, u := range changed {
		network := networkName(u)
		names, err := r.onNetwork(ctx, network)
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			if _, ok := own[name]; !ok {
				out = append(out, ports.NetworkAttachment{Network: network, Container: name})
			}
		}
	}
	return out, nil
}

// changedNetworks are the bundle's networks that exist with a definition
// other than the one their files and values now give. A network unit runs
// `podman network create --ignore`, which keeps an existing network as it is,
// so Up removes these and creates them again (logs/quadlet-network.md, step
// 0). One created without the definition label counts as changed.
func (r *Runtime) changedNetworks(ctx context.Context, b bundle, env map[string]string) ([]unitFile, error) {
	declared := map[string]unitFile{}
	for _, u := range b.units {
		if u.kind == kindNetwork {
			declared[networkName(u)] = u
		}
	}
	if len(declared) == 0 {
		return nil, nil
	}
	res, err := r.podmanRun(ctx, time.Minute, "network", "ls", "--format", "{{.Name}}")
	if err != nil {
		return nil, wrapExit(err, "cannot list this user's networks", "check that Podman runs for this user")
	}
	var present []string
	for _, name := range strings.Fields(res.Stdout) {
		if _, ok := declared[name]; ok {
			present = append(present, name)
		}
	}
	if len(present) == 0 {
		return nil, nil
	}
	sorted := slices.Sorted(slices.Values(present))
	res, err = r.podmanRun(ctx, time.Minute, append([]string{"network", "inspect", "--format",
		"{{.Name}}\t{{index .Labels \"" + definitionLabel + "\"}}"}, sorted...)...)
	if err != nil {
		return nil, wrapExit(err, "cannot inspect the networks "+strings.Join(sorted, ", "), "")
	}
	var out []unitFile
	for line := range strings.SplitSeq(strings.TrimSpace(res.Stdout), "\n") {
		name, label, _ := strings.Cut(line, "\t")
		if u, ok := declared[name]; ok && label != definition(u, env, "", nil) {
			out = append(out, u)
		}
	}
	return out, nil
}

// onNetwork lists the containers on a network, running or not: `podman
// network inspect` names only running ones, and a stopped one blocks a
// removal as much (logs/quadlet-network.md, step 0).
func (r *Runtime) onNetwork(ctx context.Context, network string) ([]string, error) {
	res, err := r.podmanRun(ctx, time.Minute, "ps", "--all", "--filter", "network="+network, "--format", "{{.Names}}")
	if err != nil {
		return nil, wrapExit(err, "cannot list the containers on the network "+network,
			"check that Podman runs for this user")
	}
	return strings.Fields(res.Stdout), nil
}

// ownContainers maps the container of each of the installation's units, as
// declared and as installed, to its unit.
func ownContainers(bundles ...bundle) map[string]unitFile {
	out := map[string]unitFile{}
	for _, b := range bundles {
		for _, u := range b.containers() {
			out[b.containerName(u)] = u
		}
	}
	return out
}

// recreateNetworks removes each changed network and has its unit create it
// again, the installation's containers on it stopped first. Never with -f,
// which would take another installation's container with it. It returns the
// units it stopped.
func (r *Runtime) recreateNetworks(ctx context.Context, changed []unitFile, own map[string]unitFile) ([]string, error) {
	var stopped []string
	for _, u := range changed {
		network := networkName(u)
		names, err := r.onNetwork(ctx, network)
		if err != nil {
			return stopped, err
		}
		var units []string
		for _, name := range names {
			if c, ok := own[name]; ok {
				units = append(units, c.unitName())
			}
		}
		if err := r.unitCommand(ctx, "stop", units); err != nil {
			return stopped, err
		}
		stopped = append(stopped, units...)
		if _, err := r.podmanRun(ctx, time.Minute, "network", "rm", network); err != nil {
			return stopped, wrapExit(err, "cannot re-create the network "+network+" with its new options",
				"a container that is not this installation's may be on it: run `podman ps --all --filter network="+
					network+"`, disconnect or remove it, and run the operation again")
		}
		if err := r.unitCommand(ctx, "restart", []string{u.unitName()}); err != nil {
			return stopped, err
		}
	}
	return stopped, nil
}
