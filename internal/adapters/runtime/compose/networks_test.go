package compose_test

import (
	"context"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The shapes Docker 29.7.2 and Compose 5.5.1 printed for a project whose two
// networks change their MTU while a container of no project is on one of them
// (.telltale/logs/network-change.md, step 0): the dry run's progress on stderr, one line
// per network from `network inspect`, and the project's own containers.
// Compose 5.7.1 prints a network's progress the same way.
const dryRunTwoNetworks = `{"id":"Container demo-edge-1","status":"Working","text":"Stopping"}
{"id":"Network demo_edge","status":"Working","text":"Removing"}
{"id":"Network demo_edge","status":"Done","text":"Removed"}
{"id":"Network demo_egress","status":"Working","text":"Removing"}
{"id":"Network demo_egress","status":"Working","text":"Creating"}
{"id":"Container demo-gate-1","status":"Working","text":"Recreate"}
`

func TestNetworkAttachmentsNamesWhatIsNotTheProjects(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
	runner.OnOutput("config --format json gate edge", gateEdgeConfig)
	runner.OnOutput("config --format json", reconnectConfig)
	runner.OnOutput("network inspect", "demo_edge\tguest\tdemo-edge-1\ndemo_egress\tdemo-edge-1\tdemo-gate-1\n")
	runner.OnOutput("ps --all", "demo-edge-1\ndemo-gate-1\n")

	got, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate", "edge"})
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.NetworkAttachment{{Network: "demo_edge", Container: "guest"}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("attachments = %+v, want only the guest on demo_edge", got)
	}
	// The same up, dry, naming every service linked to gate and edge, and no
	// other: no service but them is on egress or edge. And nothing started.
	if !runner.Ran("--project-name demo") || !runner.Ran("--dry-run up --detach edge gate") || runner.Ran("plain") {
		t.Errorf("the dry run was not of this up:\n%s", runner.CommandLines())
	}
	if !runner.Ran("network inspect --format") || !runner.Ran("demo_edge demo_egress") {
		t.Errorf("the networks it re-creates were not inspected:\n%s", runner.CommandLines())
	}
}

// A `compose run` container is the project's, and `ps --all` lists it, but
// Compose's own re-create stops none of them, so it keeps the network in use:
// it is reported, as the project's one-off run (.telltale/logs/quadlet-network.md,
// round 2).
func TestNetworkAttachmentsReportsTheProjectsOneOffRun(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
	runner.OnOutput("network inspect", "demo_edge\tdemo-edge-1\tdemo-edge-run-1a2b\ndemo_egress\tdemo-gate-1\n")
	runner.OnOutput("ps --all", "demo-edge-1\ndemo-gate-1\ndemo-edge-run-1a2b\n")
	runner.OnOutput("container inspect", "/demo-edge-1\tFalse\n/demo-edge-run-1a2b\tTrue\n/demo-gate-1\tFalse\n")

	got, err := r.NetworkAttachments(context.Background(), cfg(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []ports.NetworkAttachment{{Network: "demo_edge", Container: "demo-edge-run-1a2b", OneOff: true}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("attachments = %+v, want the run as the project's one-off", got)
	}
}

// A run that exits and is removed between the listing and the read makes
// `container inspect` exit non-zero with the others still printed: those are
// read, and the one that went is on no network. Nothing read at all still fails.
func TestNetworkAttachmentsReadsWhatInspectCouldOfARunThatWentAway(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
	runner.OnOutput("network inspect", "demo_edge\tdemo-edge-1\tdemo-edge-run-1a2b\tdemo-edge-run-gone\n")
	runner.OnOutput("ps --all", "demo-edge-1\ndemo-edge-run-1a2b\ndemo-edge-run-gone\n")
	runner.OnPartial("container inspect", 1, "/demo-edge-1\tFalse\n/demo-edge-run-1a2b\tTrue\n",
		"Error: No such object: demo-edge-run-gone")

	got, err := r.NetworkAttachments(context.Background(), cfg(), nil)
	if err != nil {
		t.Fatalf("a run that went away failed the check: %v", err)
	}
	want := []ports.NetworkAttachment{{Network: "demo_edge", Container: "demo-edge-run-1a2b", OneOff: true}}
	if len(got) != 1 || got[0] != want[0] {
		t.Fatalf("attachments = %+v, want the run still there", got)
	}

	r, runner = newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
	runner.OnOutput("network inspect", "demo_edge\tdemo-edge-1\n")
	runner.OnOutput("ps --all", "demo-edge-1\n")
	runner.OnExit("container inspect", 1, "Cannot connect to the Docker daemon")
	if _, err := r.NetworkAttachments(context.Background(), cfg(), nil); err == nil {
		t.Fatal("an inspect that read nothing was taken for an answer")
	}
}

// Output cut short can leave out a container still on the network, so the
// check does not answer from it.
func TestNetworkAttachmentsRefusesToAnswerFromOutputCutShort(t *testing.T) {
	for name, cut := range map[string]string{"network inspect": "network inspect", "container inspect": "container inspect"} {
		t.Run(name, func(t *testing.T) {
			r, runner := newRuntime()
			runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
			attached := exec.Result{Stdout: "demo_edge\tdemo-edge-1\tdemo-edge-run-1a2b\n"}
			inspected := exec.Result{Stdout: "/demo-edge-1\tFalse\n"}
			if cut == "network inspect" {
				attached.Truncated = true
			} else {
				inspected.Truncated = true
			}
			runner.On("network inspect", attached)
			runner.OnOutput("ps --all", "demo-edge-1\ndemo-edge-run-1a2b\n")
			runner.On("container inspect", inspected)

			if got, err := r.NetworkAttachments(context.Background(), cfg(), nil); err == nil {
				t.Fatalf("answered %+v from output cut short", got)
			}
		})
	}
}

// A Compose older than 2.36 ignores COMPOSE_PROGRESS and prints plain lines.
func TestNetworkAttachmentsReadsPlainProgress(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: " Network demo_egress Removing \n Network demo_egress Removed \n"})
	runner.OnOutput("network inspect", "demo_egress\tother-app-1\n")
	runner.OnOutput("ps --all", "demo-gate-1\n")

	got, err := r.NetworkAttachments(context.Background(), cfg(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Container != "other-app-1" || got[0].Network != "demo_egress" {
		t.Fatalf("attachments = %+v", got)
	}
}

// Compose 2.38.2, the GitHub runners', reports a diverged network only once it
// is gone (`progress.RemovedEvent`), and its plain dry run prefixes every line.
func TestNetworkAttachmentsReadsCompose2Progress(t *testing.T) {
	for name, stderr := range map[string]string{
		"json":  `{"dry-run":true,"id":"Network demo_egress","text":"Removed"}` + "\n",
		"plain": " DRY-RUN MODE -  Network demo_egress Removed \n",
	} {
		t.Run(name, func(t *testing.T) {
			r, runner := newRuntime()
			runner.On("--dry-run up", exec.Result{Stderr: stderr})
			runner.OnOutput("network inspect", "demo_egress\tother-app-1\n")
			runner.OnOutput("ps --all", "demo-gate-1\n")

			got, err := r.NetworkAttachments(context.Background(), cfg(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0].Container != "other-app-1" || got[0].Network != "demo_egress" {
				t.Fatalf("attachments = %+v", got)
			}
		})
	}
}

// A start that re-creates no network asks nothing more.
func TestNetworkAttachmentsWithNothingReCreated(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: `{"id":"Container demo-gate-1","status":"Done","text":"Running"}` + "\n"})

	got, err := r.NetworkAttachments(context.Background(), cfg(), nil)
	if err != nil || len(got) != 0 {
		t.Fatalf("attachments = %+v, err = %v", got, err)
	}
	if runner.Ran("network inspect") {
		t.Error("networks were inspected when none is re-created")
	}
}

// Unable to list its own containers, it cannot tell them from another
// project's, and says so rather than naming its own.
func TestNetworkAttachmentsFailsWhenItCannotTellItsOwn(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up", exec.Result{Stderr: dryRunTwoNetworks})
	runner.OnOutput("network inspect", "demo_edge\tdemo-edge-1\n")
	runner.OnExit("ps --all", 1, "Cannot connect to the Docker daemon")

	if _, err := r.NetworkAttachments(context.Background(), cfg(), nil); err == nil {
		t.Fatal("an unreadable project was read as one with no containers")
	}
}

func TestNetworkAttachmentsFailsWithTheDryRun(t *testing.T) {
	r, runner := newRuntime()
	runner.OnExit("--dry-run up", 1, "unknown flag: --dry-run")

	_, err := r.NetworkAttachments(context.Background(), cfg(), nil)
	if err == nil || !strings.Contains(domain.AsError(err).Message, "networks") {
		t.Fatalf("err = %v", err)
	}
}

// The shapes Docker 29.7.2 and Compose 5.5.1 printed for a project a failed
// change left with gate disconnected from egress (.telltale/logs/network-change.md,
// review of #475): the resolved configuration, each container's own record of
// its networks, and the networks that exist. A `compose run` container is not
// the service's.
const (
	reconnectConfig = `{"services":{"gate":{"networks":{"egress":null}},` +
		`"edge":{"networks":{"edge":null,"egress":null}},"host":{"network_mode":"host"},` +
		`"plain":{"networks":{"default":null}}},` +
		`"networks":{"egress":{"name":"demo_egress"},"edge":{"name":"demo_edge"},"default":{"name":"demo_default"}}}`
	reconnectContainers = "gate\tFalse\t/demo-gate-1\n" +
		"edge\tFalse\t/demo-edge-1\tdemo_edge\tdemo_egress\n" +
		"gate\tTrue\t/demo-gate-run-1\n" +
		"host\tFalse\t/demo-host-1\thost\n" +
		"plain\tFalse\t/demo-plain-1\n"
)

// What `compose config gate` prints for the same project: gate alone.
const gateConfig = `{"services":{"gate":{"networks":{"egress":null}}},"networks":{"egress":{"name":"demo_egress"}}}`

// And `compose config gate edge`: the two of them.
const gateEdgeConfig = `{"services":{"gate":{"networks":{"egress":null}},"edge":{"networks":{"edge":null,"egress":null}}},` +
	`"networks":{"egress":{"name":"demo_egress"},"edge":{"name":"demo_edge"}}}`

func scriptReconnect(networks string) (*compose.Runtime, *fakes.Scripted) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "aaa\nbbb\nccc\nddd\neee\n")
	runner.OnOutput("container inspect", reconnectContainers)
	runner.OnOutput("config --format json", reconnectConfig)
	runner.OnOutput("network ls", networks)
	return r, runner
}

