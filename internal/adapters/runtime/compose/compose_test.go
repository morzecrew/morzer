package compose_test

import (
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The acceptance run drives this adapter against real Docker, which proves the
// happy paths and nothing else: a healthy daemon does not report a container
// that exited 137, a pull that cannot reach a registry, or a `ps` whose output
// shape changed between Compose versions.
//
// A scripted runner supplies those answers. What is under test is the adapter's
// reading of them -- which is all this adapter is.

func newRuntime() (*compose.Runtime, *fakes.Scripted) {
	runner := fakes.NewScripted()
	return compose.New(runner), runner
}

func cfg() ports.RuntimeConfig {
	return ports.RuntimeConfig{
		Product:    "demo",
		Files:      []string{"/rel/compose.yaml"},
		WorkingDir: "/rel",
		Env:        map[string]string{"DEMO_PARAM_HTTP_PORT": "18080"},
	}
}

func TestValidateReturnsTheMergedConfigAndItsServices(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"web":{},"api":{},"db":{}}}`)

	rendered, err := r.Validate(context.Background(), cfg())
	if err != nil {
		t.Fatalf("Validate: %v", err)
	}
	// Sorted, so a plan and a diff are stable between runs.
	if got := strings.Join(rendered.Services, ","); got != "api,db,web" {
		t.Errorf("services = %q, want them sorted", got)
	}
	if len(rendered.Config) == 0 {
		t.Error("the merged configuration was not returned")
	}

	// The project and every file must reach the command line, or Compose
	// merges a different set than the release declares.
	if !runner.Ran("--project-name demo") || !runner.Ran("--file /rel/compose.yaml") {
		t.Errorf("the project or its files did not reach compose:\n%s", runner.CommandLines())
	}
}

func TestValidateReportsAnInvalidConfiguration(t *testing.T) {
	r, runner := newRuntime()
	runner.OnError("config", &exec.ExitError{
		ExitCode: 15,
		Stderr:   "services.web.ports: invalid port specification",
	})

	_, err := r.Validate(context.Background(), cfg())
	if err == nil {
		t.Fatal("an invalid compose file was accepted")
	}
	// The remedy names the command an operator can run to see the whole
	// diagnostic, rather than reprinting a truncated one.
	if !strings.Contains(err.Error(), "compose configuration is invalid") {
		t.Errorf("the error does not say what failed: %v", err)
	}
}

// The step line shows the message alone, so Compose's own diagnostic is in it:
// "compose configuration is invalid" named no cause for a variable nothing set
// (#298). The last line, since Compose prints its warnings before the error.
func TestValidateSaysWhatComposeObjected(t *testing.T) {
	r, runner := newRuntime()
	runner.OnError("config", &exec.ExitError{
		ExitCode: 15,
		Stderr: "WARN[0000] The \"DOTDASH_LOG\" variable is not set. Defaulting to a blank string.\n" +
			"required variable DOTDASH_IMAGE_XRAY is missing a value: set by morzer\n",
	})

	_, err := r.Validate(context.Background(), cfg())

	want := "compose configuration is invalid: required variable DOTDASH_IMAGE_XRAY is missing a value: set by morzer"
	if got := domain.AsError(err).Message; got != want {
		t.Errorf("message %q, want %q", got, want)
	}
}

func TestValidateReportsOutputItCannotParse(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", "this is not json")

	if _, err := r.Validate(context.Background(), cfg()); err == nil {
		t.Fatal("unparseable compose output was accepted")
	}
}

// TestPullFetchesTheManifestsImages pins the defect the acceptance run found
// once already: `docker compose pull` ignores the image list it is given, so
// the release would pull whatever the Compose file happened to name.
func TestPullFetchesTheManifestsImages(t *testing.T) {
	r, runner := newRuntime()
	// Nothing is present locally, so everything must be fetched.
	runner.OnError("image inspect", &exec.ExitError{ExitCode: 1, Stderr: "No such image"})

	images := []string{
		"registry.example/demo/app@sha256:aaa",
		"registry.example/demo/db@sha256:bbb",
	}
	if err := r.Pull(context.Background(), cfg(), images); err != nil {
		t.Fatalf("Pull: %v", err)
	}

	for _, ref := range images {
		if !runner.Ran("pull " + ref) {
			t.Errorf("%s was never pulled:\n%s", ref, runner.CommandLines())
		}
	}
}

// TestPullSkipsWhatIsAlreadyLocal is what lets a machine boot without network.
func TestPullSkipsWhatIsAlreadyLocal(t *testing.T) {
	r, runner := newRuntime()
	// `image inspect` succeeding means the image is here already.
	runner.OnOutput("image inspect", "sha256:aaa")

	if err := r.Pull(context.Background(), cfg(),
		[]string{"registry.example/demo/app@sha256:aaa"}); err != nil {
		t.Fatalf("Pull: %v", err)
	}
	if runner.Ran("pull ") {
		t.Errorf("a digest-pinned image already present was pulled again:\n%s",
			runner.CommandLines())
	}
}

func TestPullReportsAnUnreachableRegistry(t *testing.T) {
	r, runner := newRuntime()
	runner.OnError("image inspect", &exec.ExitError{ExitCode: 1})
	runner.OnError("pull", &exec.ExitError{
		ExitCode: 1, Stderr: "failed to resolve reference: dial tcp: i/o timeout",
	})

	err := r.Pull(context.Background(), cfg(),
		[]string{"registry.example/demo/app@sha256:aaaaaaaabbbbbbbbcccccccc"})
	if err == nil {
		t.Fatal("an unreachable registry was ignored")
	}
	// The digest is 71 characters of noise in a message that already names
	// the failure, so the short form is what appears.
	if strings.Contains(err.Error(), "sha256:aaaaaaaabbbbbbbbcccccccc") {
		t.Errorf("the full digest was printed in the error: %v", err)
	}
	if !strings.Contains(err.Error(), "registry.example/demo/app") {
		t.Errorf("the error does not name the image: %v", err)
	}
}

func TestPullWithNoImagesDoesNothing(t *testing.T) {
	r, runner := newRuntime()
	if err := r.Pull(context.Background(), cfg(), nil); err != nil {
		t.Fatalf("Pull with no images: %v", err)
	}
	if len(runner.Calls()) != 0 {
		t.Errorf("an empty image list still ran something:\n%s", runner.CommandLines())
	}
}

func TestUpPassesItsOptionsThrough(t *testing.T) {
	r, runner := newRuntime()

	err := r.Up(context.Background(), cfg(), ports.UpOptions{
		Wait: true, WaitTimeout: 90_000_000_000, RemoveOrphans: true, ForceRecreate: true,
	})
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	line := strings.Join(runner.Calls()[0].Argv, " ")
	for _, want := range []string{"up", "--detach", "--wait", "--wait-timeout 90", "--remove-orphans", "--force-recreate"} {
		if !strings.Contains(line, want) {
			t.Errorf("the command line is missing %q: %s", want, line)
		}
	}
}

// Named services are waited on alone (#351): the re-create converges their
// dependencies, and the wait that follows leaves them out, and prepares no
// image again, since `pull_policy: always` pulls on every `up`.
func TestUpWaitsOnTheNamedServicesAlone(t *testing.T) {
	r, runner := newRuntime()

	err := r.Up(context.Background(), cfg(), ports.UpOptions{
		Services: []string{"web"}, Wait: true, WaitTimeout: 90_000_000_000, ForceRecreate: true,
	})
	if err != nil {
		t.Fatalf("Up: %v", err)
	}

	var calls []string
	for _, c := range runner.Calls() {
		if line := strings.Join(c.Argv, " "); strings.Contains(line, " up ") && !strings.Contains(line, "--dry-run") {
			calls = append(calls, line)
		}
	}
	if len(calls) != 2 {
		t.Fatalf("want a re-create and then a wait, got:\n%s", runner.CommandLines())
	}
	recreate, wait := calls[0], calls[1]
	if !strings.HasSuffix(recreate, "up --detach --force-recreate web") {
		t.Errorf("the re-create is not a plain up of the named service: %s", recreate)
	}
	if !strings.HasSuffix(wait, "up --detach --no-deps --no-build --pull never --wait --wait-timeout 90 web") {
		t.Errorf("the wait does not keep to the named service: %s", wait)
	}
}

func TestUpReportsAServiceThatWillNotStart(t *testing.T) {
	r, runner := newRuntime()
	runner.OnError("up", &exec.ExitError{
		ExitCode: 1, Stderr: "dependency failed to start: container demo-db-1 is unhealthy",
	})

	err := r.Up(context.Background(), cfg(), ports.UpOptions{Wait: true})
	if err == nil {
		t.Fatal("a failed start was reported as success")
	}
	// In the message, which is what the step line shows (#351).
	if msg := domain.AsError(err).Message; !strings.Contains(msg, "demo-db-1 is unhealthy") {
		t.Errorf("the daemon's reason is not in the message: %q", msg)
	}
}

// A reboot takes an image mount away, and `start` does not make it again, so a
// stopped container with one is re-created before the `up` that would start it.
// A running one, one without an image mount, a `compose run` container, an
// orphan's, and a stopped replica of a service with one that runs, which the
// re-create would replace too, are left as they are.
func TestUpRecreatesAStoppedContainerWithAnImageMount(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "a1\nb2\nc3\nd4\ne5\nf6\ng7\nh8\n")
	runner.OnOutput("inspect", strings.Join([]string{
		"web\tFalse\tfalse\timage bind ",
		"web\tFalse\tfalse\timage ", // a second replica, named once
		"proxy\tFalse\ttrue\timage ",
		"db\tFalse\tfalse\tvolume ",
		"tools\tTrue\tfalse\timage ",
		"gone\tFalse\tfalse\timage ",
		"api\tFalse\tfalse\timage ",
		"api\tFalse\ttrue\timage ",
	}, "\n"))
	runner.OnOutput("config --format json", `{"services":{"api":{},"db":{},"proxy":{},"tools":{},"web":{}}}`)

	if err := r.Up(context.Background(), cfg(), ports.UpOptions{}); err != nil {
		t.Fatalf("Up: %v", err)
	}

	calls := runner.Calls()
	if len(calls) != 5 {
		t.Fatalf("want ps, inspect, config, a re-create and the up, got:\n%s", runner.CommandLines())
	}
	inspect := strings.Join(calls[1].Argv, " ")
	if !strings.HasPrefix(inspect, "docker inspect --format ") || !strings.HasSuffix(inspect, " a1 b2 c3 d4 e5 f6 g7 h8") {
		t.Errorf("not every listed container was inspected: %s", inspect)
	}
	recreate := strings.Join(calls[3].Argv, " ")
	if _, services, _ := strings.Cut(recreate, " up --no-start --force-recreate --no-deps "); services != "web" {
		t.Errorf("the re-create is not of the stopped service with an image mount alone: %s", recreate)
	}
	if config := strings.Join(calls[2].Argv, " "); !strings.HasSuffix(config, "config --format json") {
		t.Errorf("an unnamed up does not look at every declared service: %s", config)
	}
	if up := strings.Join(calls[4].Argv, " "); !strings.HasSuffix(up, "up --detach") {
		t.Errorf("the up did not follow the re-create: %s", up)
	}
}

func TestUpRecreatesNothingWhenNoImageMountIsLost(t *testing.T) {
	cases := map[string]func(*fakes.Scripted){
		"no container yet": func(*fakes.Scripted) {},
		"every one runs": func(s *fakes.Scripted) {
			s.OnOutput("ps --all --quiet", "a1\n").OnOutput("inspect", "web\tFalse\ttrue\timage \n")
		},
		"the daemon does not answer": func(s *fakes.Scripted) {
			s.OnExit("ps --all --quiet", 1, "Cannot connect to the Docker daemon")
		},
		"only an orphan's": func(s *fakes.Scripted) {
			s.OnOutput("ps --all --quiet", "a1\n").OnOutput("inspect", "gone\tFalse\tfalse\timage \n").
				OnOutput("config --format json", `{"services":{"web":{}}}`)
		},
	}
	for name, script := range cases {
		t.Run(name, func(t *testing.T) {
			r, runner := newRuntime()
			script(runner)
			if err := r.Up(context.Background(), cfg(), ports.UpOptions{}); err != nil {
				t.Fatalf("Up: %v", err)
			}
			if runner.Ran("--no-start") {
				t.Errorf("a container was re-created:\n%s", runner.CommandLines())
			}
		})
	}
}

// An up of named services looks at them and what they depend on, which
// `config` of those names is, and at nothing else. A forced one too: it does not
// re-create what they depend on.
func TestAnUpOfNamedServicesRecreatesWhatItStartsAlone(t *testing.T) {
	for _, force := range []bool{false, true} {
		r, runner := newRuntime()
		runner.OnOutput("ps --all --quiet", "a1\nb2\n").
			OnOutput("inspect", "db\tFalse\tfalse\timage \nworker\tFalse\tfalse\timage \n").
			OnOutput("config --format json web", `{"services":{"db":{},"web":{}}}`)

		if err := r.Up(context.Background(), cfg(), ports.UpOptions{Services: []string{"web"}, ForceRecreate: force}); err != nil {
			t.Fatalf("Up: %v", err)
		}
		recreate := ""
		for _, c := range runner.Calls() {
			if line := strings.Join(c.Argv, " "); strings.Contains(line, "--no-start") {
				recreate = line
			}
		}
		if _, services, _ := strings.Cut(recreate, " --no-deps "); services != "db" {
			t.Errorf("force %v: the re-create is not of the lost dependency alone:\n%s", force, runner.CommandLines())
		}
	}
}

// A migration runs before start-services, and `run` starts what it depends on,
// so that is re-created first too.
func TestARunRecreatesALostDependencyFirst(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "a1\n").
		OnOutput("inspect", "db\tFalse\tfalse\timage \n").
		OnOutput("config --format json migrate", `{"services":{"db":{},"migrate":{}}}`)

	if _, err := r.RunOneShot(context.Background(), cfg(), "migrate", ports.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	calls := runner.Calls()
	recreate, run := strings.Join(calls[len(calls)-2].Argv, " "), strings.Join(calls[len(calls)-1].Argv, " ")
	if !strings.HasSuffix(recreate, "up --no-start --force-recreate --no-deps db") || !strings.HasSuffix(run, " run migrate") {
		t.Errorf("the dependency was not re-created before the run:\n%s", runner.CommandLines())
	}
}

// `run` makes a container of its own, so the stopped one of the service it runs
// is not re-created: a task that runs `app` with another command would replace
// it for nothing, and lose what it wrote.
func TestARunLeavesTheContainerOfItsOwnServiceAlone(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "a1\n").
		OnOutput("inspect", "app\tFalse\tfalse\timage \n").
		OnOutput("config --format json app", `{"services":{"app":{}}}`)

	if _, err := r.RunOneShot(context.Background(), cfg(), "app", ports.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("--no-start") {
		t.Errorf("the run's own service was re-created:\n%s", runner.CommandLines())
	}
}

// A forced re-create of the whole project replaces every container, so nothing
// is asked first.
func TestAForcedUpDoesNotLookForLostImageMounts(t *testing.T) {
	r, runner := newRuntime()
	if err := r.Up(context.Background(), cfg(), ports.UpOptions{ForceRecreate: true}); err != nil {
		t.Fatalf("Up: %v", err)
	}
	if runner.Ran(" ps ") || runner.Ran("inspect") {
		t.Errorf("a forced up looked for containers:\n%s", runner.CommandLines())
	}
}

func TestUpReportsARecreateThatFailed(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "a1\n").
		OnOutput("inspect", "web\tFalse\tfalse\timage \n").
		OnOutput("config --format json", `{"services":{"web":{}}}`).
		OnExit("--no-start", 1, "Error response from daemon: conflict")

	err := r.Up(context.Background(), cfg(), ports.UpOptions{})
	if err == nil {
		t.Fatal("a failed re-create was reported as success")
	}
	if msg := domain.AsError(err).Message; !strings.Contains(msg, "cannot re-create web") {
		t.Errorf("the message does not name the service: %q", msg)
	}
	if runner.Ran("up --detach") {
		t.Errorf("the up ran after the re-create failed:\n%s", runner.CommandLines())
	}
}

func TestStatusParsesBothOutputShapes(t *testing.T) {
	// Compose has emitted a JSON array and newline-delimited objects at
	// different versions, and both are still in the wild.
	shapes := map[string]string{
		"a JSON array":              `[{"Service":"web","State":"running","Health":"healthy","Image":"app@sha256:a"}]`,
		"newline-delimited objects": `{"Service":"web","State":"running","Health":"healthy","Image":"app@sha256:a"}`,
	}

	for name, out := range shapes {
		t.Run(name, func(t *testing.T) {
			r, runner := newRuntime()
			runner.OnOutput("ps", out)

			states, err := r.Status(context.Background(), cfg())
			if err != nil {
				t.Fatalf("Status: %v", err)
			}
			if len(states) != 1 || states[0].Name != "web" {
				t.Fatalf("states = %+v", states)
			}
			if states[0].Health != ports.HealthHealthy {
				t.Errorf("health = %q, want healthy", states[0].Health)
			}
			if !states[0].Running() {
				t.Error("a running service was not reported running")
			}
		})
	}
}

func TestStatusReportsAContainerThatDied(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps",
		`[{"Service":"db","State":"exited","ExitCode":137,"Status":"Exited (137) 2 minutes ago"}]`)

	states, err := r.Status(context.Background(), cfg())
	if err != nil {
		t.Fatal(err)
	}
	if states[0].Running() {
		t.Error("an exited container was reported running")
	}
	// 137 is a kill, usually the out-of-memory killer, and it is the whole
	// diagnosis. It must survive to the status report.
	if states[0].ExitCode != 137 {
		t.Errorf("exit code = %d, want 137", states[0].ExitCode)
	}
}

// TestStatusLeavesOutOneOffRunsThatHoldNothing pins #700: `ps --all` lists a
// `compose run` container beside the services, and a task run killed before
// or during its run leaves one behind. Counted as a service it failed the next
// apply's start check. One still running stays: it may hold a volume open,
// which a restore must see.
func TestStatusLeavesOutOneOffRunsThatHoldNothing(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps", strings.Join([]string{
		`{"Service":"web","Name":"demo-web-1","State":"running","Labels":"com.docker.compose.oneoff=False"}`,
		`{"Service":"task","Name":"demo-task-run-a","State":"created","Labels":"com.docker.compose.oneoff=True"}`,
		`{"Service":"task","Name":"demo-task-run-b","State":"exited","ExitCode":137,"Labels":"com.docker.compose.project=demo,com.docker.compose.oneoff=True"}`,
		`{"Service":"task","Name":"demo-task-run-c","State":"running","Labels":"com.docker.compose.oneoff=True"}`,
	}, "\n"))

	states, err := r.Status(context.Background(), cfg())
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range states {
		got = append(got, s.Container)
	}
	if want := []string{"demo-web-1", "demo-task-run-c"}; !slices.Equal(got, want) {
		t.Errorf("containers = %v, want %v", got, want)
	}
	if len(states) == 2 && (states[0].OneOff || !states[1].OneOff) {
		t.Errorf("only the run is marked one-off: %+v", states)
	}
}

func TestStatusOnAProjectThatWasNeverStarted(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps", "")

	states, err := r.Status(context.Background(), cfg())
	if err != nil {
		t.Fatalf("an empty project must not be an error: %v", err)
	}
	if len(states) != 0 {
		t.Errorf("states = %+v, want none", states)
	}
}

func TestStatusReportsOutputItCannotParse(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps", "{not json")

	if _, err := r.Status(context.Background(), cfg()); err == nil {
		t.Fatal("unparseable ps output was accepted")
	}
}

// TestHealthVocabularyDistinguishesAbsenceFromIllness pins the distinction the
// status view depends on: a service with no healthcheck declared is not sick.
func TestHealthVocabularyDistinguishesAbsenceFromIllness(t *testing.T) {
	cases := map[string]ports.ServiceHealth{
		"healthy":   ports.HealthHealthy,
		"unhealthy": ports.HealthUnhealthy,
		"starting":  ports.HealthStarting,
		"":          ports.HealthNone,
		"something": ports.HealthUnknown,
	}

	for input, want := range cases {
		r, runner := newRuntime()
		runner.OnOutput("ps",
			`[{"Service":"web","State":"running","Health":"`+input+`"}]`)

		states, err := r.Status(context.Background(), cfg())
		if err != nil {
			t.Fatal(err)
		}
		if states[0].Health != want {
			t.Errorf("Health=%q read as %q, want %q", input, states[0].Health, want)
		}
	}
}

func TestRunOneShotReturnsANonZeroExitAsData(t *testing.T) {
	r, runner := newRuntime()
	runner.OnError("run", &exec.ExitError{
		ExitCode: 2, Stderr: "nothing to migrate",
	})

	res, err := r.RunOneShot(context.Background(), cfg(), "migrate", ports.RunOptions{
		Argv: []string{"/hooks/migrate"}, Remove: true,
	})
	// A migration exiting 2 means "nothing to do" under the hook ABI, so
	// the caller decides what it means -- not this adapter.
	if err != nil {
		t.Fatalf("a non-zero exit must be data, not an error: %v", err)
	}
	if res.ExitCode != 2 {
		t.Errorf("exit code = %d, want 2", res.ExitCode)
	}
}

// A task's input reaches the one-off container as a read-only volume, given
// before the service name: Compose reads everything after it as the command.
func TestRunOneShotMountsATaskInputReadOnly(t *testing.T) {
	r, runner := newRuntime()
	_, err := r.RunOneShot(context.Background(), cfg(), "worker", ports.RunOptions{
		Argv: []string{"restore", "/morzer/inputs/snapshot"},
		Mounts: []ports.Mount{{
			Source: "/var/lib/demo/manager/inputs/op_1/snapshot", Target: "/morzer/inputs/snapshot", ReadOnly: true,
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	calls := runner.Calls()
	line := strings.Join(calls[len(calls)-1].Argv, " ")
	want := "--volume /var/lib/demo/manager/inputs/op_1/snapshot:/morzer/inputs/snapshot:ro worker restore"
	if !strings.Contains(line, want) {
		t.Errorf("the input is not mounted read-only before the service:\n%s", line)
	}
}

// The runner keeps the head of each stream, so a caller printing the output of
// a one-shot or an exec has to be told when that is not all of it.
func TestAOneShotAndAnExecSayWhenTheirOutputWasCut(t *testing.T) {
	r, runner := newRuntime()
	runner.On("run", exec.Result{Stdout: "row 1", Truncated: true})
	runner.On("exec", exec.Result{Stdout: "row 1", Truncated: true})

	ran, err := r.RunOneShot(context.Background(), cfg(), "tools", ports.RunOptions{Remove: true})
	if err != nil {
		t.Fatal(err)
	}
	if !ran.Truncated {
		t.Error("a one-shot whose output was cut reported all of it")
	}
	execed, err := r.Exec(context.Background(), cfg(), "db", []string{"pg_dump"})
	if err != nil {
		t.Fatal(err)
	}
	if !execed.Truncated {
		t.Error("an exec whose output was cut reported all of it")
	}
}

// A service named to `compose config` that is built rather than pulled comes
// back with no image, where a name the configuration does not define fails the
// command. Measured with Compose 5.5.1. The first is a service a task can run,
// so it is reported, with no reference.
func TestServiceImagesReportsABuiltServiceWithNoImage(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"pulled":{"image":"busybox:1.36"},"tool":{"build":{"context":"."}}}}`)

	images, err := r.ServiceImages(context.Background(), cfg(), "pulled", "tool")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := images["tool"]; !ok || got != "" {
		t.Errorf("the built service is %q (reported: %v), want it reported with no image", got, ok)
	}
	if images["pulled"] != "busybox:1.36" {
		t.Errorf("the pulled service's image is %q", images["pulled"])
	}
}

