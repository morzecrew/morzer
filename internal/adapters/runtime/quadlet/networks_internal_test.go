package quadlet

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// netPodman answers what Up and NetworkAttachments ask Podman about networks:
// the networks that exist, the definition label each carries, and the
// containers on each. It records every command.
type netPodman struct {
	labels   map[string]string // network to its definition label; present means it exists
	attached map[string]string // network to `ps --filter network=` output
	late     string            // a container that attaches after the first listing
	listed   int
	rmFails  bool
	calls    []string

	files       map[string]string  // network to the file label it was created with
	running     []string           // containers running, as `ps --all` and `inspect` read them
	reloadFails bool               // daemon-reload fails
	startFails  string             // a unit whose start fails
	interrupt   context.CancelFunc // cancelled as the removal runs, as Ctrl-C would
}

func (p *netPodman) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	line := strings.Join(cmd.Argv, " ")
	// A command on a cancelled context fails at once, as exec's does.
	if ctx.Err() != nil {
		p.calls = append(p.calls, "cancelled: "+line)
		return exec.Result{}, ctx.Err()
	}
	p.calls = append(p.calls, line)
	args := cmd.Argv[1:]
	switch {
	case slices.Equal(args, []string{"ps", "--all", "--format", "{{.Names}}"}):
		return exec.Result{Stdout: strings.Join(p.running, "\n") + "\n"}, nil
	case len(args) > 2 && args[0] == "inspect" && args[1] == "--type":
		var out []string
		for _, n := range args[3:] {
			out = append(out, `{"Name":"`+n+`","State":{"Status":"running"},"Config":{"Labels":{}}}`)
		}
		return exec.Result{Stdout: "[" + strings.Join(out, ",") + "]"}, nil
	case p.startFails != "" && slices.Contains(args, "start") && slices.Contains(args, p.startFails):
		return exec.Result{}, &exec.ExitError{ExitCode: 1, Stderr: "Job for " + p.startFails + " failed"}
	case slices.Contains(args, "daemon-reload") && p.reloadFails:
		return exec.Result{}, &exec.ExitError{ExitCode: 1, Stderr: "Failed to reload daemon"}
	case len(args) > 1 && args[0] == "network" && args[1] == "rm" && p.interrupt != nil:
		p.interrupt()
		return exec.Result{}, &exec.ExitError{ExitCode: 2, Stderr: "interrupted"}
	case slices.Equal(args, []string{"network", "ls", "--format", "{{.Name}}"}):
		var names []string
		for n := range p.labels {
			names = append(names, n)
		}
		return exec.Result{Stdout: strings.Join(names, "\n") + "\n"}, nil
	case slices.Equal(args, []string{"network", "ls", "--filter", "label=" + fileLabel, "--format", "{{.Name}}"}):
		var names []string
		for n := range p.files {
			names = append(names, n)
		}
		return exec.Result{Stdout: strings.Join(names, "\n") + "\n"}, nil
	case len(args) > 2 && args[0] == "network" && args[1] == "inspect":
		var out []string
		for _, n := range args[4:] {
			out = append(out, n+"\t"+p.labels[n]+"\t"+p.files[n])
		}
		return exec.Result{Stdout: strings.Join(out, "\n") + "\n"}, nil
	case len(args) > 2 && args[0] == "ps" && args[2] == "--filter":
		p.listed++
		out := p.attached[strings.TrimPrefix(args[3], "network=")]
		if p.late != "" && p.listed > 1 {
			out += p.late + "\n"
		}
		return exec.Result{Stdout: out}, nil
	case len(args) > 1 && args[0] == "network" && args[1] == "rm" && p.rmFails:
		return exec.Result{}, &exec.ExitError{ExitCode: 2, Stderr: `Error: "systemd-demo-net" has associated containers with it`}
	}
	return exec.Result{}, nil
}

func (p *netPodman) Look(name string) (string, error) { return name, nil }

// index is where the first command containing s was run, or -1.
func (p *netPodman) index(s string) int {
	return slices.IndexFunc(p.calls, func(c string) bool { return strings.Contains(c, s) })
}

const (
	netFile   = "[Network]\nOptions=mtu=${MTU}\n"
	netWeb    = "[Container]\nImage=docker.io/library/busybox:1.36\nNetwork=demo-net.network\n"
	netWorker = "[Container]\nImage=docker.io/library/busybox:1.36\n"
)