// Reconnect attaches each of the services' containers to every existing
// network its service declares and it is not on, before the up: the up's
// re-create of that network can then disconnect it, and replaces the
// container with its anonymous volumes, where removing it lost them (#474).
func TestUpReconnectsAContainerMissingFromADeclaredNetwork(t *testing.T) {
	r, runner := scriptReconnect("bridge\nhost\ndemo_edge\ndemo_egress\ndemo_default\n")

	err := r.Up(context.Background(), cfg(), ports.UpOptions{
		Services: []string{"gate", "edge"}, ForceRecreate: true, Reconnect: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	connect, up := -1, -1
	var connects []string
	for i, c := range runner.Calls() {
		line := strings.Join(c.Argv, " ")
		switch {
		case strings.Contains(line, "network connect"):
			connect = i
			connects = append(connects, line[strings.Index(line, "network connect"):])
		case strings.Contains(line, " up --detach"):
			up = i
		}
	}
	if len(connects) != 1 || connects[0] != "network connect demo_egress demo-gate-1" {
		t.Fatalf("connects = %q, want only gate to egress:\n%s", connects, runner.CommandLines())
	}
	if up < 0 || connect > up {
		t.Fatalf("want the connect before the up:\n%s", runner.CommandLines())
	}
	if runner.Ran(" rm ") {
		t.Errorf("a container was removed:\n%s", runner.CommandLines())
	}
}

// With no service named it covers the project: a service on the default
// network is reconnected to it, and one on the host network to nothing.
func TestUpReconnectsTheWholeProject(t *testing.T) {
	r, runner := scriptReconnect("bridge\nhost\ndemo_edge\ndemo_egress\ndemo_default\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Reconnect: true}); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"network connect demo_egress demo-gate-1", "network connect demo_default demo-plain-1"} {
		if !runner.Ran(want) {
			t.Errorf("did not run %q:\n%s", want, runner.CommandLines())
		}
	}
	if runner.Ran("demo-host-1") {
		t.Errorf("a host-network container was connected:\n%s", runner.CommandLines())
	}
}

// A network that does not exist is created by the up, and a container cannot
// be connected to it before.
func TestUpReconnectsNothingToAMissingNetwork(t *testing.T) {
	r, runner := scriptReconnect("bridge\nhost\ndemo_edge\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, Reconnect: true}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("network connect") {
		t.Errorf("connected to a network that does not exist:\n%s", runner.CommandLines())
	}
}

// `network connect` gives the endpoint none of the aliases or addresses Compose
// gives it, so `web` stops resolving, and an up that keeps the container keeps
// it so (.telltale/logs/network-change.md, attempt 3). A container reconnected is
// re-created, as a re-create keeps its anonymous volumes.
func TestUpReCreatesWhatItReconnected(t *testing.T) {
	r, runner := scriptReconnect("bridge\nhost\ndemo_edge\ndemo_egress\ndemo_default\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Reconnect: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate") {
		t.Errorf("the up after a reconnect kept the reconnected containers:\n%s", runner.CommandLines())
	}
}

func TestUpReCreatesNothingWhenNothingWasReconnected(t *testing.T) {
	r, runner := scriptReconnect("bridge\nhost\ndemo_edge\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, Reconnect: true}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("--force-recreate") {
		t.Errorf("re-created with nothing reconnected:\n%s", runner.CommandLines())
	}
}

func TestUpWithoutReconnectConnectsNothing(t *testing.T) {
	r, runner := scriptReconnect("demo_edge\ndemo_egress\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("network connect") || runner.Ran(" rm ") {
		t.Errorf("a container was connected or removed:\n%s", runner.CommandLines())
	}
}

// Compose stops only the services an up names before removing a network they
// share, so another service on it keeps it in use and the removal always fails
// (.telltale/logs/network-shared.md, step 0). The up names every service on a network it
// re-creates (#476).
func TestUpWidensToEveryServiceOnANetworkItReCreates(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: `{"id":"Network demo_egress","text":"Removed"}` + "\n"})
	runner.OnOutput("config --format json", reconnectConfig)

	err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true, Wait: true})
	if err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate edge") {
		t.Errorf("the up named only the service changed:\n%s", runner.CommandLines())
	}
	if !runner.Ran("--wait gate edge") {
		t.Errorf("the wait left out the service brought in:\n%s", runner.CommandLines())
	}
}

