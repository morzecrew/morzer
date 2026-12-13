//go:build docker

package suite

import (
	"context"
	osexec "os/exec"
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
    volumes: ["/data"]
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

func mtu(t *testing.T, network string) string {
	return docker(t, "network", "inspect", "--format",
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
	docker(t, "run", "--detach", "--rm", "--name", guest, "--network", edge,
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

	assert.Equal(t, "1400", mtu(t, edge), "the dry run re-created a network")
	assert.Equal(t, "1400", mtu(t, project+"_egress"), "the dry run re-created a network")
	states, err := rt.Status(ctx, cfg)
	require.NoError(t, err)
	for _, s := range states {
		assert.True(t, s.Running(), "the dry run stopped %s", s.Name)
	}
}

// A `compose run` of the project on a network the start would re-create keeps
// it in use, as Compose's own re-create stops no run: it is reported as the
// project's one-off run, to be waited for (.telltale/logs/quadlet-network.md, round 2).
func TestNetworkAttachmentsReportsARunOfTheProject(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	edge := project + "_edge"

	args := []string{"compose", "--project-name", project}
	for _, f := range cfg.Files {
		args = append(args, "--file", f)
	}
	run := osexec.Command("docker", append(args, "run", "--detach", "--no-deps", "edge", "sleep", "3600")...)
	run.Dir = cfg.WorkingDir
	run.Env = append(run.Environ(), "MZ_MTU=1400")
	out, err := run.CombinedOutput()
	require.NoError(t, err, "%s", out)
	name := docker(t, "ps", "--filter", "label=com.docker.compose.project="+project,
		"--filter", "label=com.docker.compose.oneoff=True", "--format", "{{.Names}}")
	require.NotEmpty(t, name)
	t.Cleanup(func() { _ = osexec.Command("docker", "rm", "--force", name).Run() })

	got, err := rt.NetworkAttachments(ctx, withMTU(cfg, "1450"), nil)
	require.NoError(t, err)
	assert.Contains(t, got, ports.NetworkAttachment{Network: edge, Container: name, OneOff: true})
	assert.Contains(t, got, ports.NetworkAttachment{Network: project + "_egress", Container: name, OneOff: true})
	for _, a := range got {
		assert.True(t, a.OneOff, "%s was reported as another project's", a.Container)
	}
}

// The state a change that failed half-way leaves: a container disconnected
// from a network whose definition differs again. A forced re-create fails on
// it every time; reconnecting it first gets past it, and the container is
// replaced with its anonymous volume, which removing it would lose (#474).
func TestAReconnectGetsPastADisconnectedContainer(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	egress := project + "_egress"
	writeAnonymous(t, ctx, project)
	docker(t, "network", "disconnect", egress, project+"-gate-1")

	changed := withMTU(cfg, "1450")
	opts := ports.UpOptions{Services: []string{"gate", "edge"}, Wait: true, ForceRecreate: true}
	err := rt.Up(ctx, changed, opts)
	require.Error(t, err, "the wedge did not reproduce")
	assert.Contains(t, err.Error(), "is not connected to the network")

	opts.Reconnect = true
	require.NoError(t, rt.Up(ctx, changed, opts))
	assert.Equal(t, "1450", mtu(t, egress))
	assert.Equal(t, "1450", mtu(t, project+"_edge"))
	assertRunningWithItsVolume(t, ctx, rt, changed, project)
}

// A start that failed after removing a network and before creating it again
// leaves the network missing, and the containers configured on none of it.
// The up creates it; reconnecting has nothing to connect to and is no harm.
func TestAReconnectWithTheNetworkMissing(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	egress := project + "_egress"
	writeAnonymous(t, ctx, project)
	require.NoError(t, rt.Stop(ctx, cfg, nil, 5*time.Second))
	docker(t, "network", "disconnect", egress, project+"-gate-1")
	docker(t, "network", "disconnect", egress, project+"-edge-1")
	docker(t, "network", "rm", egress)

	changed := withMTU(cfg, "1450")
	require.NoError(t, rt.Up(ctx, changed, ports.UpOptions{
		Services: []string{"gate", "edge"}, Wait: true, ForceRecreate: true, Reconnect: true,
	}))
	assert.Equal(t, "1450", mtu(t, egress))
	assertRunningWithItsVolume(t, ctx, rt, changed, project)
}

// Update's undo brings a release back without forcing a re-create, onto a
// network that did not change. A container reconnected to it has none of the
// aliases Compose gives the endpoint, so its peers cannot reach it by its
// service's name; the up re-creates it rather than keeping it so.
func TestAReconnectedContainerGetsItsAliasesBack(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	egress := project + "_egress"
	writeAnonymous(t, ctx, project)
	docker(t, "network", "disconnect", egress, project+"-gate-1")

	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true, Reconnect: true}))
	aliases := docker(t, "inspect", project+"-gate-1", "--format",
		`{{json (index .NetworkSettings.Networks "`+egress+`").Aliases}}`)
	assert.Contains(t, aliases, `"gate"`, "the reconnected container is not reachable by its service's name")
	assertRunningWithItsVolume(t, ctx, rt, cfg, project)
}

