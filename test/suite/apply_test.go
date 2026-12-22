package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/hooks"
	"github.com/morzecrew/morzer/internal/adapters/render/gotemplate"
	"github.com/morzecrew/morzer/internal/adapters/source/local"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/test/fakes"
)

// harness is a complete deployment wired against in-memory adapters.
//
// This is the "fake-adapter integration" level from the testing strategy: a
// real operation, a real step engine, a real state store on a real temp
// filesystem — but no Docker, no root, no network. It runs in milliseconds,
// which is what makes it usable as the default regression net.
type harness struct {
	t *testing.T

	Deps    *ops.Deps
	Runtime *fakes.Runtime
	Secrets *fakes.SecretStore
	Health  *fakes.Health
	Backup  *fakes.Backup
	Locker  *fakes.Locker

	// Supervisor and Renderer are wired only when a test asks: most
	// operations never touch them, and a host with no systemd is the
	// default a container deployment has.
	Supervisor *fakes.Supervisor
	Renderer   *fakes.Renderer
	Events     *fakes.Collector

	Root    string
	Paths   domain.Paths
	Release domain.Release
}

// toolsHere answers the version probes for sops and the fake runtime's Docker
// and Compose, so no test depends on what the machine running the suite has
// installed: init checks them before it creates anything (#486). A test about
// a missing tool scripts its own registry. Every other tool is the host's.
type toolsHere struct{ infraexec.Runner }

func (r toolsHere) Look(name string) (string, error) {
	if name == "sops" || name == "docker" {
		return "/usr/bin/" + name, nil
	}
	return r.Runner.Look(name)
}

func (r toolsHere) Run(ctx context.Context, cmd infraexec.Command) (infraexec.Result, error) {
	switch {
	case cmd.Argv[0] == "/usr/bin/sops":
		return infraexec.Result{Stdout: "sops 3.13.3\n"}, nil
	case cmd.Argv[0] == "/usr/bin/docker" && len(cmd.Argv) > 1 && cmd.Argv[1] == "compose":
		return infraexec.Result{Stdout: "5.5.1\n"}, nil
	case cmd.Argv[0] == "/usr/bin/docker":
		return infraexec.Result{Stdout: `{"Client":{"Version":"29.7.2"},"Server":{"Version":"29.7.2"}}`}, nil
	}
	return r.Runner.Run(ctx, cmd)
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	return newHarnessFor(t, "demo")
}

// newHarnessFor is newHarness for a product of another name: the example
// bundle with the name changed throughout, for a test that needs two products.
func newHarnessFor(t *testing.T, product string) *harness {
	t.Helper()
	return newHarnessAt(t, product, domain.PathsUnder)
}

