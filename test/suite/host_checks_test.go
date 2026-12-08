package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// hostChecking is a runtime that drives the host itself, with one check that
// fails and one that only warns.
type hostChecking struct {
	ports.Runtime
	stopped []bool
}

func (h *hostChecking) HostChecks(cfg ports.RuntimeConfig, stopped bool) []ports.HostCheck {
	h.stopped = append(h.stopped, stopped)
	return []ports.HostCheck{
		{ID: "native.identities", Description: "users exist", Run: func(context.Context) (string, []string, string) {
			return "", []string{"service app: no user _app", "service db: no user _db"}, "create them"
		}},
		{ID: "native.held", Description: "nothing held", WarnOnly: true, Run: func(context.Context) (string, []string, string) {
			return "", []string{"service app is disabled"}, "enable it"
		}},
		{ID: "native.programs", Description: "programs here", Run: func(context.Context) (string, []string, string) {
			return cfg.Product + "'s programs are here", nil, ""
		}},
	}
}

// Doctor adds a runtime's own checks under the runtime category, a failure
// failing and a warn-only one warning, and tells it whether the installation
// is stopped (RFC 0074 decision 26).
func TestDoctorAddsTheRuntimesOwnChecks(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	native := &hostChecking{Runtime: h.Runtime}
	h.Deps.Runtime = native

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.Equal(t, checkResult{Status: "fail", Message: "service app: no user _app; service db: no user _db",
		Remedy: "create them"}, findCheck(t, report, "native.identities"))
	assert.Equal(t, checkResult{Status: "warn", Message: "service app is disabled", Remedy: "enable it"},
		findCheck(t, report, "native.held"))
	assert.Equal(t, "ok", findCheck(t, report, "native.programs").Status)
	assert.Equal(t, "demo's programs are here", findCheck(t, report, "native.programs").Message)
	assert.Equal(t, []bool{false}, native.stopped)

	_, err = ops.Stop(context.Background(), h.Deps, ops.StopOptions{})
	require.NoError(t, err)
	_, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.Equal(t, []bool{false, true}, native.stopped)
}
