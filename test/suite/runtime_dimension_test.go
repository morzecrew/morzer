package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The runtime an installation is fixed to, at the two places RFC 0023 P2 left
// it unasserted: the second creation path, and the command an operator runs to
// find out whether this machine works.
//
// Both are the same shape of failure. The runtime does not transition
// (decision 3), so a machine that records the wrong one, or records none, is
// not a setting anybody can correct -- it is a rebuild.

func TestAnImportCarriesTheRecordedRuntime(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()

	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	originInst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	require.NotEmpty(t, originInst.Runtime,
		"init must record the runtime, or there is nothing here for import to carry")

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)

	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	// Asserted on the document as well as on the rebuilt machine. An
	// export that dropped the field would still import perfectly cleanly,
	// because empty is a legal value that means "created before schema 9".
	assert.Equal(t, originInst.Runtime, export.Installation.Runtime,
		"the export document must carry the runtime; it is the only copy that leaves the machine")

	rebuilt := newMachine(t, t.TempDir())
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath:   exportPath,
		Export:       export,
		IdentityFile: recoveryPath,
	})
	require.NoError(t, err)

	rebuiltInst, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	// The raw field, deliberately not RuntimeName(): the accessor reads
	// empty as the legacy runtime, so it would answer "compose" for an
	// import that had dropped the value entirely -- which is the failure
	// this test exists to catch.
	assert.Equal(t, originInst.Runtime, rebuiltInst.Runtime,
		"the rebuilt machine must be fixed to the runtime the lost one was")
}

func TestAnImportRefusesARuntimeThisManagerCannotDrive(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)

	_, err := ops.Import(ctx, h.Deps, ops.ImportOptions{
		SourcePath: "irrelevant",
		Export:     exportOfAnInstallationOn("quadlet"),
		// Never reached: the refusal is about this manager rather than
		// about the export, so it arrives before the recovery key is
		// even looked at.
		IdentityFile: "/nonexistent",
	})
	require.Error(t, err)

	// Both names, because "unsupported runtime" sends an operator looking
	// for the wrong manager. What they need to know is which one this
	// binary is, and which one their export needs.
	assert.Contains(t, err.Error(), "quadlet")
	assert.Contains(t, err.Error(), "compose")
	assert.Contains(t, domain.AsError(err).Hint, "restore",
		"a refusal with no way forward is where a recovery stops")

	// The same exit code an export from a newer manager already produces on
	// this path. Both are "this document was written for a manager you do
	// not have", and a script that handles one should not have to learn a
	// second number for the other.
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err))

	// Refused with nothing created, like every other refusal about what
	// this machine can be. A half-built machine is the worst outcome
	// available during a rebuild.
	assert.NoFileExists(t, h.Paths.InstallationFile())
	assert.NoFileExists(t, h.Paths.SecretsFile())
}

// A dry run refuses too. It plans an import that could never work otherwise,
// and an operator reading "would import installation ..." has been told the
// opposite of what the real run will say.
func TestAnImportDryRunRefusesTheSameRuntime(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)

	_, err := ops.Import(ctx, h.Deps, ops.ImportOptions{
		SourcePath:   "irrelevant",
		Export:       exportOfAnInstallationOn("quadlet"),
		IdentityFile: "/nonexistent",
		Options:      ops.Options{DryRun: true},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "quadlet")
}

// exportOfAnInstallationOn builds the smallest export that reaches the runtime
// refusal: valid enough to pass document validation, and nothing more.
func exportOfAnInstallationOn(runtime string) domain.InstallationExport {
	return domain.InstallationExport{
		APIVersion: domain.APIVersionV1Alpha1,
		Kind:       domain.KindInstallationExport,
		Installation: domain.Installation{
			SchemaVersion: domain.InstallationSchemaVersion,
			ID:            "inst_01FROMANOTHERMACHINE",
			Product:       "demo",
			Runtime:       runtime,
		},
		Secrets: domain.ExportedSecrets{
			State: "sops: {}",
			Recipients: []domain.ExportedRecipient{
				{PublicKey: "age1recovery", Kind: domain.RecipientKindRecovery},
			},
		},
	}
}

func TestDoctorNamesTheRuntimeAnInstallationIsFixedTo(t *testing.T) {
	h := newHarness(t)
	h.install()

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	declared := findResult(t, report, "runtime.declared")
	assert.Equal(t, "ok", declared.Status)
	assert.Contains(t, declared.Message, "compose",
		"an operator comparing two machines needs the name, not a tick")
}