// newHarnessAt is newHarnessFor in a layout built under a temporary directory,
// whose root the harness then calls its Root.
func newHarnessAt(t *testing.T, product string, layout func(dir, product string) domain.Paths) *harness {
	t.Helper()

	paths := layout(t.TempDir(), product)
	root := paths.Root()

	// The release is a real copy of the example bundle, so the manifest
	// loader, the hook ABI and the template renderer are all genuinely
	// exercised.
	releaseRoot := filepath.Join(paths.ReleasesDir(), "1.2.0")
	copyBundle(t, testBundlePath(t), releaseRoot)
	if product != "demo" {
		renameProduct(t, releaseRoot, product)
	}

	rel, err := release.Load(releaseRoot)
	require.NoError(t, err)

	for _, dir := range paths.ManagedDirs() {
		require.NoError(t, os.MkdirAll(dir.Path, os.FileMode(dir.Mode)))
		require.NoError(t, os.Chmod(dir.Path, os.FileMode(dir.Mode)))
	}

	bus := events.NewStrictBus()
	collector := fakes.NewCollector()
	bus.Subscribe(collector)

	stateStore := state.New(paths)
	runner := infraexec.New()

	h := &harness{
		t:          t,
		Runtime:    fakes.NewRuntime(),
		Secrets:    fakes.NewSecretStore(),
		Health:     fakes.NewHealth(),
		Backup:     fakes.NewBackup(),
		Locker:     fakes.NewLocker(),
		Supervisor: fakes.NewSupervisor(),
		Renderer:   fakes.NewRenderer(),
		Events:     collector,
		Root:       root,
		Paths:      paths,
		Release:    rel,
	}

	// The health fake polls until the context expires, which is what the
	// port promises and what production does: the health step's own timeout
	// is fifteen minutes. A test that drives a product to "never healthy"
	// is asserting what happens *after* that wait, not the wait itself, so
	// the wait is shortened here -- deliberately, in one visible place,
	// rather than by a fake that gives up in a microsecond and hides that
	// operators sit through the full quarter of an hour.
	h.Health.Patience = 50 * time.Millisecond

	_, redactor := logging.New(logging.Options{Writer: os.Stderr})

	h.Deps = &ops.Deps{
		Paths:    paths,
		State:    stateStore,
		Locker:   h.Locker,
		Runtime:  h.Runtime,
		Secrets:  h.Secrets,
		Backup:   h.Backup,
		Health:   h.Health,
		Renderer: gotemplate.New(),
		// The real directory source and checksum verifier: both are
		// filesystem-only, so using the production adapters here costs
		// nothing and exercises them.
		Source:         local.New(),
		Verifier:       checksum.New(),
		Hooks:          hooks.NewRunner(runner),
		Tools:          tools.NewRegistry(toolsHere{runner}),
		Bus:            bus,
		Engine:         engine.New(stateStore, bus),
		ManagerVersion: domain.MustParseVersion("1.0.0"),
		Redactor:       redactor,
		Now:            func() time.Time { return time.Date(2026, 8, 3, 12, 0, 0, 0, time.UTC) },
	}
	// As the composition root wires the real store.
	h.Secrets.RenderDirMode = h.Deps.SecretsDirMode

	return h
}

// testBundlePath locates the example bundle relative to this test file.
func testBundlePath(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	require.NoError(t, err)
	return filepath.Join(wd, "..", "..", "testdata", "bundle")
}

// copyBundle copies the example bundle, preserving the executable bit on
// hooks: a hook that arrives non-executable is a release validation error, and
// the loader would reject it.
func copyBundle(t *testing.T, src, dst string) {
	t.Helper()
	require.NoError(t, os.MkdirAll(dst, 0o755))

	require.NoError(t, filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)

		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	}))
}

// renameProduct renames the copied bundle's product everywhere it appears:
// the manifest, its paths, the compose project, and the hook ABI's prefix the
// hooks and compose files read.
func renameProduct(t *testing.T, releaseRoot, product string) {
	t.Helper()
	upper := strings.ToUpper(product)
	require.NoError(t, filepath.Walk(releaseRoot, func(path string, info os.FileInfo, err error) error {
		if err != nil || info.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		renamed := strings.NewReplacer("DEMO", upper, "Demo", upper[:1]+product[1:], "demo", product).Replace(string(data))
		return os.WriteFile(path, []byte(renamed), info.Mode().Perm())
	}))
}

// install writes the installation and the release pointer, leaving the system
// in the state `init` produces.
func (h *harness) install() domain.Installation {
	h.t.Helper()
	ctx := context.Background()

	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst_01TESTINSTALLATION",
		Product:       h.Paths.Product,
		CreatedAt:     domain.NewTime(h.Deps.Now()),
		Profiles:      []string{"embedded"},
		Domains:       []string{"demo.example"},
		Policy:        domain.DefaultPolicy(),
	}
	require.NoError(h.t, h.Deps.State.SaveInstallation(ctx, inst))
	// The real engine names the installation it was built for in every
	// manifest, and remote retention counts only those.
	h.Backup.InstallationID, h.Backup.Product = inst.ID, inst.Product

	require.NoError(h.t, h.Deps.State.SetCurrentRelease(ctx, domain.ReleaseRecord{
		SchemaVersion: domain.InstallationSchemaVersion,
		Name:          h.Release.Name(),
		Version:       h.Release.Version(),
		Digest:        h.Release.Digest,
		Root:          h.Release.Root,
		InstalledAt:   domain.NewTime(h.Deps.Now()),
	}))

	// The release the harness holds has rewritten config targets, so the
	// hook environment must point at the same place.
	h.Secrets.Seed(map[string]string{
		"db_password": "a-real-database-password",
		"session_key": "a-real-session-key-value",
	})

	return inst
}