func TestDownRemovesVolumesOnlyWhenAsked(t *testing.T) {
	r, runner := newRuntime()
	if err := r.Down(context.Background(), cfg(), ports.DownOptions{}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran("--volumes") {
		t.Errorf("volumes were removed without being asked for:\n%s", runner.CommandLines())
	}

	r2, runner2 := newRuntime()
	if err := r2.Down(context.Background(), cfg(), ports.DownOptions{Volumes: true}); err != nil {
		t.Fatal(err)
	}
	if !runner2.Ran("--volumes") {
		t.Errorf("an explicit volume removal did not reach compose:\n%s", runner2.CommandLines())
	}
}

func TestHasImageDistinguishesPresentFromAbsent(t *testing.T) {
	present, runner := newRuntime()
	runner.OnOutput("image inspect", "sha256:aaa")
	if ok, err := present.HasImage(context.Background(), "app@sha256:aaa"); err != nil || !ok {
		t.Errorf("HasImage(present) = %v, %v", ok, err)
	}

	absent, runner2 := newRuntime()
	runner2.OnError("image inspect", &exec.ExitError{ExitCode: 1, Stderr: "No such image"})
	if ok, err := absent.HasImage(context.Background(), "app@sha256:bbb"); err != nil || ok {
		t.Errorf("HasImage(absent) = %v, %v; absence is not an error", ok, err)
	}
}

// RemoveImage tells the three answers apart by stderr, because `docker image rm`
// exits 1 for all of them (RFC 0031 §2.2): the in-use refusal is a reason to
// keep the name, an absent name is already the outcome, and anything else is
// an error. And it never forces.
func TestRemoveImageTellsARefusalFromAnAbsentName(t *testing.T) {
	removed, runner := newRuntime()
	if err := removed.RemoveImage(context.Background(), "app@sha256:aaa"); err != nil {
		t.Fatalf("RemoveImage = %v", err)
	}
	if got := strings.Join(runner.Calls()[0].Argv, " "); !strings.HasSuffix(got, "image rm app@sha256:aaa") {
		t.Errorf("ran %q; a forced removal deletes bytes under every other name", got)
	}

	inUse, runner2 := newRuntime()
	runner2.OnError("image rm", &exec.ExitError{ExitCode: 1, Stderr: `Error response from daemon: conflict: ` +
		`unable to remove repository reference "app@sha256:aaa" (must force) - container 5044c9c7c33e ` +
		`is using its referenced image 8f7fca60498b`})
	if err := inUse.RemoveImage(context.Background(), "app@sha256:aaa"); !errors.Is(err, domain.ErrImageInUse) {
		t.Errorf("the in-use refusal came back as %v", err)
	}

	// The containerd image store, which a fresh Docker 29 install uses,
	// words the same refusal differently.
	inUseContainerd, runner5 := newRuntime()
	runner5.OnError("image rm", &exec.ExitError{ExitCode: 1, Stderr: `Error response from daemon: conflict: ` +
		`unable to delete app@sha256:aaa (must be forced) - container b6bffad22ce8 ` +
		`is using its referenced image 2cdbeb8f9c64`})
	if err := inUseContainerd.RemoveImage(context.Background(), "app@sha256:aaa"); !errors.Is(err, domain.ErrImageInUse) {
		t.Errorf("the containerd store's in-use refusal came back as %v", err)
	}

	absent, runner3 := newRuntime()
	runner3.OnError("image rm", &exec.ExitError{ExitCode: 1,
		Stderr: "Error response from daemon: No such image: app@sha256:aaa"})
	if err := absent.RemoveImage(context.Background(), "app@sha256:aaa"); err != nil {
		t.Errorf("an absent name is already removed, got %v", err)
	}

	down, runner4 := newRuntime()
	runner4.OnError("image rm", &exec.ExitError{ExitCode: 1,
		Stderr: "Cannot connect to the Docker daemon at unix:///var/run/docker.sock"})
	err := down.RemoveImage(context.Background(), "app@sha256:aaa")
	if err == nil || errors.Is(err, domain.ErrImageInUse) {
		t.Errorf("a daemon that is down came back as %v", err)
	}
}

// The tools this adapter needs are its own answer to a question `doctor` asks
// before an installation exists. Asserted here because everything above this
// package sees the answer through a fake, and a fake with its own list is a
// list nobody has checked against the adapter that ships.
//
// Both names, in order. The daemon and the CLI plugin are separately
// installable and separately versioned -- a host with `docker` and no
// `compose` plugin is a machine that passes preflight and fails at the first
// operation with an error about an unknown subcommand.
func TestTheRuntimeNeedsTheDaemonAndTheCLIPlugin(t *testing.T) {
	r, _ := newRuntime()
	got := r.RequiredTools()
	if len(got) != 2 || got[0] != "docker" || got[1] != "compose" {
		t.Errorf("RequiredTools() = %v, want the daemon and the plugin", got)
	}
}

// The project is this adapter's to resolve, and the option is how a vendor
// says so. Asserted through argv rather than through the resolver, because
// argv is what actually decides which volumes a deployment gets.
func TestTheProjectComesFromTheOptionAndFallsBackToTheProduct(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"web":{}}}`)

	cfg := ports.RuntimeConfig{Product: "demo", Files: []string{"/rel/compose.yaml"}}
	if _, err := r.Validate(context.Background(), cfg); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := strings.Join(runner.Calls()[0].Argv, " "); !strings.Contains(got, "--project-name demo") {
		t.Errorf("argv = %q, want the product name as the project", got)
	}

	r, runner = newRuntime()
	runner.OnOutput("config", `{"services":{"web":{}}}`)
	cfg.Options = map[string]string{"project": "myapp"}
	if _, err := r.Validate(context.Background(), cfg); err != nil {
		t.Fatalf("Validate: %v", err)
	}
	if got := strings.Join(runner.Calls()[0].Argv, " "); !strings.Contains(got, "--project-name myapp") {
		t.Errorf("argv = %q, want the declared project", got)
	}
}

// An option this runtime has never heard of is refused rather than ignored.
// The manager cannot make this refusal -- it holds no list of what any runtime
// understands -- so if it does not happen here it does not happen, and a
// mistyped `project` silently deploys under the product name instead.
func TestAnUnknownOptionIsRefused(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"web":{}}}`)

	_, err := r.Validate(context.Background(), ports.RuntimeConfig{
		Product: "demo",
		Files:   []string{"/rel/compose.yaml"},
		Options: map[string]string{"porject": "myapp"},
	})
	if err == nil {
		t.Fatal("an unknown runtime option must be refused")
	}
	if !strings.Contains(err.Error(), "porject") {
		t.Errorf("error = %q, want it to name the option the vendor wrote", err)
	}
	if !strings.Contains(domain.AsError(err).Hint, "project") {
		t.Errorf("hint = %q, want it to name what this runtime does understand",
			domain.AsError(err).Hint)
	}
}

