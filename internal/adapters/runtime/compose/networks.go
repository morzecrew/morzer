package compose

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.NetworkInspector = (*Runtime)(nil)

// inspectNetworkContainers prints, per network, its name and the name of each
// container attached to it, tab-separated.
const inspectNetworkContainers = `{{.Name}}{{range .Containers}}	{{.Name}}{{end}}`

// NetworkAttachments reports each container that is not the project's and is
// attached to a network bringing up the services would re-create (#474), and
// each of the project's own one-off runs on one, marked OneOff.
//
// Compose re-creates a network whose declared definition differs from the
// live one, and the daemon refuses to remove a network a container of another
// project is on, after Compose may have re-created others. Which networks
// differ is Compose's own comparison, so Compose is asked: a dry run names
// each network it would remove, and touches nothing. Measured with Docker
// 29.7.2 and Compose 5.5.1 (.telltale/logs/network-change.md, step 0), and Compose 5.7.1
// (.telltale/logs/network-shared.md).
func (r *Runtime) NetworkAttachments(
	ctx context.Context, cfg ports.RuntimeConfig, services []string,
) ([]ports.NetworkAttachment, error) {
	_, networks, err := r.recreating(ctx, cfg, services)
	if err != nil {
		return nil, err
	}
	if len(networks) == 0 {
		return nil, nil
	}

	cmd := r.command(cfg, time.Minute, append([]string{r.docker, "network", "inspect", "--format", inspectNetworkContainers}, networks...)...)
	cmd.OnLine = nil
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read what is attached to "+strings.Join(networks, ", "), "")
	}
	// Output cut short can leave out a container still on the network.
	if res.Truncated {
		return nil, domain.RuntimeError(nil, "cannot read what is attached to %s: the output was cut short",
			strings.Join(networks, ", "))
	}
	attached := res.Stdout

	cmd = r.command(cfg, time.Minute, r.args(cfg, "ps", "--all", "--format", "{{.Name}}")...)
	cmd.OnLine = nil
	res, err = r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot list the project's containers",
			"check that the Docker daemon is running: `docker info`")
	}
	own := strings.Fields(res.Stdout)

	var out, ours []ports.NetworkAttachment
	for line := range strings.SplitSeq(strings.TrimSpace(attached), "\n") {
		fields := strings.Split(line, "\t")
		for _, container := range fields[1:] {
			switch {
			case container == "":
			case slices.Contains(own, container):
				ours = append(ours, ports.NetworkAttachment{Network: fields[0], Container: container})
			default:
				out = append(out, ports.NetworkAttachment{Network: fields[0], Container: container})
			}
		}
	}
	if len(ours) == 0 {
		return out, nil
	}

	// `ps --all` lists the project's `run` containers too, and Compose's own
	// re-create stops none of them, so one keeps the network in use
	// (.telltale/logs/quadlet-network.md, round 2).
	names := make([]string, len(ours))
	for i, a := range ours {
		names[i] = a.Container
	}
	cmd = r.command(cfg, time.Minute, append([]string{r.docker, "container", "inspect", "--format",
		`{{.Name}}	{{index .Config.Labels "com.docker.compose.oneoff"}}`}, names...)...)
	cmd.OnLine = nil
	res, err = r.runner.Run(ctx, cmd)
	// A run that exits and is removed between the listing and the read makes
	// inspect exit non-zero with the others printed: it is on no network now.
	var exitErr *exec.ExitError
	if err != nil && (!errors.As(err, &exitErr) || strings.TrimSpace(res.Stdout) == "") {
		return nil, wrapExit(err, "cannot read which of the project's containers are one-off runs", "")
	}
	if res.Truncated {
		return nil, domain.RuntimeError(nil,
			"cannot read which of the project's containers are one-off runs: the output was cut short")
	}
	var runs []string
	for line := range strings.SplitSeq(strings.TrimSpace(res.Stdout), "\n") {
		if name, oneOff, _ := strings.Cut(line, "\t"); oneOff == "True" {
			runs = append(runs, strings.TrimPrefix(name, "/"))
		}
	}
	for _, a := range ours {
		if slices.Contains(runs, a.Container) {
			a.OneOff = true
			out = append(out, a)
		}
	}
	return out, nil
}

