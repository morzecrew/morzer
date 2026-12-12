package suite

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The four commands that reach into a running deployment, against the fake
// runtime.
//
// What the fakes can prove here is the half that is this project's: which
// options reach the port, what the redactor does to a stream, what the journal
// records about an exec, and which refusals fire. What they cannot prove --
// that `--tail` and `--since` are flags Docker accepts -- is the container
// lane's, and the runtime contract suite is where it lives.

// running brings the deployment up so the four inspection commands have
// something to inspect.
func (h *harness) running(t *testing.T) {
	t.Helper()
	h.install()
	h.setHookEnv()
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
}

func TestLogsPassesWhatTheOperatorAskedForToTheRuntime(t *testing.T) {
	h := newHarness(t)
	h.running(t)

	since := time.Date(2026, 8, 11, 9, 0, 0, 0, time.UTC)
	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{
		Services: []string{"app"},
		Tail:     5,
		Since:    since,
		Follow:   true,
	})
	require.NoError(t, err)
	require.NoError(t, stream.Close())

	// Asserted on the options the port received, not on the output.
	// Asserting on output passes just as well for a command that ignored
	// every flag and streamed everything, which is the failure this is
	// written to catch.
	require.Len(t, h.Runtime.LogRequests, 1)
	got := h.Runtime.LogRequests[0]
	assert.Equal(t, []string{"app"}, got.Services)
	assert.Equal(t, 5, got.Tail)
	assert.True(t, got.Since.Equal(since), "the --since instant did not reach the runtime")
	assert.True(t, got.Follow)
	assert.False(t, got.Timestamps,
		"the human stream must not ask for timestamps: the runtime's own layout "+
			"is what an operator reads")
}

func TestLogsScrubsThisInstallationsSecretsFromTheStream(t *testing.T) {
	const secret = "a-real-database-password"

	h := newHarness(t)
	h.running(t)
	h.Runtime.LogOutput = "demo-app-1  | connecting with " + secret + "\n"

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Redact: true})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()

	out, err := io.ReadAll(stream)
	require.NoError(t, err)

	assert.True(t, stream.RedactionArmed,
		"the secret values were not loaded, so this test would pass against a "+
			"redactor that knows nothing")
	assert.NotContains(t, string(out), secret)
	// The line is still there. Without this, a filter that dropped the
	// whole line would pass the assertion above while losing the log.
	assert.Contains(t, string(out), "connecting with "+domain.Redacted)
}

func TestLogsWithoutRedactionStreamTheBytesTheContainerWrote(t *testing.T) {
	const secret = "a-real-database-password"

	h := newHarness(t)
	h.running(t)
	h.Runtime.LogOutput = "demo-app-1  | connecting with " + secret + "\n"

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Redact: false})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()

	out, err := io.ReadAll(stream)
	require.NoError(t, err)

	// The other half of the pair. A redaction test that only tests the on
	// case cannot tell redaction from a stream that dropped the line, and a
	// --no-redact that quietly kept redacting would be a flag that lies.
	assert.Contains(t, string(out), secret)
	assert.False(t, stream.RedactionArmed)
}

func TestLogsStillAnswerWhenTheSecretValuesCannotBeRead(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Secrets.Fail["Load"] = domain.SecretsError(nil, "no age identity on this machine")
	h.Runtime.LogOutput = "demo-app-1  | still here\n"

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Redact: true})
	require.NoError(t, err,
		"a machine whose secret state will not decrypt is a machine somebody is "+
			"already debugging; refusing to show its logs takes the tool away "+
			"exactly then")
	defer func() { _ = stream.Close() }()

	out, err := io.ReadAll(stream)
	require.NoError(t, err)
	assert.Contains(t, string(out), "still here")

	// And it says so, rather than letting an operator read an unfiltered
	// stream believing it was filtered.
	assert.False(t, stream.RedactionArmed)
}

func TestAnOversizedLineCannotBeTurnedIntoARecord(t *testing.T) {
	// Reachable only with redaction off -- the filter drops such a line
	// before it gets here -- which is the one case nothing upstream has
	// bounded. It is a named refusal rather than a truncated record,
	// because half a log line attributed to a service is worse than none.
	huge := "demo-app-1  | " + strings.Repeat("x", 80<<10) + "\n"
	stream := &ops.LogStream{ReadCloser: io.NopCloser(strings.NewReader(huge))}

	err := stream.Lines(func(ports.LogLine) error { return nil })
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "cannot be turned into a record")
	assert.Contains(t, domain.AsError(err).Hint, "without --json")
}