// The hook variable vendors have always read, under the name they read it by.
// What changed is who supplies it: the core ABI stopped promising a value a
// runtime without projects cannot mean.
func TestTheProjectIsSuppliedToHooksUnderItsPublishedName(t *testing.T) {
	r, _ := newRuntime()

	vars := r.HookVars(ports.RuntimeConfig{Product: "demo", Options: map[string]string{"project": "myapp"}})
	if vars["COMPOSE_PROJECT"] != "myapp" {
		t.Errorf("HookVars = %v, want COMPOSE_PROJECT=myapp", vars)
	}
	// Unprefixed: the product namespace is the manager's to apply, and an
	// adapter that built `DEMO_COMPOSE_PROJECT` would be a second
	// implementation of HookEnv.Var.
	if _, prefixed := vars["DEMO_COMPOSE_PROJECT"]; prefixed {
		t.Error("HookVars must return suffixes, not namespaced names")
	}
}

// The adapter's half of ports.OptionResolver, asserted here rather than only in
// the contract battery: the battery's real-adapter leg is behind the `docker`
// build tag, and a tagged tree is invisible to every lane that does not set it.
//
// What the manager does with this is refuse a release or apply it, so the rule
// is worth stating twice.
func TestResolveOptionsFillsInTheProjectTheRuntimeWouldUse(t *testing.T) {
	r, _ := newRuntime()

	t.Run("an absent project resolves to the product", func(t *testing.T) {
		resolved := r.ResolveOptions(ports.RuntimeConfig{Product: "demo"})
		assert.Equal(t, "demo", resolved[compose.OptionProject],
			"this is the value a deployment created without a project is already running under")
	})

	t.Run("a declared project is left alone", func(t *testing.T) {
		resolved := r.ResolveOptions(ports.RuntimeConfig{
			Product: "demo",
			Options: map[string]string{compose.OptionProject: "elsewhere"},
		})
		assert.Equal(t, "elsewhere", resolved[compose.OptionProject])
	})

	t.Run("writing out the default resolves the same as omitting it", func(t *testing.T) {
		omitted := r.ResolveOptions(ports.RuntimeConfig{Product: "demo"})
		explicit := r.ResolveOptions(ports.RuntimeConfig{
			Product: "demo",
			Options: map[string]string{compose.OptionProject: "demo"},
		})
		assert.Equal(t, omitted, explicit,
			"the manager compares these two, and refusing the second is the defect this closes")
	})

	t.Run("a key the runtime does not know survives", func(t *testing.T) {
		resolved := r.ResolveOptions(ports.RuntimeConfig{
			Product: "demo",
			Options: map[string]string{"unit_prefix": "a"},
		})
		assert.Equal(t, "a", resolved["unit_prefix"],
			"dropping it would hide a change the manager treats as durable")
	})
}