// recreating is the services an up of services brings up and the networks it
// re-creates. Compose up to 5.6 stops only the services an up names before
// removing a network whose definition differs, so another service on it keeps
// it in use and the removal fails every time (#476, .telltale/logs/network-shared.md,
// step 0). Compose 5.7 leaves such a network as it is, with a warning, and the
// up succeeds without the change. Either way, every service on a network the
// up re-creates is added, until none is. Named none, the up is of the whole
// project and needs no widening.
//
// So the dry run names the services linked to those named as well: Compose
// 5.7's dry run of the named ones alone does not name a network another
// service is on. Which services are the up's is what `compose config` resolves
// for them: those named, what they depend on, and one behind a profile, which
// naming it activates. Linked are those and every service on a network one of
// them is on, until none is added; a service linked to none of them cannot
// fail the dry run (.telltale/logs/network-shared.md, F4).
func (r *Runtime) recreating(
	ctx context.Context, cfg ports.RuntimeConfig, services []string,
) ([]string, []string, error) {
	services = slices.Clone(services)
	// One bound for the whole widening, however many rounds it takes.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	var declared map[string][]string
	linked := services
	if len(services) > 0 {
		var err error
		if declared, err = r.configNetworks(ctx, cfg); err != nil {
			return services, nil, err
		}
		if linked, _, err = r.widen(ctx, cfg, slices.Clone(services), declared, func(string) bool { return true }); err != nil {
			return services, nil, err
		}
	}
	dryRun := func(names []string) (exec.Result, error) {
		cmd := r.command(cfg, 2*time.Minute, append(r.args(cfg, "--dry-run", "up", "--detach"), names...)...)
		cmd.OnLine = nil
		// Read from 2.36; an older Compose prints plain lines, which are read too.
		cmd.Env = append(cmd.Env, "COMPOSE_PROGRESS=json")
		return r.runner.Run(ctx, cmd)
	}
	res, err := dryRun(slices.Sorted(slices.Values(linked)))
	// A linked service can still fail a dry run naming it, on an external
	// volume that does not exist, say. The dry run of the services named is
	// then the answer Compose gave before 5.7.
	if err != nil && len(linked) > len(services) {
		res, err = dryRun(services)
	}
	if err != nil {
		return services, nil, wrapExit(err, "cannot tell which networks the start would re-create", "")
	}
	// Progress cut short can leave out a network removed later.
	if res.Truncated {
		return services, nil, domain.RuntimeError(nil, "cannot tell which networks the start would re-create: the output was cut short")
	}
	networks := removedNetworks(res.Stderr)
	if len(networks) == 0 || len(services) == 0 {
		return services, networks, nil
	}
	services, on, err := r.widen(ctx, cfg, services, declared, func(n string) bool { return slices.Contains(networks, n) })
	if err != nil {
		return services, nil, err
	}
	return services, slices.DeleteFunc(networks, func(n string) bool { return !slices.Contains(on, n) }), nil
}

// widen adds to services every service declared on a network keep accepts
// that `compose config` of the services puts one of them on, until none is
// added, and returns them with those networks.
func (r *Runtime) widen(
	ctx context.Context, cfg ports.RuntimeConfig, services []string, declared map[string][]string, keep func(string) bool,
) ([]string, []string, error) {
	for {
		selected, err := r.configNetworks(ctx, cfg, services...)
		if err != nil {
			return services, nil, err
		}
		var on []string
		for _, ns := range selected {
			on = append(on, slices.DeleteFunc(ns, func(n string) bool { return !keep(n) })...)
		}
		added := false
		for _, service := range slices.Sorted(maps.Keys(declared)) {
			shares := slices.ContainsFunc(declared[service], func(n string) bool { return slices.Contains(on, n) })
			if shares && !slices.Contains(services, service) {
				services = append(services, service)
				added = true
			}
		}
		if !added {
			return services, on, nil
		}
	}
}

// configNetworks is each service's networks as `compose config` resolves them:
// of the services named and what they depend on or, named none, of every
// service the project starts.
func (r *Runtime) configNetworks(ctx context.Context, cfg ports.RuntimeConfig, services ...string) (map[string][]string, error) {
	cmd := r.command(cfg, time.Minute, append(r.args(cfg, "config", "--format", "json"), services...)...)
	cmd.OnLine = nil
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read which services share a network the start would re-create", "")
	}
	declared := declaredNetworks(res.Stdout)
	if declared == nil {
		return nil, domain.RuntimeError(nil,
			"cannot read which services share a network the start would re-create: `compose config` printed no configuration")
	}
	return declared, nil
}