func TestLogsRedactsASecretSplitAcrossTwoReads(t *testing.T) {
	const secret = "a-real-database-password"

	h := newHarness(t)
	h.running(t)
	// The boundary falls inside the value, which is where a filter that
	// scrubbed whatever each read happened to bring in leaks: neither half
	// matches, and both are written out.
	h.Runtime.LogWrites = []string{
		"demo-app-1  | connecting with a-real-data",
		"base-password now\n",
	}

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Redact: true})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()

	out, err := io.ReadAll(stream)
	require.NoError(t, err)
	assert.NotContains(t, string(out), secret,
		"a secret straddling a read boundary reached the operator's terminal")
	assert.Contains(t, string(out), domain.Redacted)
}

func TestLogsAttributesEachLineToItsService(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.LogOutput = "" +
		"demo-app-1  | 2026-08-11T09:12:33Z started on :8080\n" +
		"demo-db-1  | 2026-08-11T09:12:34.5Z ready to accept connections\n" +
		"demo-app-1 exited with code 0\n"

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Structured: true})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()

	var lines []ports.LogLine
	require.NoError(t, stream.Lines(func(l ports.LogLine) error {
		lines = append(lines, l)
		return nil
	}))
	require.Len(t, lines, 3)

	assert.Equal(t, "demo-app-1", lines[0].Container)
	assert.Equal(t, "app", lines[0].Service, "the container was not attributed to its service")
	assert.Equal(t, "started on :8080", lines[0].Text)
	assert.True(t, lines[0].At.Equal(time.Date(2026, 8, 11, 9, 12, 33, 0, time.UTC)),
		"the container's own instant is what a record carries, not the moment "+
			"the manager read it")

	assert.Equal(t, "db", lines[1].Service)

	// The runtime's own narration has no frame, and it is the line that
	// explains why the rest stopped. Dropping it would hide exactly that.
	assert.Empty(t, lines[2].Container)
	assert.Equal(t, "demo-app-1 exited with code 0", lines[2].Text)
}

func TestARecordDropsTheNULBytesComposeSometimesPutsBeforeItsInstant(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	// As CI's real Compose wrote it (#743), and a NUL inside the text,
	// which is the container's own and stays.
	h.Runtime.LogOutput = "" +
		"demo-app-1  | \x00\x002026-12-12T15:47:34.493735008Z started on :8080\n" +
		"demo-db-1  | 2026-12-12T15:47:35Z a\x00b\n"

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Structured: true})
	require.NoError(t, err)
	defer func() { _ = stream.Close() }()

	var lines []ports.LogLine
	require.NoError(t, stream.Lines(func(l ports.LogLine) error {
		lines = append(lines, l)
		return nil
	}))
	require.Len(t, lines, 2)

	assert.True(t, lines[0].At.Equal(time.Date(2026, 12, 12, 15, 47, 34, 493735008, time.UTC)),
		"the instant after the NUL bytes was not read, so the record has no `ts`")
	assert.Equal(t, "started on :8080", lines[0].Text)
	assert.Equal(t, "a\x00b", lines[1].Text, "a NUL the container wrote inside its text was dropped")
}

func TestStructuredLogsAskTheRuntimeForTimestamps(t *testing.T) {
	h := newHarness(t)
	h.running(t)

	stream, err := ops.StreamLogs(context.Background(), h.Deps, ops.LogsOptions{Structured: true})
	require.NoError(t, err)
	require.NoError(t, stream.Close())

	require.Len(t, h.Runtime.LogRequests, 1)
	assert.True(t, h.Runtime.LogRequests[0].Timestamps,
		"a record carrying a `ts` field has to get that instant from the container")
}

func TestPsReportsWhatIsRunning(t *testing.T) {
	h := newHarness(t)
	h.running(t)

	services, err := ops.ListServices(context.Background(), h.Deps)
	require.NoError(t, err)
	require.NotEmpty(t, services)
	for _, s := range services {
		assert.NotEmpty(t, s.Name)
		assert.NotEmpty(t, s.Container,
			"%s reports no container, so nothing can tell two replicas apart", s.Name)
	}
}

func TestStatsRefusesByNameWhenTheRuntimeCannotReport(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.Fail["Stats"] = domain.RuntimeError(domain.ErrUnsupported,
		"this runtime does not report resource statistics")

	_, err := ops.SampleStats(context.Background(), h.Deps)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrUnsupported),
		"an unsupported capability must be refused by name: an empty table is "+
			"indistinguishable from an idle deployment, which is the wrong thing "+
			"to show somebody diagnosing load")
}