// setHookEnv points the bundle's hooks at the test's own directories.
func (h *harness) setHookEnv() {
	prefix := strings.ToUpper(h.Paths.Product)
	h.t.Setenv(prefix+"_DATA_DIR", h.Paths.DataDir())
	h.t.Setenv(prefix+"_SECRETS_DIR", h.Paths.SecretsRenderDir())
	h.t.Setenv(prefix+"_CONFIG_FILE", filepath.Join(h.Root, "/etc", h.Paths.Product, "application.yaml"))
	h.t.Setenv(prefix+"_BACKUP_DIR", h.Paths.BackupsDir())
}

func TestApplyRunsEveryStepAndConverges(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err, "a well-formed deployment must apply cleanly")

	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

	// The runtime saw the calls in the order the pipeline declares.
	assert.Contains(t, h.Runtime.Calls, "Validate")
	assert.Contains(t, h.Runtime.Calls, "Pull")
	assert.Contains(t, h.Runtime.Calls, "Up")

	// Secrets landed on disk with the right permissions.
	secretPath := filepath.Join(h.Paths.SecretsRenderDir(), "db_password")
	info, err := os.Stat(secretPath)
	require.NoError(t, err, "the required secrets must be rendered")
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())

	dirInfo, err := os.Stat(h.Paths.SecretsRenderDir())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm())

	// The configuration was rendered, and it holds a *path* to the secret
	// rather than the secret itself.
	configPath := filepath.Join(h.Root, "/etc/demo/application.yaml")
	config, err := os.ReadFile(configPath)
	require.NoError(t, err)
	assert.Contains(t, string(config), h.Paths.SecretsRenderDir()+"/db_password")
	assert.NotContains(t, string(config), "a-real-database-password",
		"a rendered config in /etc must never contain a credential")

	// The release pointer and the current symlink both moved.
	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.True(t, current.Version.Equal(domain.MustParseVersion("1.2.0")))

	target, err := os.Readlink(h.Paths.CurrentLink())
	require.NoError(t, err)
	assert.Equal(t, h.Release.Root, target)

	// The migrate hook ran and recorded the schema it left behind.
	schemaMarker := filepath.Join(h.Paths.DataDir(), ".schema")
	assert.FileExists(t, schemaMarker, "the migrate hook must have run")
}

// An apply of the installed release installs nothing: the console and status say
// when the release came, not when it last converged.
func TestAnApplyKeepsTheDateTheReleaseWasInstalledOn(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()
	installed := h.Deps.Now()
	h.Deps.Now = func() time.Time { return installed }
	date := func() time.Time {
		current, err := h.Deps.State.CurrentRelease(ctx)
		require.NoError(t, err)
		return current.InstalledAt.UTC()
	}
	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	was := date()

	h.Deps.Now = func() time.Time { return installed.Add(48 * time.Hour) }
	result, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, was, date(), "an apply is not an installation")
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	assert.Equal(t, result.Record.ID, current.OperationID, "the record is still this operation's")

	// A record may name its digest without the algorithm.
	current.Digest = strings.TrimPrefix(current.Digest, "sha256:")
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, was, date(), "the same digest, written another way")

	_, err = ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: stageUpgradeSource(t, h)})
	require.NoError(t, err)
	assert.Equal(t, installed.Add(48*time.Hour).UTC().Truncate(time.Second), date().Truncate(time.Second), "an update is")
}

