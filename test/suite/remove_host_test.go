package suite

import (
	"context"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// hostReleasing is a runtime that made users and groups on the host, and
// records when it was asked for them back.
type hostReleasing struct {
	*fakes.Runtime
	released []string
	downed   bool
}

var _ ports.HostReleaser = (*hostReleasing)(nil)

func (h *hostReleasing) ReleaseHost(_ context.Context, product string) error {
	h.released = append(h.released, product)
	h.downed = slices.Contains(h.Calls, "Down")
	return nil
}

// A removal has the runtime take back what it made on the host once the
// services are down, and a plan of it takes nothing (RFC 0074 decision 19).
func TestARemovalTakesBackWhatTheRuntimeMadeOnTheHost(t *testing.T) {
	h, inst := removable(t)
	native := &hostReleasing{Runtime: h.Runtime}
	h.Deps.Runtime = native

	_, plan := removeIt(t, h, ops.RemoveOptions{ConfirmedInstallationID: inst.ID, Options: ops.Options{DryRun: true}})
	assert.True(t, plan.DryRun)
	assert.Empty(t, native.released, "a plan takes nothing back")

	res, _ := removeIt(t, h, ops.RemoveOptions{ConfirmedInstallationID: inst.ID})
	assert.Equal(t, []string{"demo"}, native.released)
	assert.True(t, native.downed, "the services were not down")
	assert.Contains(t, stepIDs(res.Record), "release-host")
}