// A service brought in for one network may declare another the up re-creates,
// with services of its own.
func TestUpWidensUntilNoServiceIsAdded(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n Network demo_edge Removed \n"})
	runner.OnOutput("config --format json gate edge", `{"services":{"gate":{"networks":{"egress":null}},`+
		`"edge":{"networks":{"edge":null,"egress":null}}},`+
		`"networks":{"egress":{"name":"demo_egress"},"edge":{"name":"demo_edge"}}}`)
	runner.OnOutput("config --format json gate", gateConfig)
	runner.OnOutput("config --format json", `{"services":{"gate":{"networks":{"egress":null}},`+
		`"edge":{"networks":{"edge":null,"egress":null}},"side":{"networks":{"edge":null}}},`+
		`"networks":{"egress":{"name":"demo_egress"},"edge":{"name":"demo_edge"}}}`)

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate edge side") {
		t.Errorf("the up left out a service on a network it re-creates:\n%s", runner.CommandLines())
	}
}

// The dry run names the services linked to those named, so it names networks
// the services named are not on: those bring in nothing, and are not the up's
// to re-create.
func TestUpLeavesOutANetworkNoServiceNamedIsOn(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach edge gate", exec.Result{Stderr: " Network demo_edge Removed \n"})
	runner.OnOutput("config --format json gate", gateConfig)
	runner.OnOutput("config --format json", reconnectConfig)

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate") || runner.Ran("--force-recreate gate edge") {
		t.Errorf("want the up of gate alone:\n%s", runner.CommandLines())
	}
	got, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"})
	if err != nil || len(got) != 0 || runner.Ran("network inspect") {
		t.Errorf("attachments = %+v, %v; want none and no network inspected:\n%s", got, err, runner.CommandLines())
	}
}