func TestApplyIsIdempotent(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	second, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "applying an unchanged system must succeed")

	// The configuration step must report itself satisfied rather than
	// rewriting a byte-identical file.
	var configStep domain.StepRecord
	for _, s := range second.Record.Steps {
		if s.ID == "render-configuration" {
			configStep = s
		}
	}
	assert.Equal(t, domain.StepSkipped, configStep.Status,
		"a byte-identical config must not be rewritten; that is what makes apply a no-op")

	// The migrate hook exits 2 (nothing to do) on the second run, which
	// the hook ABI treats as success rather than failure.
	assert.Equal(t, domain.StatusSucceeded, second.Record.Status)
}

func TestApplyDryRunChangesNothing(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	result, err := ops.Apply(context.Background(), h.Deps, ops.Options{DryRun: true})
	require.NoError(t, err)

	assert.Empty(t, h.Runtime.Calls, "a plan must not touch the runtime")
	assert.NoFileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "db_password"),
		"a plan must not render secrets")
	assert.NoFileExists(t, filepath.Join(h.Root, "/etc/demo/application.yaml"),
		"a plan must not write configuration")

	plans := h.Events.OfKind(events.KindPlan)
	require.Len(t, plans, 1, "a dry run must emit exactly one plan")
	assert.NotEmpty(t, plans[0].Plan)

	// The plan shows the config change as a diff, which is what makes it
	// reviewable.
	var sawDiff bool
	for _, step := range plans[0].Plan {
		if step.ID == "render-configuration" && step.Diff != "" {
			sawDiff = true
		}
	}
	assert.True(t, sawDiff, "a configuration change must be shown as a diff in the plan")

	assert.Empty(t, result.Record.FinishedAt.IsZero(),
		"the plan still produces a record, it is just not journaled")
}

func TestApplyFailsWhenARequiredSecretIsMissing(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	// Remove a required secret. This must fail before anything mutates.
	require.NoError(t, h.Secrets.Remove(context.Background(), "session_key"))

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)

	assert.Equal(t, domain.ExitSecrets, domain.ExitCode(err),
		"a missing secret must map to exit 6")
	assert.Empty(t, h.Runtime.CallsMatching("Up"),
		"nothing may start when a required secret is absent")
}

func TestApplyCompensatesWhenHealthChecksFail(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	// Over containers already there, as every boot's apply is. A first
	// start that fails takes down what it created (#300).
	applyBaseline(t, h)

	h.Health.Healthy = false

	result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err, "a product that never becomes healthy must fail the apply")

	assert.Equal(t, domain.StatusCompensated, result.Record.Status)
	assert.Equal(t, domain.ExitCompensated, domain.ExitCode(err))

	// The services it started are still running, since an apply has no
	// earlier release to put back, and they read their secrets from here.
	// Every boot runs an apply, so removing them left a machine whose
	// database was slow to come up with containers that cannot restart.
	assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "db_password"),
		"compensation removed the secrets of services that are still running")
}

// TestAFailedApplyThatStartedNothingRemovesItsSecrets: with no container
// started from them, rendered secrets are plaintext nobody reads. That holds
// when start-services ran but the runtime started nothing.
func TestAFailedApplyThatStartedNothingRemovesItsSecrets(t *testing.T) {
	for name, method := range map[string]string{"image pull": "Pull", "service start": "Up"} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			h.setHookEnv()

			h.Runtime.Fail[method] = domain.RuntimeError(nil, "injected: %s refused", method)

			result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.ErrorContains(t, err, "injected: "+method)
			require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)

			assert.NoDirExists(t, h.Paths.SecretsRenderDir(),
				"compensation left plaintext secrets that nothing started from")
		})
	}
}

