package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// guestOnEdge is a container of another project on a network the start would
// re-create: the daemon refuses to remove that network, after Compose may
// have re-created another (#474).
var guestOnEdge = []ports.NetworkAttachment{{Network: "demo_edge", Container: "guest"}}

// A change that would re-create a network another project's container is on
// is refused before any container is touched, naming the container and the
// network, and the files it rendered are put back.
func TestConfigSetRefusesANetworkAnotherProjectIsOn(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	before := len(h.Runtime.UpOptions)
	h.Runtime.Attachments = guestOnEdge

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "guest on demo_edge")
	assert.Contains(t, domain.AsError(err).Hint, "disconnect guest from demo_edge")

	assert.Len(t, h.Runtime.UpOptions, before, "a refused change started or re-created something")
	assert.NotContains(t, renderedApplication(t, h), "log_level: debug")
}

// One of the installation's own one-off runs on that network, a migration or
// a task, refuses the change too, and is to be waited for, not disconnected.
func TestConfigSetWaitsForAOneOffRunOnTheNetwork(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	h.Runtime.Attachments = []ports.NetworkAttachment{{Network: "demo_edge", Container: "demo-web-run-1a2b", OneOff: true}}

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.Error(t, err)
	assert.ErrorContains(t, err, "demo-web-run-1a2b on demo_edge")
	assert.NotContains(t, err.Error(), "another project")
	assert.Contains(t, domain.AsError(err).Hint, "wait for it to finish")
	assert.NotContains(t, domain.AsError(err).Hint, "disconnect demo-web-run-1a2b from")
}

// The undo of a failed re-create reconnects the services' containers to the
// networks they declare before it re-creates them with the old values, so a
// container the failure left disconnected can be disconnected again, and is
// replaced with its volumes rather than removed (#474).
func TestAFailedConfigSetReconnectsBeforePuttingTheContainersBack(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	before := len(h.Runtime.UpOptions)
	h.Runtime.Fail["Up"] = domain.RuntimeError(nil, "injected: the network change failed half-way")
	h.Runtime.OnCall = func(method string) {
		if method == "Up" {
			delete(h.Runtime.Fail, "Up")
		}
	}

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.Error(t, err)

	ups := h.Runtime.UpOptions[before:]
	require.NotEmpty(t, ups)
	undo := ups[len(ups)-1]
	assert.True(t, undo.Reconnect, "the undo re-created over a container the failure left disconnected")
	assert.True(t, undo.ForceRecreate)
	assert.Equal(t, []string{"app"}, undo.Services)
}

// A change that starts from a converged project has nothing to reconnect.
func TestConfigSetReconnectsNothingGoingForward(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	before := len(h.Runtime.UpOptions)

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.NoError(t, err)
	require.Len(t, h.Runtime.UpOptions, before+1)
	assert.False(t, h.Runtime.UpOptions[before].Reconnect)
}

func TestApplyRefusesANetworkAnotherProjectIsOn(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	before := len(h.Runtime.UpOptions)
	h.Runtime.Attachments = guestOnEdge

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.ErrorContains(t, err, "guest on demo_edge")
	assert.Len(t, h.Runtime.UpOptions, before, "a refused apply started something")
}

func TestUpdateRefusesANetworkAnotherProjectIsOn(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	src := stageUpgradeSource(t, h)
	h.Runtime.Attachments = guestOnEdge

	_, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: src})
	require.Error(t, err)
	assert.ErrorContains(t, err, "guest on demo_edge")

	current, err := h.Deps.State.CurrentRelease(context.Background())
	require.NoError(t, err)
	assert.Equal(t, "1.2.0", current.Version.String(), "a refused update left the new release current")
}

// A runtime that cannot tell which networks a start re-creates leaves the
// start unchecked rather than refusing every change: the up that follows
// meets the same refusal from the daemon it would have reported.
func TestAStartGoesAheadWhenTheNetworksCannotBeChecked(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	h.Runtime.Fail["NetworkAttachments"] = domain.RuntimeError(nil, "injected: no dry run")

	_, err := ops.ConfigSet(context.Background(), h.Deps, ops.ConfigSetOptions{
		Set: map[string]string{"log_level": "debug"},
	})
	require.NoError(t, err)
}

// The check is a snapshot, and a container that attaches after it still fails
// the start half-way. What holds is that the undo gets past what that leaves:
// update brings the previous release back up reconnecting, as config set's
// undo does (#474).
func TestAFailedUpdateReconnectsWhenItBringsThePreviousReleaseBack(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.setHookEnv()
	applyBaseline(t, h)
	ups := len(h.Runtime.UpOptions)

	h.Health.FailingWaits = 1
	result, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: stageRecoverableUpgradeSource(t, h)})
	require.Error(t, err)
	require.Equal(t, domain.StatusCompensated, result.Record.Status, "%v", err)

	require.Len(t, h.Runtime.UpOptions, ups+2, "1.3.0 was brought up and 1.2.0 was not brought back")
	assert.False(t, h.Runtime.UpOptions[ups].Reconnect, "the forward start reconnected")
	assert.True(t, h.Runtime.UpOptions[ups+1].Reconnect, "the undo brought 1.2.0 back without reconnecting")
}