// An up brings up what the services named depend on, and one behind a profile
// when it is named: `compose config` of the services says which networks are
// theirs. The dry run names the one behind the profile, which the whole
// project's leaves out (.telltale/logs/network-shared.md, Compose 5.7).
func TestUpWidensForWhatTheServicesNamedDependOn(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach db gate job other", exec.Result{Stderr: " Network demo_data Removed \n Network demo_jobs Removed \n"})
	runner.OnOutput("config --format json gate job", `{"services":{"gate":{"networks":{"egress":null}},`+
		`"db":{"networks":{"data":null}},"job":{"networks":{"jobs":null}}},`+
		`"networks":{"egress":{"name":"demo_egress"},"data":{"name":"demo_data"},"jobs":{"name":"demo_jobs"}}}`)
	runner.OnOutput("config --format json", `{"services":{"gate":{"networks":{"egress":null}},`+
		`"db":{"networks":{"data":null}},"other":{"networks":{"data":null}}},`+
		`"networks":{"egress":{"name":"demo_egress"},"data":{"name":"demo_data"}}}`)
	runner.OnOutput("network inspect", "demo_data\tdemo-db-1\tdemo-other-1\ndemo_jobs\tguest\n")
	runner.OnOutput("ps --all", "demo-db-1\ndemo-other-1\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate", "job"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate job db other") {
		t.Errorf("the up left out a service on the network of what gate depends on:\n%s", runner.CommandLines())
	}
	got, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate", "job"})
	if err != nil || len(got) != 1 || got[0] != (ports.NetworkAttachment{Network: "demo_jobs", Container: "guest"}) {
		t.Errorf("attachments = %+v, %v; want the guest on demo_jobs:\n%s", got, err, runner.CommandLines())
	}
	if !runner.Ran("demo_data demo_jobs") {
		t.Errorf("the networks of what the up brings up were not inspected:\n%s", runner.CommandLines())
	}
}

