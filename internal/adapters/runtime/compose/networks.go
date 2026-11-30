package compose

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.NetworkInspector = (*Runtime)(nil)

// inspectNetworkContainers prints, per network, its name and the name of each
// container attached to it, tab-separated.
const inspectNetworkContainers = `{{.Name}}{{range .Containers}}	{{.Name}}{{end}}`

// NetworkAttachments reports each container that is not the project's and is
// attached to a network bringing up the services would re-create (#474).
//
// Compose re-creates a network whose declared definition differs from the
// live one, and the daemon refuses to remove a network a container of another
// project is on, after Compose may have re-created others. Which networks
// differ is Compose's own comparison, so Compose is asked: a dry run of the
// same up names each network it would remove, and touches nothing. Measured
// with Docker 29.7.2 and Compose 5.5.1 (logs/network-change.md, step 0).
func (r *Runtime) NetworkAttachments(
	ctx context.Context, cfg ports.RuntimeConfig, services []string,
) ([]ports.NetworkAttachment, error) {
	cmd := r.command(cfg, 2*time.Minute, append(r.args(cfg, "--dry-run", "up", "--detach"), services...)...)
	cmd.OnLine = nil
	// Read from 2.36; an older Compose prints plain lines, which are read too.
	cmd.Env = append(cmd.Env, "COMPOSE_PROGRESS=json")
	res, err := r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot tell which networks the start would re-create", "")
	}
	networks := removedNetworks(res.Stderr)
	if len(networks) == 0 {
		return nil, nil
	}

	cmd = r.command(cfg, time.Minute, append([]string{r.docker, "network", "inspect", "--format", inspectNetworkContainers}, networks...)...)
	cmd.OnLine = nil
	res, err = r.runner.Run(ctx, cmd)
	if err != nil {
		return nil, wrapExit(err, "cannot read what is attached to "+strings.Join(networks, ", "), "")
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

	var out []ports.NetworkAttachment
	for line := range strings.SplitSeq(strings.TrimSpace(attached), "\n") {
		fields := strings.Split(line, "\t")
		for _, container := range fields[1:] {
			if container != "" && !slices.Contains(own, container) {
				out = append(out, ports.NetworkAttachment{Network: fields[0], Container: container})
			}
		}
	}
	return out, nil
}

// removedNetworks reads the networks a dry run's progress says it removes, in
// the order first named: `{"id":"Network demo_edge","text":"Removing"}` in
// JSON, or ` Network demo_edge Removing` plain.
func removedNetworks(progress string) []string {
	var out []string
	for line := range strings.SplitSeq(progress, "\n") {
		var event struct{ ID, Text string }
		fields := strings.Fields(line)
		if json.Unmarshal([]byte(line), &event) == nil {
			fields = append(strings.Fields(event.ID), event.Text)
		}
		if len(fields) == 3 && fields[0] == "Network" && fields[2] == "Removing" && !slices.Contains(out, fields[1]) {
			out = append(out, fields[1])
		}
	}
	return out
}