// A one-off run a killed morzer left behind still reads the rendered secrets
// through its mount, so a failed apply keeps them for it (#704).
func TestAFailedApplyKeepsTheSecretsAOneOffRunReads(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	h.Runtime.Services["app-run"] = ports.ServiceState{
		Name: "app", Container: "demo-app-run-0a1b2c3d", State: "running", OneOff: true,
	}
	h.Runtime.Fail["Pull"] = domain.RuntimeError(nil, "injected: registry unreachable")

	result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.ErrorContains(t, err, "injected: registry unreachable")
	require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)

	assert.DirExists(t, h.Paths.SecretsRenderDir(),
		"compensation removed the secrets a one-off run still reads")
}

// TestAFailedApplyOverRunningServicesKeepsTheirSecrets: this apply started
// nothing, but the previous one did, and those containers read the same files.
// A runtime that cannot say what is running may have them up too.
func TestAFailedApplyOverRunningServicesKeepsTheirSecrets(t *testing.T) {
	for name, statusErr := range map[string]error{
		"running":   nil,
		"not known": domain.RuntimeError(nil, "injected: daemon not answering"),
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			h.setHookEnv()
			_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.NoError(t, err)
			ups := len(h.Runtime.CallsMatching("Up"))

			h.Runtime.Fail["Pull"] = domain.RuntimeError(nil, "injected: registry unreachable")
			if statusErr != nil {
				h.Runtime.Fail["Status"] = statusErr
			}

			result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.ErrorContains(t, err, "registry unreachable")
			require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)
			require.Len(t, h.Runtime.CallsMatching("Up"), ups, "the failed apply must stop before start-services")

			assert.FileExists(t, filepath.Join(h.Paths.SecretsRenderDir(), "db_password"),
				"compensation removed the secrets of services that may still be running")
		})
	}
}

func TestApplyFailsClosedWhenTheRuntimeCannotStart(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	h.Runtime.Fail["Up"] = domain.RuntimeError(nil, "the daemon refused to start the project")

	result, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)

	assert.Equal(t, domain.StatusCompensated, result.Record.Status)

	// The release pointer must not have moved: recording a release that
	// never started would make `status` lie.
	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.True(t, current.Version.Equal(domain.MustParseVersion("1.2.0")),
		"the pointer stays where it was; it is not advanced by a failed apply")
}

func TestApplyJournalsEveryRun(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	records, err := h.Deps.State.Operations(ctx, ops.OperationFilterAll())
	require.NoError(t, err)
	require.NotEmpty(t, records)

	rec := records[0]
	assert.Equal(t, domain.OpTypeApply, rec.Type)
	assert.Equal(t, domain.StatusSucceeded, rec.Status)
	assert.Equal(t, "1.0.0", rec.ManagerVersion)
	assert.Equal(t, "inst_01TESTINSTALLATION", rec.InstallationID)
	assert.NotEmpty(t, rec.Steps)

	// The journal is the audit trail, so every step must be accounted for.
	for _, step := range rec.Steps {
		assert.NotEmpty(t, step.ID)
		assert.NotEqual(t, domain.StepPending, step.Status,
			"a successful run must leave no step pending")
	}
}

func TestStatusReportsDeployedState(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)

	assert.Equal(t, "demo", status.Product)
	assert.Equal(t, "inst_01TESTINSTALLATION", status.InstallationID)
	require.NotNil(t, status.CurrentRelease)
	assert.True(t, status.CurrentRelease.Version.Equal(domain.MustParseVersion("1.2.0")))
	assert.Equal(t, "https://demo.example", status.PublicURL)
	assert.NotEmpty(t, status.Services)
	assert.True(t, status.Healthy())
	assert.Empty(t, status.NeedsAttention)
}