// A service linked to those named can still fail a dry run that names it,
// here edge on an external volume that does not exist, where the dry run of
// the services named gets through: that one is asked instead, as before
// Compose 5.7.
func TestADryRunAnotherServiceFailsFallsBackToTheServicesNamed(t *testing.T) {
	r, runner := newRuntime()
	runner.OnExit("--dry-run up --detach edge gate", 1, `external volume "demo_vault" not found`)
	runner.On("--dry-run up --detach gate", exec.Result{Stderr: " Network demo_egress Removed \n"})
	runner.OnOutput("config --format json gate edge", gateEdgeConfig)
	runner.OnOutput("config --format json gate", gateConfig)
	runner.OnOutput("config --format json", reconnectConfig)
	runner.OnOutput("network inspect", "demo_egress\tdemo-edge-1\tdemo-gate-1\n")
	runner.OnOutput("ps --all", "demo-edge-1\ndemo-gate-1\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate edge") {
		t.Errorf("the up was not widened from the dry run of gate:\n%s", runner.CommandLines())
	}
	if runner.Ran("--dry-run up --detach gate edge") {
		t.Errorf("the dry run after the failed one named edge again:\n%s", runner.CommandLines())
	}
	if got, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"}); err != nil || len(got) != 0 {
		t.Errorf("attachments = %+v, %v; want none and no error:\n%s", got, err, runner.CommandLines())
	}
}

// Progress cut short can leave out a network it removes later, so it is no
// answer rather than one that re-creates less: the check says so, and the up
// starts what it was named.
func TestADryRunCutShortIsNoAnswer(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n", Truncated: true})
	runner.OnOutput("config --format json", reconnectConfig)

	_, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"})
	if err == nil || !strings.Contains(domain.AsError(err).Message, "cut short") {
		t.Fatalf("err = %v, want the progress cut short:\n%s", err, runner.CommandLines())
	}
	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate") || runner.Ran("--force-recreate gate edge") {
		t.Errorf("want the up of gate alone:\n%s", runner.CommandLines())
	}
}

// The dry run names the services named and those linked to them through a
// network or a dependency, so a service on a network of its own whose start
// fails, plain here, cannot fail it. Compose 5.7's dry run of gate alone would
// name no network edge shares (.telltale/logs/network-shared.md, F4).
func TestADryRunNamesOnlyTheServicesLinkedToThoseNamed(t *testing.T) {
	r, runner := newRuntime()
	runner.OnExit("--dry-run up --detach edge gate plain", 1, `external volume "demo_vault" not found`)
	runner.On("--dry-run up --detach edge gate", exec.Result{Stderr: " Network demo_egress Removed \n"})
	runner.On("--dry-run up --detach gate", exec.Result{Stderr: `{"level":"warning","msg":"network \"demo_egress\" config has changed but it is still used by edge, outside the current service selection: not recreated"}` + "\n"})
	runner.OnOutput("config --format json gate edge", gateEdgeConfig)
	runner.OnOutput("config --format json gate", gateConfig)
	runner.OnOutput("config --format json", reconnectConfig)

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate edge") {
		t.Errorf("the up was not widened to edge:\n%s", runner.CommandLines())
	}
	if runner.Ran("plain") {
		t.Errorf("the dry run named a service not linked to gate:\n%s", runner.CommandLines())
	}
}