// The declared map belongs to the caller, and under `apply` it is the
// installation's own recorded baseline: `resolveRuntimeOptions` hands it in
// directly and `persistRuntimeBaseline` writes it back. An adapter that filled
// the project in place would therefore convert a deployment that declared no
// project into one that declares its own default, on disk, silently.
//
// Found by a sabotage that survived: the contract battery asserts this, but its
// real-adapter leg is behind the `docker` build tag, so no untagged lane ran it.
func TestResolveOptionsDoesNotEditTheCallersMap(t *testing.T) {
	r, _ := newRuntime()

	declared := map[string]string{"unit_prefix": "a"}
	resolved := r.ResolveOptions(ports.RuntimeConfig{Product: "demo", Options: declared})

	assert.Equal(t, map[string]string{"unit_prefix": "a"}, declared,
		"the caller's map must come back untouched")
	assert.Equal(t, "demo", resolved[compose.OptionProject],
		"and the copy must carry the resolved value")

	// A nil map is the other shape a caller can hand over, and it must not
	// become a map the caller now shares with the adapter.
	assert.NotPanics(t, func() {
		r.ResolveOptions(ports.RuntimeConfig{Product: "demo"})
	})
}

// A one-shot's output is handed to the operator and quoted in its errors as the
// container's, so Compose's own progress for the services it starts first --
// "Container demo-db-1 Healthy" -- is turned off for it, and only for it: `up`
// and `pull` narrate the live view with theirs.
func TestOnlyAOneShotRunsWithComposeProgressOff(t *testing.T) {
	r, runner := newRuntime()
	if _, err := r.RunOneShot(context.Background(), cfg(), "tools", ports.RunOptions{Remove: true}); err != nil {
		t.Fatal(err)
	}
	if err := r.Up(context.Background(), cfg(), ports.UpOptions{}); err != nil {
		t.Fatal(err)
	}
	for _, c := range runner.Calls() {
		quiet := false
		for _, kv := range c.Env {
			if kv == "COMPOSE_PROGRESS=quiet" {
				quiet = true
			}
		}
		isRun := strings.Contains(strings.Join(c.Argv, " "), " run ")
		if quiet != isRun {
			t.Errorf("COMPOSE_PROGRESS=quiet is %v for %q", quiet, strings.Join(c.Argv, " "))
		}
	}
}

