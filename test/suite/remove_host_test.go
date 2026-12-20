package suite

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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

// noVolumes is a runtime with neither volume capability, as a native one has
// none: embedding the port hides the fake's.
type noVolumes struct{ ports.Runtime }

// Under a runtime with no named volumes a removal names none among what it
// keeps, and names the services' logs, which a purge takes with the data
// (RFC 0074 decision 141).
func TestARemovalUnderARuntimeWithNoVolumesListsTheLogsInstead(t *testing.T) {
	for _, purge := range []bool{false, true} {
		h, inst := removable(t)
		h.Deps.Runtime = noVolumes{h.Runtime}
		log := filepath.Join(h.Paths.LogsDir(), "app", "app.log")
		require.NoError(t, os.MkdirAll(filepath.Dir(log), 0o700))
		require.NoError(t, os.WriteFile(log, []byte("started\n"), 0o600))

		_, plan := removeIt(t, h, ops.RemoveOptions{
			ConfirmedInstallationID: inst.ID, Purge: purge, Options: ops.Options{DryRun: true},
		})
		_, report := removeIt(t, h, ops.RemoveOptions{ConfirmedInstallationID: inst.ID, Purge: purge})
		for name, r := range map[string]ops.RemoveReport{"plan": plan, "removal": report} {
			assert.False(t, r.VolumesKept, "purge=%v: the %s names named volumes the runtime has none of", purge, name)
			if purge {
				assert.NotContains(t, r.Kept, h.Paths.LogsDir(), "purge: the %s lists the logs", name)
			} else {
				assert.Contains(t, r.Kept, h.Paths.LogsDir(), "the %s does not list the logs it keeps", name)
			}
		}
		if purge {
			assert.NoFileExists(t, log)
		} else {
			assert.FileExists(t, log)
		}
	}
}