func networkRuntime(t *testing.T, p *netPodman) (*Runtime, ports.RuntimeConfig) {
	t.Helper()
	r := &Runtime{runner: p, podman: "podman", systemctl: "systemctl", generator: "generator", runtimeDir: t.TempDir()}
	cfg := bundleOf(t, "demo", map[string]string{
		"demo-net.network": netFile, "demo-web.container": netWeb, "demo-worker.container": netWorker,
	})
	cfg.Env = map[string]string{"MTU": "1450"}
	return r, cfg
}

// netDefinition is the label a network written with cfg's values carries.
func netDefinition(t *testing.T, cfg ports.RuntimeConfig) string {
	t.Helper()
	b, err := checkBundle(cfg)
	require.NoError(t, err)
	u, _ := b.file("demo-net.network")
	return definition(u, cfg.Env, "", nil)
}

// A network created with other values is removed and created again, its
// containers stopped first and started after, so the new options apply
// (.telltale/logs/quadlet-network.md, step 0). Never with -f, which would take another
// installation's container with it.
func TestUpRecreatesANetworkWhoseDefinitionChanged(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-web\n"},
	}
	r, cfg := networkRuntime(t, p)

	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{Services: []string{"worker"}}))

	stop, rm := p.index("stop demo-web.service"), p.index("network rm systemd-demo-net")
	restart, start := p.index("restart demo-net-network.service"), p.index("--user start ")
	require.NotEqual(t, -1, rm, "the network was not removed:\n%s", strings.Join(p.calls, "\n"))
	assert.True(t, stop >= 0 && stop < rm && rm < restart && restart < start,
		"want stop, rm, restart of the network, start:\n%s", strings.Join(p.calls, "\n"))
	assert.Contains(t, p.calls[start], "demo-web.service", "the container stopped for its network was not started again")
	assert.NotContains(t, p.calls[rm], "-f", "the network was removed by force")
	assert.Equal(t, -1, p.index("stop demo-worker.service"), "a container not on the network was stopped")
}

func TestUpLeavesANetworkWhoseDefinitionIsUnchanged(t *testing.T) {
	p := &netPodman{attached: map[string]string{"systemd-demo-net": "systemd-demo-web\n"}}
	r, cfg := networkRuntime(t, p)
	p.labels = map[string]string{"systemd-demo-net": netDefinition(t, cfg)}

	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	assert.Equal(t, -1, p.index("network rm"), "an unchanged network was removed:\n%s", strings.Join(p.calls, "\n"))
}

// A network not created yet is created by its unit when a container starts,
// and a network the bundle does not declare is none of its business.
func TestUpLeavesANetworkNotCreatedYet(t *testing.T) {
	p := &netPodman{labels: map[string]string{"podman": ""}}
	r, cfg := networkRuntime(t, p)

	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	assert.Equal(t, -1, p.index("network rm"))
	assert.Equal(t, -1, p.index("network inspect"), "a network that does not exist was inspected")
}

// A container that is not the installation's on a network the Up would
// re-create refuses it before anything is stopped, started or removed, with
// what the check before the start says.
func TestUpRefusesAnotherContainerOnTheNetworkBeforeStoppingAnything(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-web\nguest\n"},
	}
	r, cfg := networkRuntime(t, p)

	err := r.Up(context.Background(), cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "guest on systemd-demo-net")
	for _, verb := range []string{"daemon-reload", "--user stop ", "--user start ", "--user restart ", "network rm"} {
		assert.Equal(t, -1, p.index(verb), "%q ran:\n%s", verb, strings.Join(p.calls, "\n"))
	}
}

// One that attaches between that check and the re-create is seen by the look
// taken before the stops, and refuses it with nothing stopped.
func TestUpRefusesAContainerThatAttachesBeforeTheStops(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-web\n"},
		late:     "guest",
	}
	r, cfg := networkRuntime(t, p)

	err := r.Up(context.Background(), cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "guest on systemd-demo-net")
	for _, verb := range []string{"--user stop ", "--user start ", "network rm"} {
		assert.Equal(t, -1, p.index(verb), "%q ran:\n%s", verb, strings.Join(p.calls, "\n"))
	}
}

// One that attaches after the check makes Podman refuse the removal, the
// last guard; the installation's containers stopped for it are started again
// before the Up fails, so the failure leaves nothing down.
func TestUpStartsAgainWhatItStoppedWhenTheRemovalIsRefused(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-web\n"},
		rmFails:  true,
	}
	r, cfg := networkRuntime(t, p)

	err := r.Up(context.Background(), cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "systemd-demo-net")
	assert.Equal(t, -1, p.index("restart demo-net-network.service"))
	rm, start := p.index("network rm"), slices.IndexFunc(p.calls, func(c string) bool {
		return strings.Contains(c, "--user start ") && strings.Contains(c, "demo-web.service")
	})
	assert.True(t, rm >= 0 && start > rm, "the stopped service was not started again:\n%s", strings.Join(p.calls, "\n"))
}