// Between `init` and the first `apply` nothing runs, and asking the runtime about
// a project it has never rendered only produced "cannot read service status".
// The answer an operator needs there is what to run next.
func TestStatusBeforeTheFirstApplySaysToApply(t *testing.T) {
	h := newHarness(t)
	h.install()
	ctx := context.Background()
	h.Runtime.Fail["Status"] = domain.RuntimeError(nil, "cannot read service status")
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "op_init", Type: domain.OpTypeInit, Status: domain.StatusSucceeded,
		StartedAt: domain.NewTime(h.Deps.Now()),
	}))

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	assert.Contains(t, status.Next, "morzer --product demo apply",
		"on a machine with two installations a bare `morzer apply` is refused")
	assert.Empty(t, status.Problems, "a project that was never applied is not a runtime problem")

	// While an operation holds the lock -- the first apply, running -- telling
	// the operator to run it would be wrong.
	release, err := h.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{PID: 4321, Type: "apply"},
	})
	require.NoError(t, err)
	status, err = ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	assert.Empty(t, status.Next, "status named the command that is already running")
	require.NoError(t, release())

	// A first apply that failed may have left containers behind, and they are
	// what the operator needs to see: the runtime is asked again.
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "op_apply", Type: domain.OpTypeApply, Status: domain.StatusFailed,
		StartedAt: domain.NewTime(h.Deps.Now()),
	}))
	status, err = ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	assert.Empty(t, status.Next)
	assert.Contains(t, strings.Join(status.Problems, " "), "cannot read service status")

	// Once something has converged, the runtime is asked and its answer stands.
	delete(h.Runtime.Fail, "Status")
	h.setHookEnv()
	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	status, err = ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err)
	assert.Empty(t, status.Next)
	assert.NotEmpty(t, status.Services)
}

func TestStatusWorksWithoutARelease(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// An installation with no release must still produce a status: this
	// is the state right after `init`.
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst_fresh", Product: "demo",
		CreatedAt: domain.NewTime(h.Deps.Now()), Policy: domain.DefaultPolicy(),
	}))

	status, err := ops.GetStatus(ctx, h.Deps)
	require.NoError(t, err, "status must work on a fresh installation")
	assert.Nil(t, status.CurrentRelease, "no release installed must be null, not a zero-filled object")
	assert.Empty(t, status.Services)
	// `apply` refuses with nothing installed; `update <bundle>` is what does it.
	assert.Contains(t, status.Next, "morzer --product demo update <bundle>")
}

func TestBackupCreatesVerifiesAndPrunes(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	result, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{
		Reason: "manual", Verify: true, Prune: true,
	})
	require.NoError(t, err)
	assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

	backups, err := h.Deps.Backup.List(ctx)
	require.NoError(t, err)
	require.Len(t, backups, 1)

	assert.Equal(t, 1, h.Backup.Verified[backups[0].ID],
		"a backup that has never been read back is a hope, not a backup")
}

// TestAnInterruptedRestoreSaysWhatItLeftBehind.
//
// A restore stops the product before it writes anything, and an interruption
// deliberately skips compensation: the operator pressed ctrl-C, and a long
// automatic bring-up is not what "stop" means. What that leaves is a deployment
// that is down -- a fine outcome to have chosen and a terrible one to have to
// infer from silence.
func TestAnInterruptedRestoreSaysWhatItLeftBehind(t *testing.T) {
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	_, err = ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)

	// Ctrl-C exactly when the services have been taken down, which is the
	// window this is about.
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	h.Runtime.OnCall = func(method string) {
		if method == "Down" {
			cancel()
		}
	}

	result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
		Options:                 ops.Options{Force: true},
		ConfirmedInstallationID: inst.ID,
	})
	require.Error(t, err, "a cancelled restore reported success")
	require.Equal(t, domain.StatusInterrupted, result.Record.Status)

	hint := domain.AsError(err).Hint
	assert.Contains(t, hint, "stopped",
		"the refusal does not say the product is down, which is the state it left")
	assert.Contains(t, hint, "morzer apply",
		"...nor how to bring it back")
	assert.Contains(t, hint, "morzer restore --resume --force --confirm "+inst.ID,
		"...nor how to finish the restore")
}