// A Compose that cannot dry-run starts what it was named, as before.
func TestUpWithAFailedDryRunStartsWhatItWasNamed(t *testing.T) {
	r, runner := newRuntime()
	runner.OnExit("--dry-run up", 1, "unknown flag: --dry-run")
	runner.OnOutput("config --format json", reconnectConfig)

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate") || runner.Ran("--force-recreate gate edge") {
		t.Errorf("want the up of gate alone:\n%s", runner.CommandLines())
	}
}

// A configuration it cannot read says nothing about which services share the
// network, so it is not taken for one that adds none.
func TestAnUnreadableConfigurationIsNoAnswer(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n"})
	runner.OnExit("config --format json", 1, "yaml: line 3: did not find expected key")

	if _, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"}); err == nil {
		t.Fatalf("the check answered without the configuration:\n%s", runner.CommandLines())
	}
	// Forced, so the start is told from the dry run's own command line.
	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("up --detach --force-recreate gate") {
		t.Errorf("want the up of what it was named:\n%s", runner.CommandLines())
	}
}

// The configuration of the services as widened so far is read too, and one
// it cannot read is no answer either.
func TestAnUnreadableConfigurationOfTheServicesIsNoAnswer(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n"})
	runner.OnExit("config --format json gate", 1, "service \"gate\" has neither an image nor a build context")
	runner.OnOutput("config --format json", reconnectConfig)

	if _, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"}); err == nil {
		t.Fatalf("the check answered without the services' configuration:\n%s", runner.CommandLines())
	}
}

// The whole project already names every service.
func TestUpOfTheWholeProjectRunsNoDryRun(t *testing.T) {
	r, runner := newRuntime()

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("--dry-run") {
		t.Errorf("an up of the whole project ran a dry run:\n%s", runner.CommandLines())
	}
}

// The check sees what the widened up re-creates: here a network only the
// service brought in uses, with another project's container on it.
func TestNetworkAttachmentsSeesWhatTheWidenedUpReCreates(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n Network demo_edge Removed \n"})
	runner.OnOutput("config --format json gate edge", reconnectConfig)
	runner.OnOutput("config --format json gate", gateConfig)
	runner.OnOutput("config --format json", reconnectConfig)
	runner.OnOutput("network inspect", "demo_egress\tdemo-edge-1\tdemo-gate-1\ndemo_edge\tguest\tdemo-edge-1\n")
	runner.OnOutput("ps --all", "demo-edge-1\ndemo-gate-1\n")

	got, err := r.NetworkAttachments(context.Background(), cfg(), []string{"gate"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0] != (ports.NetworkAttachment{Network: "demo_edge", Container: "guest"}) {
		t.Fatalf("attachments = %+v, want the guest on demo_edge", got)
	}
	if !runner.Ran("network inspect --format") || !runner.Ran("demo_egress demo_edge") {
		t.Errorf("the networks the widened up re-creates were not inspected:\n%s", runner.CommandLines())
	}
}

// The undo's reconnect covers the services the up brings in, which a failed
// change may have left off the network as well.
func TestUpReconnectsTheServicesItBringsIn(t *testing.T) {
	r, runner := newRuntime()
	runner.On("--dry-run up --detach", exec.Result{Stderr: " Network demo_egress Removed \n"})
	runner.OnOutput("ps --all --quiet", "aaa\nbbb\n")
	runner.OnOutput("container inspect", "gate\tFalse\t/demo-gate-1\tdemo_egress\nedge\tFalse\t/demo-edge-1\tdemo_edge\n")
	runner.OnOutput("config --format json", reconnectConfig)
	runner.OnOutput("network ls", "demo_edge\ndemo_egress\n")

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, Reconnect: true}); err != nil {
		t.Fatal(err)
	}
	if !runner.Ran("network connect demo_egress demo-edge-1") {
		t.Errorf("the service brought in was not reconnected:\n%s", runner.CommandLines())
	}
}