// A one-shot of the installation, a migration or a task, on a changed network
// is not stopped under it: it refuses the Up as another container would, and
// the Up runs again once it is done.
func TestUpRefusesWhileAOneShotRunsOnTheNetwork(t *testing.T) {
	for name, container := range map[string]string{
		"the declared unit": "systemd-demo-migrate",
		"a run's copy":      "demo-migrate-run-1a2b",
	} {
		t.Run(name, func(t *testing.T) {
			p := &netPodman{
				labels:   map[string]string{"systemd-demo-net": "old"},
				attached: map[string]string{"systemd-demo-net": "systemd-demo-web\n" + container + "\n"},
			}
			r, cfg := networkRuntime(t, p)
			cfg = withFile(t, cfg, "demo-migrate.container",
				"[Container]\nImage=docker.io/library/busybox:1.36\nNetwork=demo-net.network\n\n[Service]\nType=oneshot\n")

			got, err := r.NetworkAttachments(context.Background(), cfg, nil)
			require.NoError(t, err)
			assert.Equal(t, []ports.NetworkAttachment{{Network: "systemd-demo-net", Container: container, OneOff: true}}, got)

			err = r.Up(context.Background(), cfg, ports.UpOptions{})
			require.Error(t, err)
			assert.Contains(t, err.Error(), container)
			assert.NotContains(t, err.Error(), "another project")
			assert.Contains(t, domain.AsError(err).Hint, "wait for it to finish")
			assert.Equal(t, -1, p.index("--user stop "), "stopped:\n%s", strings.Join(p.calls, "\n"))
		})
	}
}

// A service an earlier release ran, still installed because the Up removes no
// orphans, is started again after its network is re-created, as it ran before.
func TestUpStartsAgainAnInstalledServiceItStopped(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-old\n"},
	}
	r, cfg := networkRuntime(t, p)
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-old.container"), []byte(netWeb), 0o600))

	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	stop, start := p.index("stop demo-old.service"), slices.IndexFunc(p.calls, func(c string) bool {
		return strings.Contains(c, "--user start ") && strings.Contains(c, "demo-old.service")
	})
	assert.True(t, stop >= 0 && start > stop, "the installed service stopped for its network stayed down:\n%s",
		strings.Join(p.calls, "\n"))
}

// started reports a start of the unit run on a live context, after the
// command at index from.
func (p *netPodman) started(unit string, from int) bool {
	for _, c := range p.calls[from+1:] {
		if strings.Contains(c, "--user start ") && strings.Contains(c, unit) && !strings.HasPrefix(c, "cancelled: ") {
			return true
		}
	}
	return false
}

// renamedRuntime is an installation whose web service runs under the name an
// earlier release gave it, so the Up stops it before the reload and starts it
// again under the new one.
func renamedRuntime(t *testing.T, p *netPodman) (*Runtime, ports.RuntimeConfig) {
	t.Helper()
	r, cfg := networkRuntime(t, p)
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-web.container"),
		[]byte(netWeb+"ContainerName=demo-old-web\n"), 0o600))
	p.running = []string{"demo-old-web"}
	return r, cfg
}

// A renamed service stopped before the reload is started again when the Up
// fails after it, whether the network re-create is refused or the reload fails.
func TestUpStartsAgainARenamedServiceWhenItFailsAfterStoppingIt(t *testing.T) {
	for name, p := range map[string]*netPodman{
		"the re-create refused": {
			labels:   map[string]string{"systemd-demo-net": "old"},
			attached: map[string]string{"systemd-demo-net": "demo-old-web\n"},
			late:     "guest",
		},
		"the reload failed": {labels: map[string]string{}, reloadFails: true},
	} {
		t.Run(name, func(t *testing.T) {
			r, cfg := renamedRuntime(t, p)

			require.Error(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
			stop := p.index("stop demo-web.service")
			require.NotEqual(t, -1, stop, "the renamed service was not stopped:\n%s", strings.Join(p.calls, "\n"))
			assert.True(t, p.started("demo-web.service", stop),
				"the renamed service stayed stopped:\n%s", strings.Join(p.calls, "\n"))
		})
	}
}

// Interrupted as the network is removed, the services stopped for it are still
// started again: the recovery runs on a context the interrupt does not end.
func TestAnInterruptedReCreateStillStartsWhatItStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	p := &netPodman{
		labels:    map[string]string{"systemd-demo-net": "old"},
		attached:  map[string]string{"systemd-demo-net": "systemd-demo-web\n"},
		interrupt: cancel,
	}
	r, cfg := networkRuntime(t, p)

	require.Error(t, r.Up(ctx, cfg, ports.UpOptions{}))
	rm := p.index("network rm")
	require.NotEqual(t, -1, rm)
	assert.True(t, p.started("demo-web.service", rm),
		"the service stopped for the network stayed down:\n%s", strings.Join(p.calls, "\n"))
}