func TestStatsSamplesOnceAndReturnsWhatTheRuntimeReported(t *testing.T) {
	h := newHarness(t)
	h.running(t)

	rx, tx := int64(1024), int64(2048)
	h.Runtime.StatsResult = []ports.ServiceStats{{
		Service: "app", Container: "demo-app-1", Replica: 1,
		CPUPercent: 12.5, MemoryBytes: 64 << 20, MemoryLimit: 512 << 20,
		NetRxBytes: &rx, NetTxBytes: &tx,
	}}

	stats, err := ops.SampleStats(context.Background(), h.Deps)
	require.NoError(t, err)
	require.Len(t, stats, 1)
	assert.Equal(t, 1, h.Runtime.StatsCalls, "one invocation must be one sample")
	assert.Nil(t, stats[0].BlockRead,
		"a counter the host does not account for must stay unreported rather "+
			"than becoming a zero")
}

func TestExecPropagatesTheCommandsExitCode(t *testing.T) {
	for _, code := range []int{0, 1, 127} {
		h := newHarness(t)
		h.running(t)
		h.Runtime.ExecResults["app"] = ports.ExitResult{ExitCode: code, Stdout: "out"}

		res, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
			Service: "app", Argv: []string{"true"},
		})
		require.NoError(t, err, "a command that ran and exited is a result, not a failure")
		assert.Equal(t, code, res.ExitCode,
			"a manager that flattened the exit code would make `morzer exec` "+
				"unusable in a script")
	}
}

func TestExecIsJournalledWithItsArgvAndWithoutItsOutput(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.ExecResults["app"] = ports.ExitResult{
		ExitCode: 0,
		Stdout:   "row-one\nrow-two\n",
	}

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"psql", "-c", "select 1"},
	})
	require.NoError(t, err)

	records, err := h.Deps.State.Operations(context.Background(), ops.OperationFilterAll())
	require.NoError(t, err)

	var record *domain.OperationRecord
	for i := range records {
		if records[i].Type == domain.OpTypeExec {
			record = &records[i]
		}
	}
	require.NotNil(t, record, "nothing recorded that a human was inside the deployment")

	assert.Equal(t, "psql -c select 1", record.Flags["argv"])
	assert.Equal(t, "app", record.Flags["service"])
	assert.Equal(t, "0", record.Flags["exit_code"])

	// The output is arbitrary vendor data plus whatever the operator's
	// command printed, and a journal holding it would be a second copy of
	// the product's data in a file nobody thinks of as one.
	assert.NotContains(t, journalText(t, record), "row-one")
}

func TestExecKeepsTheOperatorsPasswordOutOfTheJournal(t *testing.T) {
	const secret = "a-real-database-password"

	h := newHarness(t)
	h.running(t)

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app",
		Argv:    []string{"psql", "postgresql://demo:" + secret + "@localhost/demo"},
	})
	require.NoError(t, err)

	records, err := h.Deps.State.Operations(context.Background(), ops.OperationFilterAll())
	require.NoError(t, err)

	for _, rec := range records {
		if rec.Type != domain.OpTypeExec {
			continue
		}
		assert.NotContains(t, rec.Flags["argv"], secret,
			"the journal is a file this manager writes and keeps, and a password "+
				"in an argv is the ordinary case")
		assert.Contains(t, rec.Flags["argv"], domain.Redacted)
	}
}

func TestExecOmitsTheArgvItCouldNotScrub(t *testing.T) {
	const secret = "a-real-database-password"

	h := newHarness(t)
	h.running(t)

	// A redactor that has never been armed, which is what every `morzer
	// exec` invocation starts with: it is its own process, and nothing
	// before it has loaded this installation's secrets. The harness's own
	// apply armed the shared one a moment ago, so without this the test
	// would pass on a value that was registered by something else entirely.
	h.Deps.Redactor = logging.NewRedactor()

	// And the secret state will not decrypt -- a missing age key, a machine
	// mid-recovery. Arming it now is the one thing that could have taught
	// the redactor this password, so an argv written down verbatim puts it
	// in a file this manager keeps.
	h.Secrets.Fail["Load"] = domain.SecretsError(nil, "no age identity on this machine")

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app",
		Argv:    []string{"psql", "postgresql://demo:" + secret + "@localhost/demo"},
	})
	require.NoError(t, err,
		"a machine whose secret state will not decrypt is one somebody is already "+
			"debugging; refusing to let them into a container takes the tool away "+
			"exactly then")

	records, err := h.Deps.State.Operations(context.Background(), ops.OperationFilterAll())
	require.NoError(t, err)

	var record *domain.OperationRecord
	for i := range records {
		if records[i].Type == domain.OpTypeExec {
			record = &records[i]
		}
	}
	require.NotNil(t, record, "the fact that a human was inside the deployment was lost")

	// The record still says who was where and what it exited with. What it
	// drops is the one field it cannot promise is clean, and it says that
	// rather than leaving a reader to wonder where the argv went.
	assert.NotContains(t, journalText(t, record), secret)
	assert.Empty(t, record.Flags["argv"])
	assert.Contains(t, record.Flags["argv_omitted"], "could not be")
	assert.Equal(t, "app", record.Flags["service"])
	assert.Equal(t, "0", record.Flags["exit_code"])
}

