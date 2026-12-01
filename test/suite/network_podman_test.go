//go:build podman

package suite

import (
	"context"
	"fmt"
	"os"
	osexec "os/exec"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/ports"
)

// A network whose options name a value, and a service on it beside one that
// is not: the shape of #474 under Quadlet (#477).
func networkPodmanProject(t *testing.T) (*quadlet.Runtime, ports.RuntimeConfig, func() string) {
	t.Helper()
	requirePodman(t)
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"net.network":      "[Network]\nOptions=mtu=${MZ_MTU}\n",
		"web.container":    fmt.Sprintf("[Container]\nImage=%s\nRunInit=true\n%s\nNetwork=%%s-net.network\n", quadletBusybox, loop),
		"worker.container": fmt.Sprintf("[Container]\nImage=%s\nRunInit=true\n%s\n", quadletBusybox, loop),
	})
	cfg = fixVolumeRefs(t, cfg)
	network := "systemd-" + cfg.Product + "-net"
	mtu := func() string {
		out, err := osexec.Command("podman", "network", "inspect", "--format", `{{index .Options "mtu"}}`, network).CombinedOutput()
		require.NoError(t, err, "%s", out)
		return strings.TrimSpace(string(out))
	}
	return rt, cfg, mtu
}

func withNetworkMTU(cfg ports.RuntimeConfig, mtu string) ports.RuntimeConfig {
	cfg.Env = map[string]string{"MZ_MTU": mtu}
	return cfg
}

// A changed value a network's options name re-creates the network, and the
// service on it with it, though the Up names only the other service.
func TestQuadletUpRecreatesANetworkWhoseValuesChanged(t *testing.T) {
	rt, cfg, mtu := networkPodmanProject(t)
	ctx := context.Background()
	require.NoError(t, rt.Up(ctx, withNetworkMTU(cfg, "1400"), ports.UpOptions{Wait: true}))
	require.Equal(t, "1400", mtu())

	changed := withNetworkMTU(cfg, "1450")
	require.NoError(t, rt.Up(ctx, changed, ports.UpOptions{Services: []string{"worker"}, Wait: true}))
	assert.Equal(t, "1450", mtu(), "the network kept the options it was created with")

	out, err := osexec.Command("podman", "inspect", "--format", "{{.State.Status}}", "systemd-"+cfg.Product+"-web").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, "running", strings.TrimSpace(string(out)), "the service on the network was not started again")
}

// A container that is not the installation's on a network a change would
// re-create is reported before anything stops, running or only created; an
// Up that goes ahead anyway is refused the same way, and leaves the network
// and the service on it as they were.
func TestQuadletReportsAContainerThatIsNotTheInstallationsOnAChangingNetwork(t *testing.T) {
	rt, cfg, mtu := networkPodmanProject(t)
	ctx := context.Background()
	require.NoError(t, rt.Up(ctx, withNetworkMTU(cfg, "1400"), ports.UpOptions{Wait: true}))
	network := "systemd-" + cfg.Product + "-net"
	guest := cfg.Product + "-guest"
	out, err := osexec.Command("podman", "create", "--name", guest, "--network", network, quadletBusybox, "true").CombinedOutput()
	require.NoError(t, err, "%s", out)
	t.Cleanup(func() { _ = osexec.Command("podman", "rm", "--force", "--ignore", guest).Run() })

	changed := withNetworkMTU(cfg, "1450")
	got, err := rt.NetworkAttachments(ctx, changed, nil)
	require.NoError(t, err)
	assert.Equal(t, []ports.NetworkAttachment{{Network: network, Container: guest}}, got)
	assert.Equal(t, "1400", mtu(), "the check changed the network")

	err = rt.Up(ctx, changed, ports.UpOptions{Wait: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), guest+" on "+network)
	assert.Equal(t, "1400", mtu())
	out, err = osexec.Command("podman", "inspect", "--format", "{{.State.Status}}", "systemd-"+cfg.Product+"-web").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, "running", strings.TrimSpace(string(out)), "the refused Up stopped the service on the network")

	got, err = rt.NetworkAttachments(ctx, withNetworkMTU(cfg, "1400"), nil)
	require.NoError(t, err)
	assert.Empty(t, got, "a network that does not change reported what is on it")
}

// A one-shot that finds its network gone has the network unit create it from
// the values the units read, which only an Up writes; the label it carries
// says so, and the next Up with the new values re-creates it (#477).
func TestQuadletANetworkAOneShotCreatesIsReCreatedByTheNextUp(t *testing.T) {
	rt, cfg, mtu := networkPodmanProject(t)
	ctx := context.Background()
	require.NoError(t, rt.Up(ctx, withNetworkMTU(cfg, "1400"), ports.UpOptions{Wait: true}))
	require.NoError(t, rt.Stop(ctx, cfg, nil, 30*time.Second))
	network := "systemd-" + cfg.Product + "-net"
	for _, argv := range [][]string{
		{"systemctl", "--user", "stop", cfg.Product + "-net-network.service"},
		{"podman", "network", "rm", network},
	} {
		out, err := osexec.Command(argv[0], argv[1:]...).CombinedOutput()
		require.NoError(t, err, "%s", out)
	}

	changed := withNetworkMTU(cfg, "1450")
	_, err := rt.RunOneShot(ctx, changed, "web", ports.RunOptions{Argv: []string{"true"}})
	require.NoError(t, err)
	require.Equal(t, "1400", mtu(), "the network unit reads the values an Up wrote")

	require.NoError(t, rt.Up(ctx, changed, ports.UpOptions{Wait: true}))
	assert.Equal(t, "1450", mtu(), "the network a one-shot created was taken for one created with the new values")
}

// A network file whose NetworkName= changes moves its containers to the
// network under the new name, and the old one goes (#477).
func TestQuadletARenamedNetworkTakesItsContainersAlong(t *testing.T) {
	requirePodman(t)
	pullPodman(t, quadletBusybox)
	ctx := context.Background()
	// Registered first, so it runs after the teardown has stopped the service.
	var product string
	t.Cleanup(func() { _ = osexec.Command("podman", "network", "rm", "--force", product+"-a").Run() })
	rt, cfg := quadletProject(t, map[string]string{
		"net.network":   "[Network]\nNetworkName=%s-a\n",
		"web.container": fmt.Sprintf("[Container]\nImage=%s\nRunInit=true\n%s\nNetwork=%%s-net.network\n", quadletBusybox, loop),
	})
	cfg = fixVolumeRefs(t, cfg)
	product = cfg.Product
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))

	var file string
	for _, f := range cfg.Files {
		if strings.HasSuffix(f, "-net.network") {
			file = f
		}
	}
	require.NoError(t, os.WriteFile(file, []byte("[Network]\nNetworkName="+cfg.Product+"-b\n"), 0o600))
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))

	out, err := osexec.Command("podman", "inspect", "--format",
		"{{range $name, $_ := .NetworkSettings.Networks}}{{$name}} {{end}}", "systemd-"+cfg.Product+"-web").CombinedOutput()
	require.NoError(t, err, "%s", out)
	assert.Equal(t, cfg.Product+"-b", strings.TrimSpace(string(out)), "the service stayed on the network under the old name")
	assert.Error(t, osexec.Command("podman", "network", "exists", cfg.Product+"-a").Run(), "the old network is still there")
}
