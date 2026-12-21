package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/test/fakes"
)

// A release declares tasks an operator runs by name, and `task run` runs one as
// a one-shot container of a release service, as an operation (RFC 0035).

const seedTask = "  seed:\n" +
	"    description: Fill an empty database with demo data\n" +
	"    service: app\n" +
	"    command: [seed, --fast]\n" +
	"    args: true\n" +
	"    modes: [dev]\n" +
	"    timeout: 2m\n"

const reindexTask = "  reindex:\n    service: app\n    command: [reindex]\n"

// taskHarness is an applied installation whose release declares the given
// tasks. The manifest is patched before install, so the digest the
// installation records is the patched bundle's.
func taskHarness(t *testing.T, mode domain.Mode, tasks ...string) *harness {
	t.Helper()
	h := newHarness(t)

	path := filepath.Join(h.Release.Root, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	patched := strings.Replace(string(raw), `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.TasksMinManagerVersion+`"`, 1)
	require.NotEqual(t, string(raw), patched, "the fixture no longer declares the manager version this rewrites")
	patched += "\ntasks:\n" + strings.Join(tasks, "")
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
	h.Release, err = release.Load(h.Release.Root)
	require.NoError(t, err)

	inst := h.install()
	if mode != "" {
		// A mode is fixed at creation, so the record is created again.
		require.NoError(t, os.Remove(h.Paths.InstallationState()))
		inst.Mode = mode
		require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	}
	h.setHookEnv()
	applyBaseline(t, h)
	return h
}

// taskRecords is every journalled task, newest first.
func taskRecords(t *testing.T, h *harness) []domain.OperationRecord {
	t.Helper()
	records, err := h.Deps.State.Operations(context.Background(), ops.OperationFilterAll())
	require.NoError(t, err)
	var out []domain.OperationRecord
	for _, rec := range records {
		if rec.Type == domain.OpTypeTask {
			out = append(out, rec)
		}
	}
	return out
}

func TestATaskRunsItsCommandInAOneShotOfItsService(t *testing.T) {
	h := taskHarness(t, domain.ModeDev, seedTask)
	before := len(h.Runtime.OneShots)
	h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "seeded 40 rows"}

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{
		Name: "seed", Args: []string{"--size", "s"},
	})
	require.NoError(t, err)
	assert.Equal(t, domain.OpTypeTask, result.Record.Type)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

	require.Len(t, h.Runtime.OneShots, before+1, "the task never ran")
	run := h.Runtime.OneShots[before]
	assert.Equal(t, []string{"seed", "--fast", "--size", "s"}, run.Argv,
		"the operator's arguments follow the task's own command")
	assert.Equal(t, 2*time.Minute, run.Timeout)
	assert.True(t, run.Remove, "a task's container outlived it")
	assert.Equal(t, "task", run.Env["DEMO_PHASE"])
	assert.Equal(t, "task", run.Env["DEMO_OPERATION_TYPE"])
	assert.NotContains(t, run.Env, "DEMO_DATA_DIR", "a container was handed a host path")

	assert.Equal(t, ops.TaskRun{Task: "seed", Service: "app", ExitCode: new(0), Stdout: "seeded 40 rows"}, result.Data,
		"the output never reached the caller")

	recs := taskRecords(t, h)
	require.Len(t, recs, 1)
	assert.Equal(t, "seed", recs[0].Flags["task"])
	assert.Equal(t, "app", recs[0].Flags["service"])
	assert.Equal(t, "--size s", recs[0].Flags["args"])
	assert.NotContains(t, journalText(t, &recs[0]), "seeded 40 rows",
		"the journal keeps a copy of what the task printed")
}

// Rendered as apply renders, so a task after a reboot finds the files its
// service mounts: secrets and generated configuration live on tmpfs.
func TestATaskRendersWhatItsServiceMounts(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	require.NoError(t, os.RemoveAll(h.Paths.SecretsRenderDir()), "the reboot this simulates")

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "db_password"))
}

func TestATaskKeepsTheOperatorsPasswordOutOfTheJournal(t *testing.T) {
	const secret = "a-real-database-password"
	h := taskHarness(t, domain.ModeDev, seedTask)
	// Unarmed, as a fresh `morzer task run` starts: the harness's apply
	// armed the shared one, and the test would pass on its registration.
	h.Deps.Redactor = logging.NewRedactor()

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{
		Name: "seed", Args: []string{"--password", secret},
	})
	require.NoError(t, err)

	recs := taskRecords(t, h)
	require.Len(t, recs, 1)
	assert.NotContains(t, journalText(t, &recs[0]), secret)
	assert.Contains(t, recs[0].Flags["args"], domain.Redacted)
}