// Compose's --volume splits on ':', so a path holding one would mount the wrong
// thing or fail obscurely; it is refused by name instead.
func TestRunOneShotRefusesAMountPathWithAColon(t *testing.T) {
	r, runner := newRuntime()
	_, err := r.RunOneShot(context.Background(), cfg(), "worker", ports.RunOptions{
		Mounts: []ports.Mount{{Source: "/srv/a:b/manager/inputs/op_1/snapshot", Target: "/morzer/inputs/snapshot", ReadOnly: true}},
	})
	if err == nil || !strings.Contains(err.Error(), "':'") {
		t.Fatalf("a path with a colon was not refused by name: %v", err)
	}
	if len(runner.Calls()) != 0 {
		t.Error("compose was run with a mount it cannot express")
	}
}

// The shapes Compose 5.5.1 printed for a project with two replicas, a profiled
// task and a `compose run` container: `config --hash '*'` leaves out a service
// whose profile is not active, and `ps --all` lists the run container with its
// own hash.
func TestDefinitionDriftReadsTheDeclaredAndTheCreatedHashes(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config --hash", "web aaa\ndb bbb\nidle ccc\n")
	runner.OnOutput("ps --all", strings.Join([]string{
		`{"Service":"web","Name":"demo-web-1","State":"running","Labels":"com.docker.compose.oneoff=False,com.docker.compose.config-hash=aaa"}`,
		`{"Service":"web","Name":"demo-web-2","State":"running","Labels":"com.docker.compose.config-hash=old,com.docker.compose.oneoff=False"}`,
		`{"Service":"web","Name":"demo-web-run-1","State":"running","Labels":"com.docker.compose.oneoff=True,com.docker.compose.config-hash=zzz"}`,
		// A value can hold commas; the hash after it is still found.
		`{"Service":"db","Name":"demo-db-1","State":"exited","Labels":"com.docker.compose.project.config_files=/rel/a.yaml,/rel/b.yaml,com.docker.compose.config-hash=bbb"}`,
		`{"Service":"gone","Name":"demo-gone-1","State":"running","Labels":"com.docker.compose.config-hash=yyy"}`,
	}, "\n"))

	defs, err := r.DefinitionDrift(context.Background(), cfg())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]ports.ServiceDefinition{}
	for _, d := range defs {
		got[d.Service] = d
	}
	if len(defs) != 3 {
		t.Fatalf("definitions = %+v, want the three declared services and no orphan", defs)
	}
	if !got["web"].Drifted() || len(got["web"].Running) != 2 {
		t.Errorf("web = %+v, want two replicas, one created from another definition, and no run container", got["web"])
	}
	if got["db"].Drifted() || len(got["db"].Running) != 1 {
		t.Errorf("db = %+v, want its stopped container compared and matching", got["db"])
	}
	if got["idle"].Drifted() || len(got["idle"].Running) != 0 {
		t.Errorf("idle = %+v, want a service with no container, not drift", got["idle"])
	}
	if !runner.Ran("config --hash *") || !runner.Ran("--project-name demo") {
		t.Errorf("the hashes were not asked of this project:\n%s", runner.CommandLines())
	}
}