func TestRestoreRequiresForceAndTypedConfirmation(t *testing.T) {
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	ctx := context.Background()

	// Restore re-applies the release and runs the smoke test, so the
	// deployment has to exist before it can be restored onto.
	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	_, err = ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)

	t.Run("refuses without force", func(t *testing.T) {
		_, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			ConfirmedInstallationID: inst.ID,
		})
		require.Error(t, err)
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	})

	t.Run("refuses without the typed installation id", func(t *testing.T) {
		_, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options: ops.Options{Force: true},
		})
		require.Error(t, err, "a destructive restore must not be confirmable by reflex")
		assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	})

	t.Run("refuses a wrong installation id", func(t *testing.T) {
		_, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options:                 ops.Options{Force: true},
			ConfirmedInstallationID: "inst_someone_elses",
		})
		require.Error(t, err)
	})

	t.Run("proceeds with both", func(t *testing.T) {
		result, err := ops.Restore(ctx, h.Deps, ops.RestoreOptions{
			Options:                 ops.Options{Force: true},
			ConfirmedInstallationID: inst.ID,
		})
		require.NoError(t, err)
		assert.Equal(t, domain.StatusSucceeded, result.Record.Status)

		// Writers were stopped before the restore and the release was
		// re-applied afterwards.
		assert.Contains(t, h.Runtime.Calls, "Down")
		assert.Contains(t, h.Runtime.Calls, "Up")
	})
}

func TestDoctorReportsRemediesForEveryProblem(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err, "doctor must never fail; it reports failures")

	require.NotEmpty(t, report.Results)

	for _, res := range report.Results {
		assert.NotEmpty(t, res.ID, "every check needs a stable id for monitoring")
		assert.NotEmpty(t, res.Category)
		assert.NotEmpty(t, res.Description)

		if res.Status != events.CheckOK {
			assert.NotEmpty(t, res.Remedy,
				"check %q reports a problem without saying what to do about it", res.ID)
		}
	}
}

func TestDoctorFlagsAnUnfinishedOperation(t *testing.T) {
	h := newHarness(t)
	h.install()
	ctx := context.Background()

	// An operation that needs a human must keep surfacing until cleared.
	require.NoError(t, h.Deps.State.AppendOperation(ctx, domain.OperationRecord{
		SchemaVersion: 1, ID: "op_stuck", Type: domain.OpTypeUpdate,
		Status: domain.StatusManualIntervention, StartedAt: domain.NewTime(h.Deps.Now()),
	}))

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)

	var found bool
	for _, res := range report.Results {
		if res.ID == "config.operations" {
			found = true
			assert.Equal(t, events.CheckFail, res.Status)
			assert.Contains(t, res.Message, "op_stuck")
			assert.Contains(t, res.Remedy, "clear-intervention")
		}
	}
	assert.True(t, found, "doctor must check for unfinished operations")

	// And clearing it must resolve the flag.
	_, err = ops.ClearIntervention(ctx, h.Deps, "op_stuck")
	require.NoError(t, err)

	unfinished, err := h.Deps.State.UnfinishedOperations(ctx)
	require.NoError(t, err)
	for _, rec := range unfinished {
		assert.NotEqual(t, "op_stuck", rec.ID, "the cleared operation must no longer need attention")
	}
}

func TestSecretsNeverReachTheJournal(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	ctx := context.Background()

	_, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)

	// Read the raw journal file rather than the parsed records: the
	// assertion is about what is on disk, because that is what an operator
	// or an attacker would read.
	journal, err := os.ReadFile(h.Paths.JournalFile())
	require.NoError(t, err)

	assert.NotContains(t, string(journal), "a-real-database-password",
		"redaction happens before writing, not at display time")
	assert.NotContains(t, string(journal), "a-real-session-key-value")
}
