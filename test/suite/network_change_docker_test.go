//go:build docker

package suite

import (
	"context"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/dockerlab"
)

// Two networks whose MTU one variable sets, the shape of #474: a change of it
// re-creates both.
const networkChangeYAML = `
services:
  gate:
    image: ` + dockerlab.ImageBusybox + `
    init: true
    command: ["sh", "-c", "while true; do sleep 3600; done"]
    networks: [egress]
  edge:
    image: ` + dockerlab.ImageBusybox + `
    init: true
    command: ["sh", "-c", "while true; do sleep 3600; done"]
    networks: [edge, egress]
networks:
  egress:
    driver_opts:
      com.docker.network.driver.mtu: "${MZ_MTU}"
  edge:
    driver_opts:
      com.docker.network.driver.mtu: "${MZ_MTU}"
`

func networkChangeProject(t *testing.T) (*compose.Runtime, ports.RuntimeConfig) {
	t.Helper()
	dockerlab.Require(t)
	dockerlab.Pull(t, dockerlab.ImageBusybox)
	cfg := dockerlab.Project(t, networkChangeYAML)
	cfg.Env = map[string]string{"MZ_MTU": "1400"}
	rt := compose.New(infraexec.New())
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	return rt, cfg
}

func withMTU(cfg ports.RuntimeConfig, mtu string) ports.RuntimeConfig {
	cfg.Env = map[string]string{"MZ_MTU": mtu}
	return cfg
}

func docker(t *testing.T, ctx context.Context, args ...string) string {
	t.Helper()
	out, err := osexec.CommandContext(ctx, "docker", args...).CombinedOutput()
	require.NoError(t, err, "docker %s: %s", strings.Join(args, " "), out)
	return strings.TrimSpace(string(out))
}

func mtu(t *testing.T, ctx context.Context, network string) string {
	return docker(t, ctx, "network", "inspect", "--format",
		`{{index .Options "com.docker.network.driver.mtu"}}`, network)
}

// A container of no project on one of the networks a change re-creates is
// named, from Compose's own dry run, and the check changes nothing.
func TestNetworkAttachmentsAgainstARealCompose(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	edge := project + "_edge"

	guest := dockerlab.Name(t) + "-guest"
	docker(t, ctx, "run", "--detach", "--rm", "--name", guest, "--network", edge,
		dockerlab.ImageBusybox, "sleep", "3600")
	t.Cleanup(func() {
		_ = osexec.Command("docker", "rm", "--force", guest).Run()
	})

	got, err := rt.NetworkAttachments(ctx, withMTU(cfg, "1450"), nil)
	require.NoError(t, err)
	assert.Equal(t, []ports.NetworkAttachment{{Network: edge, Container: guest}}, got,
		"want the guest alone: the project's own containers are on both networks")

	got, err = rt.NetworkAttachments(ctx, cfg, nil)
	require.NoError(t, err)
	assert.Empty(t, got, "a start that re-creates no network reported one")

	assert.Equal(t, "1400", mtu(t, ctx, edge), "the dry run re-created a network")
	assert.Equal(t, "1400", mtu(t, ctx, project+"_egress"), "the dry run re-created a network")
	states, err := rt.Status(ctx, cfg)
	require.NoError(t, err)
	for _, s := range states {
		assert.True(t, s.Running(), "the dry run stopped %s", s.Name)
	}
}

// The state a change that failed half-way leaves: a container disconnected
// from a network whose definition differs again. A forced re-create fails on
// it every time; removing the containers first gets past it (#474).
func TestARecreateRemovingFirstGetsPastADisconnectedContainer(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	egress := project + "_egress"
	docker(t, ctx, "network", "disconnect", egress, project+"-gate-1")

	changed := withMTU(cfg, "1450")
	opts := ports.UpOptions{Services: []string{"gate", "edge"}, Wait: true, ForceRecreate: true}
	err := rt.Up(ctx, changed, opts)
	require.Error(t, err, "the wedge did not reproduce")
	assert.Contains(t, err.Error(), "is not connected to the network")

	opts.RemoveFirst = true
	require.NoError(t, rt.Up(ctx, changed, opts))
	assert.Equal(t, "1450", mtu(t, ctx, egress))
	assert.Equal(t, "1450", mtu(t, ctx, project+"_edge"))
	states, err := rt.Status(ctx, changed)
	require.NoError(t, err)
	require.Len(t, states, 2)
	for _, s := range states {
		assert.True(t, s.Running(), "%s is not running after the re-create", s.Name)
	}
}