// Secret state that will not decrypt teaches the redactor nothing, so the
// arguments are left out rather than written down unscrubbed, and the record
// says why. The task then fails at load-secrets, as apply would.
func TestATaskOmitsTheArgumentsItCouldNotScrub(t *testing.T) {
	const secret = "a-real-database-password"
	h := taskHarness(t, domain.ModeDev, seedTask)
	h.Deps.Redactor = logging.NewRedactor()
	h.Secrets.Fail["Load"] = domain.SecretsError(nil, "no age identity on this machine")
	before := len(h.Runtime.OneShots)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{
		Name: "seed", Args: []string{"--password", secret},
	})
	require.Error(t, err)
	assert.Len(t, h.Runtime.OneShots, before, "a task ran without the secrets its service mounts")

	recs := taskRecords(t, h)
	require.Len(t, recs, 1)
	assert.NotContains(t, journalText(t, &recs[0]), secret)
	assert.Empty(t, recs[0].Flags["args"])
	assert.Contains(t, recs[0].Flags["args_omitted"], "could not be")
}

func TestAFailedTaskFailsTheOperationAndKeepsItsOutputOutOfTheJournal(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	h.Runtime.OneShotResults["app"] = ports.ExitResult{
		ExitCode: 3, Stdout: "indexed 12 of 40", Output: "indexed 12 of 40\nindex locked by another writer",
	}

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited with code 3")

	// Not quoted, as a migration's is: the error is journalled, and the
	// operator has the whole output anyway (RFC 0035 decision 20).
	recs := taskRecords(t, h)
	require.Len(t, recs, 1)
	assert.NotContains(t, journalText(t, &recs[0]), "index locked by another writer",
		"the task's output reached the journal through its error")

	// Failed, not compensated and not flagged: nothing the manager did can
	// be undone and nothing a person must clear (RFC 0035 decision 9).
	assert.Equal(t, domain.StatusFailed, result.Record.Status)
	assert.Equal(t, ops.TaskRun{Task: "reindex", Service: "app", ExitCode: new(3), Stdout: "indexed 12 of 40"},
		result.Data, "a failed task's output and exit code were lost")
}

// timesOut is a runtime whose one-shot runs out of time after it printed: the
// runtime returns what it captured with the error, as the adapters do.
type timesOut struct {
	*fakes.Runtime
	printed ports.ExitResult
}

func (r timesOut) RunOneShot(context.Context, ports.RuntimeConfig, string, ports.RunOptions) (ports.ExitResult, error) {
	return r.printed, domain.RuntimeError(context.DeadlineExceeded, "docker compose run timed out after 2m0s")
}

// A task that runs out of time keeps what it printed until then, for the
// failure's tail, --output and --json, as one that exits does (RFC 0035
// decision 21). It has no exit code of its own: the runtime's, a signal's, is
// not the task's.
func TestATaskThatTimesOutKeepsWhatItPrinted(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	h.Deps.Runtime = timesOut{Runtime: h.Runtime, printed: ports.ExitResult{
		ExitCode: -1, Stdout: "indexed 12 of 40", Stderr: "waiting for the index lock", Truncated: true,
	}}

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "timed out")
	assert.Equal(t, ops.TaskRun{
		Task: "reindex", Service: "app",
		Stdout: "indexed 12 of 40", Stderr: "waiting for the index lock", Truncated: true,
	}, result.Data, "what the task printed before it ran out of time was lost")
	payload, err := json.Marshal(result.Data)
	require.NoError(t, err)
	assert.Contains(t, string(payload), `"exit_code":null`, "--json said the task exited 0")
}

// One that printed nothing before it ran out of time is still a run with no
// exit code, and --json says so rather than leaving the payload out.
func TestATaskThatTimesOutSilentlyStillHasNoExitCode(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	h.Deps.Runtime = timesOut{Runtime: h.Runtime, printed: ports.ExitResult{ExitCode: -1}}

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.ErrorContains(t, err, "timed out")
	assert.Equal(t, ops.TaskRun{Task: "reindex", Service: "app"}, result.Data,
		"a run that printed nothing before it timed out left no payload")
}

// "Nothing to do" is the migration ABI's, and nothing reads it from a task.
func TestExitTwoFailsATask(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	h.Runtime.OneShotResults["app"] = ports.ExitResult{ExitCode: 2}

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited with code 2")
}