// A Compose without `config --hash` fails the command, and the caller reports
// the services as not compared.
func TestDefinitionDriftFailsOnAComposeWithoutHashes(t *testing.T) {
	r, runner := newRuntime()
	runner.OnExit("config --hash", 1, "unknown flag: --hash")

	_, err := r.DefinitionDrift(context.Background(), cfg())
	if err == nil {
		t.Fatal("a Compose that cannot print hashes was read as one with no services")
	}
	if !strings.Contains(domain.AsError(err).Message, "definition hashes") {
		t.Errorf("error = %v", err)
	}
}

// `run --rm` removes the one-shot's own container and no other, so the
// dependencies it started that finished are removed after it: those in its
// `depends_on` closure that the configuration does not start, and only those
// that exited 0. A failed one stays for its logs, a finished service `up` starts
// stays as `up` leaves it, and a job outside the closure is not the run's: an
// old release's service during an update is one.
func TestARunRemovesTheOnDemandJobsItLeftCompleted(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("json reset", `{"services":{"reset":{},"postgres":{},"init-bucket":{},`+
		`"reset-wipe":{},"reset-migrate":{},"reset-seed":{},"reset-tool":{}}}`)
	runner.OnOutput(" config ", `{"services":{"postgres":{},"init-bucket":{}}}`)
	runner.OnOutput(" ps ", strings.Join([]string{
		`{"Name":"demo-postgres-1","Service":"postgres","State":"running","ExitCode":0}`,
		`{"Name":"demo-init-bucket-1","Service":"init-bucket","State":"exited","ExitCode":0}`,
		`{"Name":"demo-old-job-1","Service":"old-job","State":"exited","ExitCode":0}`,
		`{"Name":"demo-reset-wipe-1","Service":"reset-wipe","State":"exited","ExitCode":0}`,
		`{"Name":"demo-reset-migrate-1","Service":"reset-migrate","State":"Exited","ExitCode":0}`,
		`{"Name":"demo-reset-seed-1","Service":"reset-seed","State":"exited","ExitCode":1}`,
		`{"Name":"demo-reset-tool-1","Service":"reset-tool","State":"running","ExitCode":0}`,
	}, "\n"))

	if _, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{Remove: true}); err != nil {
		t.Fatal(err)
	}
	var removed []string
	for _, c := range runner.Calls() {
		if len(c.Argv) > 1 && c.Argv[1] == "rm" {
			removed = c.Argv[2:]
		}
	}
	want := []string{"demo-reset-wipe-1", "demo-reset-migrate-1"}
	if strings.Join(removed, " ") != strings.Join(want, " ") {
		t.Errorf("removed %v, want %v:\n%s", removed, want, runner.CommandLines())
	}
}

// A one-shot that keeps its container keeps its dependencies too, and a
// cleanup that cannot run does not turn a finished job into a failed one.
func TestARunThatKeepsItsContainerRemovesNothing(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput(" ps ", `{"Name":"demo-reset-wipe-1","Service":"reset-wipe","State":"exited","ExitCode":0}`)
	if _, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{}); err != nil {
		t.Fatal(err)
	}
	if runner.Ran(" config ") || runner.Ran("ps --all --format json") || runner.Ran("docker rm") {
		t.Errorf("a run without Remove cleaned up:\n%s", runner.CommandLines())
	}

	r, runner = newRuntime()
	runner.OnError(" config ", errors.New("daemon gone"))
	res, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{Remove: true})
	if err != nil || res.ExitCode != 0 {
		t.Errorf("a cleanup that failed changed the run's result: %v, exit %d", err, res.ExitCode)
	}
}

// configCalls is how many `compose config` the runner was asked for.
func configCalls(runner *fakes.Scripted) int {
	n := 0
	for _, c := range runner.Calls() {
		if slices.Contains(c.Argv, "config") {
			n++
		}
	}
	return n
}