func TestExecRefusesAServiceThatIsNotRunning(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.Services["app"] = ports.ServiceState{
		Name: "app", Container: "demo-app-1", State: "exited", ExitCode: 137,
	}

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"true"},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "exited",
		"the refusal must name the state: `exited` and `restarting` send an "+
			"operator to different places")

	// And nothing was journalled: a refused command is not something a
	// human did inside the deployment.
	records, err := h.Deps.State.Operations(context.Background(), ops.OperationFilterAll())
	require.NoError(t, err)
	for _, rec := range records {
		assert.NotEqual(t, domain.OpTypeExec, rec.Type,
			"a command that never ran was recorded as one that did")
	}
}

// A one-off run of a stopped service is listed under the service's name, and
// is none of its instances: the command would go to the service's container,
// so the refusal still names the service's own state (#704).
func TestExecRefusesAStoppedServiceWhoseOneOffRunIsGoing(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.Services["app"] = ports.ServiceState{
		Name: "app", Container: "demo-app-1", State: "exited", ExitCode: 137,
	}
	h.Runtime.Services["app-run"] = ports.ServiceState{
		Name: "app", Container: "demo-app-run-0a1b2c3d", State: "running", OneOff: true,
	}

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"true"},
	})
	require.Error(t, err, "exec passed its pre-check on a one-off run's row")
	assert.Contains(t, err.Error(), "service app is exited")
}

// TestExecRefusesAServiceThatStoppedAfterThePreCheck (#97).
//
// The pre-check and the exec are two calls, so the container can stop between
// them. Compose then exits 1 with its own message, and that read as the
// command's own status: exit 1 instead of 7, and no word from the manager
// about the service.
func TestExecRefusesAServiceThatStoppedAfterThePreCheck(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.ExecResults["app"] = ports.ExitResult{
		ExitCode: 1, Stderr: "service \"app\" is not running\n",
	}
	h.Runtime.OnCall = func(method string) {
		if method == "Exec" {
			h.Runtime.Services["app"] = ports.ServiceState{
				Name: "app", Container: "demo-app-1", State: "exited", ExitCode: 0,
			}
		}
	}

	res, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"true"},
	})
	require.Error(t, err, "Compose's exit 1 was passed off as the command's")
	assert.True(t, errors.Is(err, domain.ErrRuntime))
	assert.Contains(t, err.Error(), "service app is exited")
	assert.Equal(t, "service \"app\" is not running\n", res.Stderr,
		"what Compose or the command printed was dropped; a command that ran "+
			"before its container stopped has output an operator needs")
}

// TestExecRunsInAScaledServiceWhileOneInstanceIsUp: Compose runs the command
// in any instance that is up, so a stopped first instance is no reason to
// refuse.
func TestExecRunsInAScaledServiceWhileOneInstanceIsUp(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.Services["app"] = ports.ServiceState{
		Name: "app", Container: "demo-app-1", State: "exited", ExitCode: 137,
	}
	h.Runtime.Services["app#2"] = ports.ServiceState{
		Name: "app", Container: "demo-app-2", State: ports.StateRunning,
	}
	h.Runtime.ExecResults["app"] = ports.ExitResult{ExitCode: 3}

	res, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"false"},
	})
	require.NoError(t, err, "refused on the first instance listed")
	assert.Equal(t, 3, res.ExitCode)
}

// TestExecRefusesAServiceRemovedWhileTheCommandRan: the pre-check already found
// the service, so a later listing without it is a removed container rather
// than a name the operator got wrong.
func TestExecRefusesAServiceRemovedWhileTheCommandRan(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.ExecResults["app"] = ports.ExitResult{ExitCode: 1}
	h.Runtime.OnCall = func(method string) {
		if method == "Exec" {
			delete(h.Runtime.Services, "app")
		}
	}

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"true"},
	})
	require.Error(t, err)
	assert.Equal(t, domain.ExitRuntime, domain.ExitCode(err),
		"a container removed under the command was reported as a misspelt service")
	assert.NotContains(t, err.Error(), "no service named")
}