// A path that leaves the parameter copy as it is, a one-shot after the first
// Up, labels a network with the values the copy holds: the network unit reads
// those, so a network it creates now is created from them (#477).
func TestANetworkIsLabelledWithTheValuesItsUnitReads(t *testing.T) {
	dir := t.TempDir()
	cfg := bundleOf(t, "demo", map[string]string{"demo-net.network": netFile, "demo-web.container": netWeb})
	b, err := checkBundle(cfg)
	require.NoError(t, err)
	old := map[string]string{"MTU": "1400", "ODD": `a "quoted" \back $slash`}
	require.NoError(t, install(dir, b, old, installOptions{parameters: true, containers: true}))

	require.NoError(t, install(dir, b, map[string]string{"MTU": "1450"}, installOptions{}))
	u, _ := b.file("demo-net.network")
	data, err := os.ReadFile(filepath.Join(dir, "demo-net.network.d", dropIn))
	require.NoError(t, err)
	assert.Contains(t, string(data), "Label="+definitionLabel+"="+definition(u, old, "", nil)+"\n",
		"the label names values the network unit does not read")
}

func TestTheParameterCopyReadsBackAsItWasWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), parametersFile)
	want := map[string]string{"A": "1", "B": `a "quoted" \back $slash`, "C": ""}
	data, err := environmentFile(want)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, data, 0o600))
	got, err := readEnvironmentFile(path)
	require.NoError(t, err)
	assert.Equal(t, want, got)

	got, err = readEnvironmentFile(filepath.Join(t.TempDir(), "absent"))
	require.NoError(t, err)
	assert.Empty(t, got)
}

// renamedNetworkRuntime is an installation whose network was created under
// the name its file used to give it, demo-old-net, with the web service on it.
func renamedNetworkRuntime(t *testing.T, p *netPodman) (*Runtime, ports.RuntimeConfig) {
	t.Helper()
	p.labels = map[string]string{"demo-old-net": "whatever"}
	p.files = map[string]string{"demo-old-net": "demo-net.network"}
	r, cfg := networkRuntime(t, p)
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-net.network"),
		[]byte(netFile+"NetworkName=demo-old-net\n"), 0o600))
	return r, cfg
}