func TestDoctorRefusesAnInstallationThisManagerCannotDrive(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst := h.install()

	// The state of a machine whose export was imported by the wrong
	// manager, or whose installation file was hand-edited. Nothing else
	// changes: the release is fine, the secrets are fine, and every other
	// check passes.
	inst.Runtime = "quadlet"
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)

	declared := findResult(t, report, "runtime.declared")
	assert.Equal(t, "fail", declared.Status)
	assert.Contains(t, declared.Message, "quadlet")
	assert.Contains(t, declared.Message, "compose")
	// The remedy is the whole point of reporting it here rather than
	// letting `apply` fail: there is no fix on this machine, and saying so
	// is what stops somebody editing the field back and losing a volume.
	assert.Contains(t, declared.Remedy, "does not transition")
}

// With no installation, `doctor` still says what `init` will need -- and which
// tools those are is the adapter's answer, not this layer's. RFC 0023 §2.2
// listed the hard-coded one as a leak no checker can see.
func TestDoctorAsksTheRuntimeWhichToolsInitWillNeed(t *testing.T) {
	h := newHarness(t)

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	ids := make(map[string]bool, len(report.Results))
	for _, r := range report.Results {
		ids[r.ID] = true
	}
	// Without this the loop below passes by never running, which is the
	// shape of a test that asserts a runtime advertising nothing is
	// checked for nothing.
	require.NotEmpty(t, h.Runtime.RequiredTools())
	for _, want := range h.Runtime.RequiredTools() {
		assert.True(t, ids["tools."+want],
			"the runtime asked for %q and doctor did not check it", want)
	}
	assert.True(t, ids["tools.sops"],
		"the secret provider is not the runtime and is still checked by name")
}

// An adapter that is not a separate binary -- one built in, or reached over a
// socket -- has no tool to name. The capability is optional so that it can say
// so, and `doctor` then checks nothing rather than checking a guess.
func TestARuntimeThatNamesNoToolsIsNotGuessedAt(t *testing.T) {
	h := newHarness(t)
	// Embedding the interface rather than the fake: only the interface's
	// own methods are promoted, so this value genuinely does not implement
	// the capability. Wrapping the concrete type would have promoted
	// RequiredTools and tested nothing.
	h.Deps.Runtime = runtimeWithoutTools{h.Runtime}

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	for _, r := range report.Results {
		assert.NotContains(t, r.ID, "tools.docker",
			"a runtime that named no tools must not have one assumed for it")
	}
}

type runtimeWithoutTools struct{ ports.Runtime }

// A runtime standing in for one of several, with its own name and tools.
type runtimeNamingTools struct {
	ports.Runtime
	name  string
	tools []string
}

func (r runtimeNamingTools) Name() string            { return r.name }
func (r runtimeNamingTools) RequiredTools() []string { return r.tools }

// With several runtimes wired, the next installation may use any of them, so a
// host missing one runtime's tools is not unfit: each runtime's tools are
// warnings, and what fails is no runtime having all of its own
// (.telltale/logs/quadlet-adapter.md, "The wiring").
func TestDoctorWithSeveralRuntimesNeedsOneOfThemReady(t *testing.T) {
	h := newHarness(t)
	ready := runtimeNamingTools{h.Runtime, "first", nil}
	missing := runtimeNamingTools{h.Runtime, "second", []string{"no-such-tool"}}
	results := func() map[string]events.CheckResult {
		report, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		out := map[string]events.CheckResult{}
		for _, r := range report.Results {
			out[r.ID] = r
		}
		return out
	}

	h.Deps.Runtime, h.Deps.Runtimes = ready, []ports.Runtime{ready, missing}
	got := results()
	assert.Equal(t, events.CheckWarn, got["tools.no-such-tool"].Status,
		"a runtime the next installation need not use is not a reason to fail")
	assert.Contains(t, got["tools.no-such-tool"].Description, "second runtime")
	assert.Equal(t, events.CheckOK, got["runtime.tools"].Status)
	assert.Equal(t, "first", got["runtime.tools"].Message)

	alsoMissing := runtimeNamingTools{h.Runtime, "first", []string{"no-such-tool"}}
	h.Deps.Runtime, h.Deps.Runtimes = alsoMissing, []ports.Runtime{alsoMissing, missing}
	got = results()
	assert.Equal(t, events.CheckFail, got["runtime.tools"].Status, "with no runtime ready there is nothing to init with")
	assert.Contains(t, got["runtime.tools"].Message, "first, second")
}

