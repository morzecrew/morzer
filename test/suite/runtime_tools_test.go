package suite

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// #697: a release pins the docker its Compose installations were tested with,
// a docker this harness's 29.7.2 does not meet, and declares a second runtime
// that never runs docker and, standing in for launchd, keeps no data. Where the pin is written decides which
// installations are held to it (.telltale/logs/issue-697.md).

// pinningDocker writes the pin release-wide, or under the compose runtime, and
// installs the release on runtime.
func pinningDocker(t *testing.T, underCompose bool, runtime string) *harness {
	t.Helper()
	h := newHarness(t)
	patchManifest(t, h.Release.Root, `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.RuntimeToolsMinManagerVersion+`"`)
	patchManifest(t, h.Release.Root, "runtimes:\n", "runtimes:\n  quadlet:\n    files: [compose/compose.yaml]\n"+
		"    profiles: {embedded: [compose/compose.embedded.yaml]}\n    backup: {data: none}\n")
	if underCompose {
		patchManifest(t, h.Release.Root, "  compose:\n",
			"  compose:\n    requirements:\n      tools: {docker: \">=99.0.0\"}\n")
	} else {
		patchManifest(t, h.Release.Root, `    docker: ">=24"`, `    docker: ">=99.0.0"`)
	}
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()

	quadlet := runtimeNamingTools{h.Runtime, "quadlet", nil}
	h.Deps.Runtimes = []ports.Runtime{h.Runtime, quadlet}
	if runtime == "quadlet" {
		h.Deps.Runtime = quadlet
		inst := installation(t, h)
		inst.Runtime = "quadlet"
		require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	}
	return h
}

// pinChecks are the doctor results that hold docker to the release's pin.
func pinChecks(t *testing.T, h *harness) []events.CheckResult {
	t.Helper()
	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	var pins []events.CheckResult
	for _, r := range report.Results {
		if strings.Contains(r.Description, ">=99.0.0") {
			pins = append(pins, r)
		}
	}
	return pins
}

func TestAToolPinnedForOneRuntimeIsCheckedOnThatRuntimeAlone(t *testing.T) {
	// Release-wide, the pin holds every installation, as before.
	for _, runtime := range []string{"compose", "quadlet"} {
		pins := pinChecks(t, pinningDocker(t, false, runtime))
		require.Len(t, pins, 1, "a %s installation was not held to the release-wide pin", runtime)
		assert.Equal(t, events.CheckFail, pins[0].Status)
	}

	// Under compose, a Compose installation is held to it.
	h := pinningDocker(t, true, "compose")
	pins := pinChecks(t, h)
	require.Len(t, pins, 1, "the compose runtime's pin was not checked on a Compose installation")
	assert.Equal(t, events.CheckFail, pins[0].Status)
	h.setHookEnv()
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.ErrorContains(t, err, "preflight", "apply on a Compose installation passed the compose runtime's pin")

	// And the other runtime's installation is not, so it applies.
	h = pinningDocker(t, true, "quadlet")
	assert.Empty(t, pinChecks(t, h), "an installation on another runtime was held to compose's pin")
	h.setHookEnv()
	_, err = ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err, "preflight refused a tool the installation's runtime does not use")
}