// A change that names one of the services on a network it re-creates: Compose
// stops only that one before removing the network, and the other service on
// it kept the removal failing every time. The others on it are re-created with
// it (#476).
func TestAChangeNamingOneServiceReCreatesTheOthersOnItsNetwork(t *testing.T) {
	rt, cfg := networkChangeProject(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	project := cfg.Options["project"]
	writeAnonymous(t, ctx, project)

	changed := withMTU(cfg, "1450")
	require.NoError(t, rt.Up(ctx, changed, ports.UpOptions{
		Services: []string{"gate"}, Wait: true, ForceRecreate: true,
	}))
	assert.Equal(t, "1450", mtu(t, project+"_egress"))
	assertRunningWithItsVolume(t, ctx, rt, changed, project)
}

// absentVolume is an external volume nothing creates.
const absentVolume = "morzer-test-volume-that-is-never-created"

// The same two services and a third on a network of its own, whose external
// volume does not exist, so no start that names it gets through.
const networkChangeBrokenNeighbourYAML = `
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
  backup:
    image: ` + dockerlab.ImageBusybox + `
    init: true
    command: ["sh", "-c", "while true; do sleep 3600; done"]
    networks: [side]
    volumes: ["vault:/vault"]
networks:
  egress:
    driver_opts:
      com.docker.network.driver.mtu: "${MZ_MTU}"
  edge:
    driver_opts:
      com.docker.network.driver.mtu: "${MZ_MTU}"
  side: {}
volumes:
  vault:
    external: true
    name: ` + absentVolume + `
`

// A service gate shares no network with cannot fail the change naming gate:
// the dry run names only the services linked to gate, so on Compose 5.7 it
// still names egress, which edge shares (.telltale/logs/network-shared.md, F4).
func TestAChangeNamingOneServiceGetsPastAServiceItIsNotLinkedTo(t *testing.T) {
	dockerlab.Require(t)
	dockerlab.Pull(t, dockerlab.ImageBusybox)
	// Present, it lets a dry run naming backup through, and the test passes
	// whichever services the dry run names.
	if osexec.Command("docker", "volume", "inspect", absentVolume).Run() == nil {
		t.Fatalf("volume %s exists; this test needs it absent", absentVolume)
	}
	cfg := dockerlab.Project(t, networkChangeBrokenNeighbourYAML)
	cfg.Env = map[string]string{"MZ_MTU": "1400"}
	rt := compose.New(infraexec.New())
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Services: []string{"gate", "edge"}, Wait: true}))

	require.NoError(t, rt.Up(ctx, withMTU(cfg, "1450"), ports.UpOptions{
		Services: []string{"gate"}, Wait: true, ForceRecreate: true,
	}))
	assert.Equal(t, "1450", mtu(t, cfg.Options["project"]+"_egress"))
}

func writeAnonymous(t *testing.T, ctx context.Context, project string) {
	t.Helper()
	docker(t, "exec", project+"-gate-1", "sh", "-c", "echo kept > /data/f")
}

func assertRunningWithItsVolume(t *testing.T, ctx context.Context, rt *compose.Runtime, cfg ports.RuntimeConfig, project string) {
	t.Helper()
	states, err := rt.Status(ctx, cfg)
	require.NoError(t, err)
	require.Len(t, states, 2)
	for _, s := range states {
		assert.True(t, s.Running(), "%s is not running after the re-create", s.Name)
	}
	assert.Equal(t, "kept", docker(t, "exec", project+"-gate-1", "cat", "/data/f"),
		"the re-created container lost its anonymous volume")
}