// The adapter names tools; the registry probes them. Nothing else asserts that
// the two vocabularies are the same one, and a name the catalogue has no probe
// for does not fail quietly -- it produces an internal error wearing a doctor
// check, telling an operator their machine is unfit over a typo in this repo.
//
// The real adapter and the real registry, because a fake of either would be
// asserting the agreement it was written from. Whether the tools are actually
// installed here is beside the point and deliberately not asserted: this
// machine may have neither.
func TestEveryToolTheRuntimeAsksForHasAProbe(t *testing.T) {
	ctx := context.Background()
	registry := tools.NewRegistry(infraexec.New())

	for _, runtime := range []ports.ToolRequirer{compose.New(infraexec.New()), quadlet.New(infraexec.New())} {
		names := runtime.RequiredTools()
		require.NotEmpty(t, names)

		for _, name := range names {
			_, err := registry.Lookup(ctx, name)
			if err != nil {
				assert.NotContains(t, err.Error(), "no version probe is defined",
					"the runtime asks for %q and the tool catalogue has never heard of it", name)
			}
		}
	}
}

// G5, which retired decision 12. A release declaring two runtimes installs
// with the one the operator names, and never with one picked for them; a
// runtime this host has no adapter for is refused before anything is written.
func TestInitInstallsWithTheRuntimeNamedOfTwoDeclared(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	src := filepath.Join(t.TempDir(), "bundle-1.2.0")
	copyBundle(t, testBundlePath(t), src)
	retargetManifest(t, src, h.Root)
	manifest := filepath.Join(src, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, []byte(strings.Replace(string(raw),
		"runtimes:\n", "runtimes:\n  quadlet:\n    files: [compose/compose.yaml]\n", 1)), 0o644))
	initWith := func(runtime string, dryRun bool) error {
		opts := ops.InitOptions{Product: "demo", NoRecoveryKey: true, ReleasePath: src, Runtime: runtime}
		opts.DryRun = dryRun
		_, err := ops.Init(ctx, h.Deps, opts)
		return err
	}
	noInstallation := func(msg string) {
		exists, err := h.Deps.State.InstallationExists(ctx)
		require.NoError(t, err)
		assert.False(t, exists, msg)
	}

	assert.ErrorContains(t, initWith("", true), "choose one with --runtime", "the plan refuses as the operation does")
	assert.ErrorContains(t, initWith("", false), "choose one with --runtime")
	noInstallation("a refused choice writes nothing")

	assert.ErrorContains(t, initWith("quadlet", true), "cannot drive the quadlet runtime on this host")
	assert.ErrorContains(t, initWith("quadlet", false), "cannot drive the quadlet runtime on this host")
	noInstallation("a runtime with no adapter here writes nothing")

	second := fakes.NewRuntime()
	second.RuntimeName = "quadlet"
	h.Deps.Runtimes = []ports.Runtime{h.Runtime, second}
	require.NoError(t, initWith("quadlet", false))
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, "quadlet", inst.RuntimeName())
	assert.Same(t, second, h.Deps.Runtime, "the operation goes on with the adapter it chose")
}

// --runtime names one of the runtimes a release declares, so without a release
// it is refused, by the plan as by the operation, before init writes anything.
func TestARuntimeNamedWithoutAReleaseIsRefusedUpFront(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	for _, dryRun := range []bool{true, false} {
		opts := ops.InitOptions{Product: "demo", NoRecoveryKey: true, Runtime: "compose"}
		opts.DryRun = dryRun
		_, err := ops.Init(ctx, h.Deps, opts)
		assert.ErrorContains(t, err, "--runtime needs a release", "dry run: %v", dryRun)
	}
	exists, err := h.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "a refused init wrote the installation")
}

// An import refuses an id no manager mints and the rest of the manager cannot
// place (#596): it reaches a key, a path and every single-line rendering of
// the installation. Refused with nothing created, as the runtime is.
func TestAnImportRefusesAnUnusableInstallationID(t *testing.T) {
	for name, id := range map[string]string{
		"a NUL": "inst_01\x00X", "a newline": "inst_01\nX", "a slash": "inst/01X",
		"a space": "inst 01X", "a leading dot": ".inst_01X",
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			export := exportOfAnInstallationOn("compose")
			export.Installation.ID = id
			_, err := ops.Import(context.Background(), h.Deps, ops.ImportOptions{
				SourcePath: "irrelevant", Export: export, IdentityFile: "/nonexistent",
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), "is not an installation id")
			assert.NoFileExists(t, h.Paths.InstallationFile())
			assert.NoFileExists(t, h.Paths.SecretsFile())
		})
	}
}

// An installation imported with such an id before imports refused it still
// loads, and doctor says what it cannot do (#596).
func TestDoctorNamesAnUnusableInstallationID(t *testing.T) {
	h := newHarness(t)
	inst := h.install()
	inst.ID = "inst 01 imported"
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	got := findResult(t, report, "config.installation")
	assert.Equal(t, "warn", got.Status, "%s", got.Message)
	assert.Contains(t, got.Message, "is not an installation id")
}
