package compose_test

import (
	"context"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// The shapes Docker 29.7.2 and Compose 5.5.1 printed for a project whose two
// networks change their MTU while a container of no project is on one of them
// (logs/network-change.md, step 0): the dry run's progress on stderr, one line
// per network from `network inspect`, and the project's own containers.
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
	// The same up, dry: the services named, and nothing started.
	if !runner.Ran("--project-name demo") || !runner.Ran("--dry-run up --detach gate edge") {
		t.Errorf("the dry run was not of this up:\n%s", runner.CommandLines())
	}
	if !runner.Ran("network inspect --format") || !runner.Ran("demo_edge demo_egress") {
		t.Errorf("the networks it re-creates were not inspected:\n%s", runner.CommandLines())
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

// RemoveFirst removes the named services' containers, stopping them, before
// the up that re-creates them: a container a failed change left disconnected
// is then not there for Compose to disconnect again (#474).
func TestUpRemovesTheServicesFirst(t *testing.T) {
	r, runner := newRuntime()

	err := r.Up(context.Background(), cfg(), ports.UpOptions{
		Services: []string{"gate", "edge"}, ForceRecreate: true, RemoveFirst: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	var rm, up = -1, -1
	for i, c := range runner.Calls() {
		line := strings.Join(c.Argv, " ")
		switch {
		case strings.Contains(line, "rm --stop --force gate edge"):
			rm = i
		case strings.Contains(line, " up --detach"):
			up = i
		}
	}
	if rm < 0 || up < 0 || rm > up {
		t.Fatalf("want rm --stop --force of the services before up:\n%s", runner.CommandLines())
	}
}

func TestUpWithoutRemoveFirstRemovesNothing(t *testing.T) {
	r, runner := newRuntime()

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"gate"}, ForceRecreate: true}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran(" rm ") {
		t.Errorf("a container was removed:\n%s", runner.CommandLines())
	}
}