// TestExecKeepsTheCommandsExitCodeWhenTheRecheckCannotRead: the recheck can
// only turn a failure into a refusal when it sees the service down. A status
// it could not read is no evidence, and replacing the command's exit code with
// the runtime's error would hand a script the wrong failure.
func TestExecKeepsTheCommandsExitCodeWhenTheRecheckCannotRead(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	h.Runtime.ExecResults["app"] = ports.ExitResult{ExitCode: 3, Stderr: "no such table\n"}
	h.Runtime.OnCall = func(method string) {
		if method == "Exec" {
			h.Runtime.Fail["Status"] = domain.RuntimeError(nil, "injected: daemon unreachable")
		}
	}

	res, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "app", Argv: []string{"psql"},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.ExitCode)
}

func TestExecNamesTheServicesWhenAskedForOneThatDoesNotExist(t *testing.T) {
	h := newHarness(t)
	h.running(t)

	_, err := ops.ExecInService(context.Background(), h.Deps, ops.ExecOptions{
		Service: "worker", Argv: []string{"true"},
	})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	assert.Contains(t, domain.AsError(err).Hint, "app")
}

func TestTheFourInspectionCommandsTakeNoLock(t *testing.T) {
	h := newHarness(t)
	h.running(t)
	ctx := context.Background()

	// Held by something else, exactly as during an update. All four have to
	// answer anyway: they are what an operator runs *while* something is
	// happening, which is the case a lock would break.
	release, err := h.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{PID: 4321, Type: "update"},
	})
	require.NoError(t, err)
	defer func() { _ = release() }()

	stream, err := ops.StreamLogs(ctx, h.Deps, ops.LogsOptions{})
	require.NoError(t, err, "`logs` queued behind the lock")
	require.NoError(t, stream.Close())

	_, err = ops.ListServices(ctx, h.Deps)
	require.NoError(t, err, "`ps` queued behind the lock")

	_, err = ops.SampleStats(ctx, h.Deps)
	require.NoError(t, err, "`stats` queued behind the lock")

	_, err = ops.ExecInService(ctx, h.Deps, ops.ExecOptions{Service: "app", Argv: []string{"true"}})
	require.NoError(t, err, "`exec` queued behind the lock")
}

func TestInspectionRefusesBeforeAReleaseIsInstalled(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	require.NoError(t, h.Deps.State.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst_fresh", Product: "demo",
		CreatedAt: domain.NewTime(h.Deps.Now()), Policy: domain.DefaultPolicy(),
	}))

	// Right after `init`. There is no project to look into, and saying so
	// beats an empty table that reads as a deployment with nothing running.
	_, err := ops.ListServices(ctx, h.Deps)
	require.Error(t, err)
	assert.True(t, errors.Is(err, domain.ErrReleaseNotFound))
	assert.Contains(t, domain.AsError(err).Message, "nothing running")
}

// journalText renders a record the way the journal stores it, so an assertion
// about what is *not* in it covers every field rather than the one the test
// remembered to look at.
func journalText(t *testing.T, rec *domain.OperationRecord) string {
	t.Helper()
	var b strings.Builder
	b.WriteString(string(rec.Type) + " " + string(rec.Status))
	for k, v := range rec.Flags {
		b.WriteString(" " + k + "=" + v)
	}
	for _, step := range rec.Steps {
		b.WriteString(" " + step.ID + " " + step.Message + " " + step.Error)
	}
	return b.String()
}

// rotatingRuntime keeps its services' logs itself, as launchd does.
type rotatingRuntime struct {
	ports.Runtime
	cfg ports.RuntimeConfig
}

func (r *rotatingRuntime) RotateLogs(_ context.Context, cfg ports.RuntimeConfig) ([]string, error) {
	r.cfg = cfg
	return []string{"app", "killswitch"}, nil
}

// `logs --rotate` asks the runtime to rotate the installation's logs, naming
// the installation, and is refused under a runtime whose engine keeps them
// (#661).
func TestRotateLogsAsksARuntimeThatKeepsItsLogs(t *testing.T) {
	h := newHarness(t)
	_, err := ops.RotateLogs(context.Background(), h.Deps)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "the manager has none to rotate")

	inst := h.install()
	rt := &rotatingRuntime{Runtime: h.Runtime}
	h.Deps.Runtime = rt
	result, err := ops.RotateLogs(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.Equal(t, inst.Product, rt.cfg.Product)
	assert.Equal(t, ops.LogRotateReport{Rotated: []string{"app", "killswitch"}}, result.Data)
	assert.Contains(t, result.Summary, "rotated the logs of app, killswitch")
}