// A network whose NetworkName= changed exists under its old name only: what
// is on it refuses the re-create before anything is stopped or removed; with
// nothing else on it, its containers are stopped, the old network removed,
// and the unit creates the new one.
func TestUpReCreatesANetworkWhoseNameChanged(t *testing.T) {
	p := &netPodman{attached: map[string]string{"demo-old-net": "systemd-demo-web\nguest\n"}}
	r, cfg := renamedNetworkRuntime(t, p)

	got, err := r.NetworkAttachments(context.Background(), cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, []ports.NetworkAttachment{{Network: "demo-old-net", Container: "guest"}}, got)
	err = r.Up(context.Background(), cfg, ports.UpOptions{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "guest on demo-old-net")
	for _, verb := range []string{"daemon-reload", "--user stop ", "--user start ", "network rm"} {
		assert.Equal(t, -1, p.index(verb), "%q ran:\n%s", verb, strings.Join(p.calls, "\n"))
	}

	p.attached["demo-old-net"] = "systemd-demo-web\n"
	refused := len(p.calls) - 1
	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	stop, rm := p.index("stop demo-web.service"), p.index("network rm demo-old-net")
	restart := p.index("restart demo-net-network.service")
	assert.True(t, stop > refused && stop < rm && rm < restart && p.started("demo-web.service", restart),
		"want stop, rm of the old name, restart of the unit, start:\n%s", strings.Join(p.calls, "\n"))
}

// A rename that fails once the new file is installed, here at the removal
// Podman refuses, is found again by the next Up: the old network carries the
// file it was created from, whatever is installed now.
func TestARetryAfterAFailedRenameStillFindsTheOldNetwork(t *testing.T) {
	p := &netPodman{attached: map[string]string{"demo-old-net": "systemd-demo-web\n"}, rmFails: true}
	r, cfg := renamedNetworkRuntime(t, p)
	require.Error(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	failed := len(p.calls) - 1

	p.rmFails = false
	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	rm := slices.IndexFunc(p.calls[failed+1:], func(c string) bool { return strings.Contains(c, "network rm demo-old-net") })
	assert.NotEqual(t, -1, rm, "the retry did not find the network under its old name:\n%s",
		strings.Join(p.calls[failed+1:], "\n"))
}

// A network created before networks carried the file they come from is still
// found under the name its installed file gave it (round 7).
func TestUpReCreatesARenamedNetworkCreatedWithoutTheFileLabel(t *testing.T) {
	p := &netPodman{attached: map[string]string{"demo-old-net": "systemd-demo-web\n"}}
	r, cfg := renamedNetworkRuntime(t, p)
	p.files = nil

	require.NoError(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	assert.NotEqual(t, -1, p.index("network rm demo-old-net"),
		"the network under its old name was not found:\n%s", strings.Join(p.calls, "\n"))
}

// A service the network re-create stopped that was due a restart comes back
// even when the start of another fails before the restarts run.
func TestUpBringsBackWhatItStoppedWhenAStartFails(t *testing.T) {
	p := &netPodman{
		labels:     map[string]string{"systemd-demo-net": "old"},
		attached:   map[string]string{"systemd-demo-net": "systemd-demo-web\n"},
		running:    []string{"systemd-demo-web"},
		startFails: "demo-worker.service",
	}
	r, cfg := networkRuntime(t, p)

	require.Error(t, r.Up(context.Background(), cfg, ports.UpOptions{Services: []string{"web", "worker"}}))
	rm := p.index("network rm systemd-demo-net")
	require.NotEqual(t, -1, rm)
	assert.True(t, p.started("demo-web.service", rm) || p.index("restart demo-web.service") > rm,
		"the service stopped for its network stayed down:\n%s", strings.Join(p.calls, "\n"))
}

// withFile adds a file to the configuration's bundle.
func withFile(t *testing.T, cfg ports.RuntimeConfig, name, text string) ports.RuntimeConfig {
	t.Helper()
	path := filepath.Join(cfg.WorkingDir, name)
	require.NoError(t, os.WriteFile(path, []byte(text), 0o600))
	cfg.Files = append(cfg.Files, path)
	return cfg
}

// The label the network is created with is its definition, so the next Up
// can tell a changed value from an unchanged one.
func TestTheNetworkDropInCarriesItsDefinition(t *testing.T) {
	u := unitFile{name: "demo-net.network", kind: kindNetwork, text: []byte(netFile)}
	got := string(dropInFor(u, "/p/parameters.env", "abc", ""))
	assert.Contains(t, got, "[Network]\nLabel="+definitionLabel+"=abc\n")
}

func TestNetworkAttachmentsNamesWhatIsNotTheInstallations(t *testing.T) {
	p := &netPodman{
		labels:   map[string]string{"systemd-demo-net": "old"},
		attached: map[string]string{"systemd-demo-net": "systemd-demo-web\nguest\n"},
	}
	r, cfg := networkRuntime(t, p)

	got, err := r.NetworkAttachments(context.Background(), cfg, nil)
	require.NoError(t, err)
	assert.Equal(t, []ports.NetworkAttachment{{Network: "systemd-demo-net", Container: "guest"}}, got)
	assert.Equal(t, -1, p.index("network rm"), "the check changed something")
	assert.Equal(t, -1, p.index("stop"), "the check stopped something")
}

func TestNetworkAttachmentsWithNoNetworkChanging(t *testing.T) {
	p := &netPodman{attached: map[string]string{"systemd-demo-net": "guest\n"}}
	r, cfg := networkRuntime(t, p)
	p.labels = map[string]string{"systemd-demo-net": netDefinition(t, cfg)}

	got, err := r.NetworkAttachments(context.Background(), cfg, nil)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.Equal(t, -1, p.index("--filter network="), "an unchanged network's containers were listed")
}

// A renamed service stopped before the reload comes back when the start of
// another fails, though no network stopped it.
func TestUpBringsBackARenamedServiceWhenAStartFails(t *testing.T) {
	p := &netPodman{startFails: "demo-worker.service"}
	r, cfg := renamedRuntime(t, p)
	p.labels = map[string]string{"systemd-demo-net": netDefinition(t, cfg)}

	require.Error(t, r.Up(context.Background(), cfg, ports.UpOptions{}))
	failed := -1
	for i, c := range p.calls {
		if strings.Contains(c, "--user start ") && strings.Contains(c, "demo-worker.service") {
			failed = i
			break
		}
	}
	require.NotEqual(t, -1, failed, "no start failed:\n%s", strings.Join(p.calls, "\n"))
	assert.True(t, p.started("demo-web.service", failed),
		"the renamed service stayed stopped:\n%s", strings.Join(p.calls, "\n"))
}