// Every refusal comes before the lock, so none of them runs a container or
// writes a record: a refused request is not something that happened.
func TestATaskIsRefusedBeforeAnythingRuns(t *testing.T) {
	cases := map[string]struct {
		opts ops.TaskOptions
		want string
		code int
	}{
		"an unknown task": {
			ops.TaskOptions{Name: "sed"}, `declares no task named "sed"`, domain.ExitUsage,
		},
		"arguments to a task without args": {
			ops.TaskOptions{Name: "reindex", Args: []string{"--all"}}, "takes no arguments", domain.ExitUsage,
		},
		"a dev-only task on production": {
			ops.TaskOptions{Name: "seed"}, "may run only on dev machines, and this one is production", domain.ExitPreflight,
		},
		"a forced dev-only task on production": {
			ops.TaskOptions{Name: "seed", Options: ops.Options{Force: true}}, "may run only on dev", domain.ExitPreflight,
		},
		"a resume": {
			ops.TaskOptions{Name: "reindex", Options: ops.Options{Resume: true}}, "cannot continue a task", domain.ExitUsage,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			h := taskHarness(t, "", seedTask, reindexTask)
			before := len(h.Runtime.OneShots)

			_, err := ops.RunTask(context.Background(), h.Deps, tc.opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Equal(t, tc.code, domain.ExitCode(err))
			assert.Len(t, h.Runtime.OneShots, before, "a refused task ran")
			assert.Empty(t, taskRecords(t, h), "a refused task was journalled")
		})
	}
}

func TestATaskOnAServiceTheReleaseDoesNotDefineIsRefused(t *testing.T) {
	h := taskHarness(t, "", "  audit:\n    service: auditor\n    command: [audit]\n")
	before := len(h.Runtime.OneShots)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "audit"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `runs the service "auditor", which the release's runtime configuration does not define`)
	assert.Contains(t, domain.AsError(err).Hint, "app, db", "the refusal did not say which services there are")
	assert.Len(t, h.Runtime.OneShots, before,
		"the runtime's own failure for a missing service would have passed for the task's exit code")
}

// The validated list leaves out a service behind a profile that is not active,
// which is where a one-off tool usually lives and which the one-shot starts
// when named. Refusing it would refuse the common case.
func TestATaskOnAServiceBehindAProfileRuns(t *testing.T) {
	h := taskHarness(t, "", "  audit:\n    service: tools\n    command: [audit]\n")
	h.Runtime.Images["tools"] = "registry.example/demo/tools@sha256:" + strings.Repeat("3", 64)
	before := len(h.Runtime.OneShots)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "audit"})
	require.NoError(t, err)
	assert.Len(t, h.Runtime.OneShots, before+1)
}

// A one-off tool is as often built from the release as pulled, and a built
// service has no image to report. It is still a service the one-shot starts.
func TestATaskOnABuiltServiceBehindAProfileRuns(t *testing.T) {
	h := taskHarness(t, "", "  audit:\n    service: tools\n    command: [audit]\n")
	h.Runtime.Images["tools"] = ""
	before := len(h.Runtime.OneShots)

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "audit"})
	require.NoError(t, err)
	assert.Len(t, h.Runtime.OneShots, before+1)
}

// The runtime keeps the head of a long output, and the payload says when that
// is all the operator is getting.
func TestATaskWhoseOutputWasCutSaysSo(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	h.Runtime.OneShotResults["app"] = ports.ExitResult{Stdout: "row 1", Truncated: true}

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: "reindex"})
	require.NoError(t, err)
	run, ok := result.Data.(ops.TaskRun)
	require.True(t, ok, "the result carries no task run")
	assert.True(t, run.Truncated, "a cut output was reported as the whole of it")
}

func TestAPlannedTaskRunsNothing(t *testing.T) {
	h := taskHarness(t, "", reindexTask)
	before := len(h.Runtime.OneShots)

	result, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{
		Name: "reindex", Options: ops.Options{DryRun: true},
	})
	require.NoError(t, err)
	assert.Equal(t, "would run task reindex in app", result.Summary)
	assert.Len(t, h.Runtime.OneShots, before, "a plan ran the task")
	assert.Empty(t, taskRecords(t, h), "a plan was journalled")
}

func TestTaskListSaysWhichTasksThisMachineMayRun(t *testing.T) {
	production := taskHarness(t, "", seedTask, reindexTask)
	tasks, err := ops.ListTasks(context.Background(), production.Deps)
	require.NoError(t, err)
	require.Len(t, tasks, 2)
	assert.Equal(t, "reindex", tasks[0].Name, "the listing is not in a stable order")
	assert.True(t, tasks[0].Allowed, "a task listing no modes runs everywhere")
	assert.False(t, tasks[1].Allowed, "a dev-only task was offered on production")
	assert.True(t, tasks[1].Args)
	assert.Equal(t, []string{"dev"}, tasks[1].Modes)
	assert.Equal(t, "Fill an empty database with demo data", tasks[1].Description)

	sandbox := taskHarness(t, domain.ModeDev, seedTask)
	tasks, err = ops.ListTasks(context.Background(), sandbox.Deps)
	require.NoError(t, err)
	require.Len(t, tasks, 1)
	assert.True(t, tasks[0].Allowed)
}