// removedNetworks reads the networks a dry run's progress says it removes, in
// the order first named: `{"id":"Network demo_edge","text":"Removing"}` in
// JSON, or ` Network demo_edge Removing` plain. Compose 2 reports only
// `Removed`, and prefixes a plain dry run's lines with `DRY-RUN MODE -`.
func removedNetworks(progress string) []string {
	var out []string
	for line := range strings.SplitSeq(progress, "\n") {
		var event struct{ ID, Text string }
		fields := strings.Fields(strings.TrimPrefix(strings.TrimSpace(line), "DRY-RUN MODE -"))
		if json.Unmarshal([]byte(line), &event) == nil {
			fields = append(strings.Fields(event.ID), event.Text)
		}
		removed := len(fields) == 3 && (fields[2] == "Removing" || fields[2] == "Removed")
		if removed && fields[0] == "Network" && !slices.Contains(out, fields[1]) {
			out = append(out, fields[1])
		}
	}
	return out
}

// inspectContainerNetworks prints, per container, its service, whether
// `compose run` made it, its name, and each network it is configured on,
// running or not, tab-separated.
const inspectContainerNetworks = `{{index .Config.Labels "com.docker.compose.service"}}	` +
	`{{index .Config.Labels "com.docker.compose.oneoff"}}	{{.Name}}` +
	`{{range $name, $_ := .NetworkSettings.Networks}}	{{$name}}{{end}}`

// reconnect connects each container of the services, or of the whole project
// with none named, to every existing network its service declares and it is
// not configured on (#474).
//
// A start that failed half-way can leave a container disconnected from a
// network whose definition differs from the one being brought up. Compose
// re-creates that network by disconnecting every container of the services
// that declare it, and the daemon refuses one that is not connected, so the up
// fails the same way every time. Connected again, the container is
// disconnected and replaced as any re-create replaces it, its anonymous
// volumes carried over, which removing it first would lose. A network that
// does not exist is created by the up and needs nothing. The container's own
// record is read rather than the network's, which lists only running
// containers. Measured with Docker 29.7.2 and Compose 5.5.1
// (.telltale/logs/network-change.md, review of #475).
//
// Best effort: the up that follows reports what it still cannot do.
func (r *Runtime) reconnect(ctx context.Context, cfg ports.RuntimeConfig, services []string) (reconnected bool) {
	ids := strings.Fields(r.quiet(ctx, cfg, r.args(cfg, "ps", "--all", "--quiet")))
	if len(ids) == 0 {
		return false
	}
	declared := declaredNetworks(r.quiet(ctx, cfg, r.args(cfg, "config", "--format", "json")))
	existing := strings.Fields(r.quiet(ctx, cfg, []string{r.docker, "network", "ls", "--format", "{{.Name}}"}))
	inspected := r.quiet(ctx, cfg, append([]string{r.docker, "container", "inspect", "--format", inspectContainerNetworks}, ids...))
	for line := range strings.SplitSeq(strings.TrimSpace(inspected), "\n") {
		fields := strings.Split(line, "\t")
		if len(fields) < 3 || fields[1] == "True" || (len(services) > 0 && !slices.Contains(services, fields[0])) {
			continue
		}
		for _, network := range declared[fields[0]] {
			if slices.Contains(existing, network) && !slices.Contains(fields[3:], network) {
				r.quiet(ctx, cfg, []string{r.docker, "network", "connect", network, strings.TrimPrefix(fields[2], "/")})
				reconnected = true
			}
		}
	}
	return reconnected
}

// declaredNetworks maps each service of a resolved configuration to the names
// of the networks it declares. A service with no `networks:` resolves to the
// default one; one with a `network_mode` declares none.
func declaredNetworks(raw string) map[string][]string {
	var config struct {
		Services map[string]struct {
			Networks map[string]json.RawMessage `json:"networks"`
		} `json:"services"`
		Networks map[string]struct {
			Name string `json:"name"`
		} `json:"networks"`
	}
	if json.Unmarshal([]byte(raw), &config) != nil {
		return nil
	}
	out := map[string][]string{}
	for service, s := range config.Services {
		for key := range s.Networks {
			if name := config.Networks[key].Name; name != "" {
				out[service] = append(out[service], name)
			}
		}
	}
	return out
}