// What a run starts is read once, whether the image mounts a reboot took away
// need it as well as the cleanup, and a caller that knows what the
// configuration starts is not asked it again (#575).
func TestARunReadsWhatItStartsOnce(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("ps --all --quiet", "a1\n").
		OnOutput("inspect", "job\tFalse\tfalse\timage \n").
		OnOutput("config --format json reset", `{"services":{"reset":{},"job":{},"db":{}}}`).
		OnOutput("ps --all --format json", `{"Name":"demo-job-1","Service":"job","State":"exited","ExitCode":0}`)

	_, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{Remove: true, Started: []string{"db", "web"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := configCalls(runner); n != 1 {
		t.Errorf("compose config ran %d times, want once:\n%s", n, runner.CommandLines())
	}
	if !runner.Ran("--no-start --force-recreate --no-deps job") || !runner.Ran("docker rm demo-job-1") {
		t.Errorf("the one read did not serve the re-create and the cleanup both:\n%s", runner.CommandLines())
	}
}

// failsOnce fails the first command matching match, and runs the rest.
type failsOnce struct {
	*fakes.Scripted
	match  string
	failed bool
}

func (f *failsOnce) Run(ctx context.Context, cmd exec.Command) (exec.Result, error) {
	res, err := f.Scripted.Run(ctx, cmd)
	if !f.failed && strings.Contains(strings.Join(cmd.Argv, " "), f.match) {
		f.failed = true
		return exec.Result{}, errors.New("compose config: transient")
	}
	return res, err
}

// A read of what the run starts that failed for the image mounts is asked again
// for the cleanup: only an answer is kept, and a failure that passed leaves no
// job behind that the read before #575 would have removed.
func TestARunAsksAgainWhatItCouldNotReadForTheImageMounts(t *testing.T) {
	runner := fakes.NewScripted()
	runner.OnOutput("ps --all --quiet", "a1\n").
		OnOutput("inspect", "job\tFalse\tfalse\timage \n").
		OnOutput("config --format json reset", `{"services":{"reset":{},"job":{},"db":{}}}`).
		OnOutput("ps --all --format json", `{"Name":"demo-job-1","Service":"job","State":"exited","ExitCode":0}`)
	r := compose.New(&failsOnce{Scripted: runner, match: "config --format json reset"})

	_, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{Remove: true, Started: []string{"db"}})
	if err != nil {
		t.Fatal(err)
	}
	if n := configCalls(runner); n != 2 || !runner.Ran("docker rm demo-job-1") {
		t.Errorf("asked %d times, or the cleanup kept the failure and removed nothing:\n%s", n, runner.CommandLines())
	}
}

// A run of a service the configuration starts starts nothing it does not, so
// it leaves no job and nothing is read to look for one.
func TestARunOfAStartedServiceLooksForNoJob(t *testing.T) {
	r, runner := newRuntime()
	if _, err := r.RunOneShot(context.Background(), cfg(), "app", ports.RunOptions{Remove: true, Started: []string{"app", "db"}}); err != nil {
		t.Fatal(err)
	}
	if configCalls(runner) != 0 || runner.Ran("ps --all --format json") {
		t.Errorf("a run of a started service looked for jobs:\n%s", runner.CommandLines())
	}
}

// A run that started nothing besides its service has nothing to clean up, so
// what the configuration starts is not asked, known or not.
func TestARunThatStartedNothingElseAsksNoMore(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config --format json tool", `{"services":{"tool":{}}}`)
	if _, err := r.RunOneShot(context.Background(), cfg(), "tool", ports.RunOptions{Remove: true}); err != nil {
		t.Fatal(err)
	}
	if n := configCalls(runner); n != 1 || runner.Ran("ps --all --format json") {
		t.Errorf("a run that started nothing else asked %d times, or listed containers:\n%s", n, runner.CommandLines())
	}
}

// A run whose caller did not say what the configuration starts asks, and one
// that cannot be told removes nothing: a job left is a row in `status`, and a
// started service removed is the deployment down.
func TestARunThatCannotTellAJobRemovesNothing(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config --format json reset", `{"services":{"reset":{},"job":{}}}`).
		OnError(" config ", errors.New("daemon gone"))
	res, err := r.RunOneShot(context.Background(), cfg(), "reset", ports.RunOptions{Remove: true})
	if err != nil || res.ExitCode != 0 {
		t.Errorf("a cleanup that failed changed the run's result: %v, exit %d", err, res.ExitCode)
	}
	if n := configCalls(runner); n != 2 || runner.Ran("ps --all --format json") || runner.Ran("docker rm") {
		t.Errorf("asked %d times, or went on to list or remove:\n%s", n, runner.CommandLines())
	}
}

// A user installation needs a daemon that is the user's own, which `docker
// info` says by listing `name=rootless` (RFC 0023 row 32). The system's daemon
// is refused, and a daemon that cannot be asked is a probe that did not run.
func TestProbeEngineScopeAcceptsOnlyTheUsersOwnDaemon(t *testing.T) {
	ctx := context.Background()

	rootless, runner := newRuntime()
	runner.OnOutput("info --format", `["name=seccomp,profile=builtin","name=rootless","name=cgroupns"]`+"\n")
	if err := rootless.ProbeEngineScope(ctx); err != nil {
		t.Errorf("a rootless daemon was refused: %v", err)
	}
	if got := strings.Join(runner.Calls()[0].Argv, " "); got != "docker info --format {{json .SecurityOptions}}" {
		t.Errorf("ran %q", got)
	}

	system, runner2 := newRuntime()
	runner2.OnOutput("info --format", `["name=apparmor","name=seccomp,profile=builtin","name=cgroupns"]`)
	err := system.ProbeEngineScope(ctx)
	if !errors.Is(err, domain.ErrPreflight) {
		t.Fatalf("the system's daemon came back as %v", err)
	}
	if hint := domain.AsError(err).Hint; !strings.Contains(hint, "docker context use rootless") {
		t.Errorf("the hint %q does not say how to select the user's daemon", hint)
	}

	down, runner3 := newRuntime()
	runner3.OnError("info --format", &exec.ExitError{ExitCode: 1, Stderr: "Cannot connect to the Docker daemon"})
	if err := down.ProbeEngineScope(ctx); err == nil || errors.Is(err, domain.ErrPreflight) {
		t.Errorf("a daemon that cannot be asked came back as %v, not a probe that did not run", err)
	}
}

// A project is named by the product, and its containers, networks and volumes
// by the project, so a tree under --root and the machine's installation of one
// product would act on each other's: a tree is refused while the engine holds
// a container another tree's release ran, naming that tree, and not for its
// own, nor one in no tree (#873). A daemon that cannot be asked refuses
// nothing.
func TestProbeTreesRefusesAProjectAnotherTreeRuns(t *testing.T) {
	ctx := context.Background()
	mine := domain.PathsUnder(t.TempDir(), "demo")
	theirs := domain.PathsUnder(t.TempDir(), "demo")
	ps := func(dirs ...string) string {
		var b strings.Builder
		for _, dir := range dirs {
			b.WriteString("demo\t" + dir + "\n")
		}
		return b.String()
	}

	r, runner := newRuntime()
	runner.OnOutput("ps --all", ps(mine.ReleaseDir("1.2.0"), "/home/someone/compose", ""))
	if err := r.ProbeTrees(ctx, mine); err != nil {
		t.Errorf("a tree's own project, or one in no tree, refused it: %v", err)
	}
	want := []string{"docker", "ps", "--all", "--filter", "label=com.docker.compose.project.working_dir", "--format",
		`{{.Label "com.docker.compose.project"}}` + "\t" + `{{.Label "com.docker.compose.project.working_dir"}}`}
	if got := runner.Calls()[0].Argv; !slices.Equal(got, want) {
		t.Errorf("ran %q", got)
	}

	r, runner = newRuntime()
	runner.OnOutput("ps --all", ps(mine.ReleaseDir("1.2.0"), theirs.ReleaseDir("1.3.0")))
	err := r.ProbeTrees(ctx, mine)
	if !errors.Is(err, domain.ErrPreflight) {
		t.Fatalf("another tree's project came back as %v", err)
	}
	if got, want := domain.AsError(err).Message, "Compose runs project demo for the installation of demo under "+
		theirs.Root()+", and a host runs demo from one tree only"; got != want {
		t.Errorf("refused with %q, not %q", got, want)
	}
	if hint := domain.AsError(err).Hint; !strings.Contains(hint, "docker compose -p demo down") {
		t.Errorf("the hint %q does not say how to take a tree's project down", hint)
	}

	r, runner = newRuntime()
	runner.OnError("ps --all", &exec.ExitError{ExitCode: 1, Stderr: "Cannot connect to the Docker daemon"})
	if err := r.ProbeTrees(ctx, mine); err == nil || errors.Is(err, domain.ErrPreflight) {
		t.Errorf("a daemon that cannot be asked came back as %v, not a probe that did not run", err)
	}
	// A Mac's docker CLI is refused until init creates the directory it is
	// kept in, which is no refusal of the tree.
	r, runner = newRuntime()
	runner.OnError("ps --all", domain.Preflight(domain.ErrEngineUnsettled, "the docker CLI root runs is not settled"))
	if err := r.ProbeTrees(ctx, mine); err == nil || domain.AsError(err).Code == domain.CodePreflight {
		t.Errorf("an unsettled docker CLI came back as %v, not a probe that did not run", err)
	}
}

// TestValidateReportsEachServicesEnvironmentAsDigests: what the merged
// configuration hands each container, by name and digest, and a delivered
// secret's value nowhere in what Validate returns (RFC 0067 decisions 1, 4).
func TestValidateReportsEachServicesEnvironmentAsDigests(t *testing.T) {
	const secret = "the-secret-value-0067"
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"app":{"environment":{"DB_PASSWORD":"`+secret+
		`","LOG":"info","FORWARDED":null,"PORT":8080}},"web":{}}}`)
	c := cfg()
	c.EnvFileVariables = map[string][]string{"app": {"DB_PASSWORD"}}

	rendered, err := r.Validate(context.Background(), c)
	assert.NoError(t, err)
	got := map[string]ports.ResolvedVariable{}
	for _, v := range rendered.Environment["app"] {
		got[v.Name] = v
	}
	assert.Equal(t, sha256.Sum256([]byte(secret)), got["DB_PASSWORD"].Digest)
	assert.Equal(t, sha256.Sum256([]byte("info")), got["LOG"].Digest)
	assert.Equal(t, sha256.Sum256([]byte("8080")), got["PORT"].Digest, "a number is the text Compose hands over")
	assert.True(t, got["FORWARDED"].Bare)
	assert.Empty(t, rendered.Environment["web"])

	assert.NotContains(t, string(rendered.Config), secret, "a delivered secret left the adapter")
	assert.Contains(t, string(rendered.Config), "sha256:"+got["DB_PASSWORD"].Fingerprint())
	assert.Contains(t, string(rendered.Config), `"LOG":"info"`, "what no env file delivers is left as it was")
}

// TestValidateUndoesComposesDollarEscaping: `compose config` prints every
// literal `$` doubled, and the container gets one, so the digest is of the
// value the container gets (#471, measured on Compose 5.5.1).
func TestValidateUndoesComposesDollarEscaping(t *testing.T) {
	r, runner := newRuntime()
	runner.OnOutput("config", `{"services":{"app":{"environment":{"PW":"a$$b $$$$c","LIT":"p$$q"}}}}`)
	c := cfg()
	c.EnvFileVariables = map[string][]string{"app": {"PW"}}

	rendered, err := r.Validate(context.Background(), c)
	assert.NoError(t, err)
	got := map[string]ports.ResolvedVariable{}
	for _, v := range rendered.Environment["app"] {
		got[v.Name] = v
	}
	assert.Equal(t, sha256.Sum256([]byte("a$b $$c")), got["PW"].Digest)
	assert.Equal(t, sha256.Sum256([]byte("p$q")), got["LIT"].Digest)
	assert.Contains(t, string(rendered.Config), "sha256:"+got["PW"].Fingerprint())
}

// An env file lives on tmpfs, so after a reboot it is gone until an apply
// renders it again (RFC 0064). A subcommand that acts on containers that
// already exist needs none of its values, and an older Compose may still load
// the file and fail on it (#616): those subcommands name the null device in
// its place, whichever method runs them. A subcommand that creates or
// describes a container keeps the path, so a missing file fails it rather
// than starting a service without its secrets.
func TestOnlyCommandsOnExistingContainersReplaceAMissingEnvFile(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name   string
		call   func(*compose.Runtime, ports.RuntimeConfig) error
		null   []string // subcommands that get the null device
		strict []string // subcommands that keep the missing path
	}{
		{"stop", func(r *compose.Runtime, c ports.RuntimeConfig) error { return r.Stop(ctx, c, nil, time.Second) }, []string{"stop"}, nil},
		{"down", func(r *compose.Runtime, c ports.RuntimeConfig) error { return r.Down(ctx, c, ports.DownOptions{}) }, []string{"down"}, nil},
		{"start", func(r *compose.Runtime, c ports.RuntimeConfig) error { return r.Start(ctx, c, nil) }, []string{"start"}, nil},
		{"restart", func(r *compose.Runtime, c ports.RuntimeConfig) error { return r.Restart(ctx, c, []string{"web"}) }, []string{"restart"}, nil},
		{"status", func(r *compose.Runtime, c ports.RuntimeConfig) error { _, err := r.Status(ctx, c); return err }, []string{"ps"}, nil},
		{"stats", func(r *compose.Runtime, c ports.RuntimeConfig) error { _, err := r.Stats(ctx, c); return err }, []string{"ps"}, nil},
		{"exec", func(r *compose.Runtime, c ports.RuntimeConfig) error {
			_, err := r.Exec(ctx, c, "web", []string{"true"})
			return err
		}, []string{"exec"}, nil},
		{"drift", func(r *compose.Runtime, c ports.RuntimeConfig) error { _, err := r.DefinitionDrift(ctx, c); return err }, []string{"ps"}, []string{"config"}},
		{"up", func(r *compose.Runtime, c ports.RuntimeConfig) error { return r.Up(ctx, c, ports.UpOptions{}) }, nil, []string{"up"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			present := filepath.Join(t.TempDir(), "api.env")
			if err := os.WriteFile(present, nil, 0o400); err != nil {
				t.Fatal(err)
			}
			missing := filepath.Join(t.TempDir(), "web.env")
			c := cfg()
			c.Env["DEMO_ENV_FILE_WEB"] = missing
			c.Env["DEMO_ENV_FILE_API"] = present
			c.EnvFiles = map[string]string{"web": missing, "api": present}
			r, runner := newRuntime()
			runner.OnOutput("ps", "[]")
			runner.OnOutput("config", "")

			if err := tc.call(r, c); err != nil {
				t.Fatalf("%s: %v", tc.name, err)
			}
			for _, sub := range append(append([]string{}, tc.null...), tc.strict...) {
				want := missing
				if slices.Contains(tc.null, sub) {
					want = os.DevNull
				}
				var env []string
				for _, call := range runner.Calls() {
					if slices.Contains(call.Argv, sub) {
						env = call.Env
					}
				}
				if env == nil {
					t.Fatalf("no %s ran:\n%s", sub, runner.CommandLines())
				}
				if got := lookup(env, "DEMO_ENV_FILE_WEB"); got != want {
					t.Errorf("%s: the missing env file reached compose as %q, want %q", sub, got, want)
				}
				if got := lookup(env, "DEMO_ENV_FILE_API"); got != present {
					t.Errorf("%s: an env file on disk reached compose as %q", sub, got)
				}
			}
			if c.Env["DEMO_ENV_FILE_WEB"] != missing {
				t.Error("the caller's configuration was changed")
			}
		})
	}
}

func lookup(env []string, name string) string {
	for _, kv := range env {
		if value, ok := strings.CutPrefix(kv, name+"="); ok {
			return value
		}
	}
	return ""
}

// A tag pinned with its digest is probed by the digest alone: `docker manifest
// inspect` fetches `repo:tag@digest` by its tag and fails once the vendor has
// pushed a new build under it, while the pinned image still pulls (#711).
func TestProbeRegistryAsksForThePinnedDigestAlone(t *testing.T) {
	r, runner := newRuntime()
	if err := r.ProbeRegistry(context.Background(), "registry.example/vendor/proxy:2.11.9@sha256:aaa"); err != nil {
		t.Fatalf("ProbeRegistry: %v", err)
	}
	if !runner.Ran("manifest inspect registry.example/vendor/proxy@sha256:aaa") {
		t.Errorf("the probe did not ask for the digest alone:\n%s", runner.CommandLines())
	}
}