// A plan prints the step it would run, and the operator's arguments are as
// sensitive there as in the journal: unscrubbed, they are left out of it too.
func TestAPlanShowsNoArgumentItCouldNotScrub(t *testing.T) {
	const secret = "a-real-database-password"
	h := taskHarness(t, domain.ModeDev, seedTask)
	h.Deps.Redactor = logging.NewRedactor()
	h.Secrets.Fail["Load"] = domain.SecretsError(nil, "no age identity on this machine")

	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{
		Name: "seed", Args: []string{"--password", secret}, Options: ops.Options{DryRun: true},
	})
	require.NoError(t, err)

	plans := h.Events.OfKind(events.KindPlan)
	require.NotEmpty(t, plans)
	for _, step := range plans[len(plans)-1].Plan {
		assert.NotContains(t, step.Description, secret, "the plan printed an argument it could not scrub")
	}
}

// composeTaskRun runs a task through the Compose adapter, with the docker CLI
// scripted as a machine that is up answers, and returns every command the run
// spawned. Each `docker compose` is a process of 40-odd MiB, paid again on
// every facts refresh (#575).
func composeTaskRun(t *testing.T, task, closure string) []string {
	t.Helper()
	h := taskHarness(t, "", task)
	runner := fakes.NewScripted()
	// Named, `config` resolves the service and what it depends on; unnamed,
	// what the configuration starts. Matched in that order.
	runner.OnOutput("json tools", closure)
	runner.OnOutput(" config ", `{"services":{"app":{},"db":{}}}`)
	runner.OnOutput("ps --all --quiet", "c1\nc2\n")
	runner.OnOutput(" inspect ", "app\t\ttrue\tbind \ndb\t\ttrue\tbind \n")
	runner.OnOutput(" ps --all --format json", `{"Name":"demo-job-1","Service":"job","State":"exited","ExitCode":0}`)
	h.Deps.Runtime = compose.New(runner)

	name, _, _ := strings.Cut(strings.TrimSpace(task), ":")
	_, err := ops.RunTask(context.Background(), h.Deps, ops.TaskOptions{Name: name})
	require.NoError(t, err)

	var lines []string
	for _, c := range runner.Calls() {
		lines = append(lines, strings.Join(c.Argv, " "))
	}
	return lines
}

// workingDirLabel is the label `docker ps` filters on to ask whether another
// tree runs the product (#873).
const workingDirLabel = "com.docker.compose.project.working_dir"

// countCalls is how many of the command lines hold every word given.
func countCalls(lines []string, words ...string) int {
	n := 0
	for _, line := range lines {
		fields := strings.Fields(line)
		if !slices.ContainsFunc(words, func(w string) bool { return !slices.Contains(fields, w) }) {
			n++
		}
	}
	return n
}

// A task on a service the configuration starts reads the configuration once:
// the validation's answer says the service is defined, and its dependencies
// are started services, which the run's cleanup leaves as `up` would.
func TestATaskOnAStartedServiceReadsItsConfigurationOnce(t *testing.T) {
	lines := composeTaskRun(t, reindexTask, "")
	assert.Equal(t, 1, countCalls(lines, "config"), "the configuration was read again:\n%s", strings.Join(lines, "\n"))
	assert.Equal(t, 1, countCalls(lines, "run"), "the task did not run once")
	assert.Equal(t, 1, countCalls(lines, "label="+workingDirLabel),
		"whether another tree runs the product was asked other than once:\n%s", strings.Join(lines, "\n"))
	assert.Len(t, lines, 6, "docker was run more often than a task needs:\n%s", strings.Join(lines, "\n"))
}

// A task behind a profile is confirmed by name, and what its run starts is read
// once for the image mounts and the cleanup both. Removing the job it left is
// the one command more.
func TestATaskBehindAProfileReadsWhatItsRunStartsOnce(t *testing.T) {
	lines := composeTaskRun(t, "  audit:\n    service: tools\n    command: [audit]\n",
		`{"services":{"tools":{},"job":{},"db":{}}}`)
	assert.Equal(t, 2, countCalls(lines, "config", "tools"),
		"the service's closure was read other than once to confirm it and once to run it:\n%s", strings.Join(lines, "\n"))
	assert.Equal(t, 1, countCalls(lines, "config")-countCalls(lines, "config", "tools"),
		"the configuration as a whole was read again:\n%s", strings.Join(lines, "\n"))
	assert.Equal(t, 1, countCalls(lines, "rm", "demo-job-1"), "the completed job was not removed")
	assert.Equal(t, 1, countCalls(lines, "label="+workingDirLabel),
		"whether another tree runs the product was asked other than once:\n%s", strings.Join(lines, "\n"))
	assert.Len(t, lines, 10, "docker was run more often than a task needs:\n%s", strings.Join(lines, "\n"))
}
