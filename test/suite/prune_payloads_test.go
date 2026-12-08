package suite

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// collecting is a native runtime: it removes no image name from a shared
// store, and collects what the releases that stay do not name (RFC 0074
// decision 35).
type collecting struct {
	ports.Runtime
	kept  [][]string
	fails error
}

func (c *collecting) CollectPayloads(_ context.Context, kept []domain.Release) error {
	var versions []string
	for _, rel := range kept {
		versions = append(versions, rel.Version().String())
	}
	slices.Sort(versions)
	c.kept = append(c.kept, versions)
	return c.fails
}

// A prune under a native runtime removes the directories, then has the
// runtime collect with every release that stays, the current one included.
func TestAPruneHasANativeRuntimeCollectWhatNoKeptReleaseNames(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.pruneable(t)
	c := &collecting{Runtime: h.Runtime}
	h.Deps.Runtime = c

	res, err := ops.PruneReleases(context.Background(), h.Deps, 1, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"1.3.0"}, res.Removed)
	assert.NoDirExists(t, filepath.Join(h.Paths.ReleasesDir(), "1.3.0"))
	assert.Equal(t, [][]string{{"1.2.0", "1.4.0"}}, c.kept)
	assert.Empty(t, res.Images.Skipped)
	assert.Empty(t, h.Runtime.RemovedImages, "no name is removed from a shared store")

	res, err = ops.PruneReleases(context.Background(), h.Deps, 1, false)
	require.NoError(t, err)
	assert.Empty(t, res.Removed)
	assert.Len(t, c.kept, 2, "a prune that removes no release still collects, so one that failed is retried")
}

// A dry run collects nothing, a release that stays and will not load
// withholds the collection, and a collection that fails is reported while
// the prune, whose operation was the directories, succeeds.
func TestANativeCollectionIsWithheldOrReported(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.pruneable(t)
	c := &collecting{Runtime: h.Runtime}
	h.Deps.Runtime = c

	res, err := ops.PruneReleases(context.Background(), h.Deps, 1, true)
	require.NoError(t, err)
	assert.Equal(t, []string{"1.3.0"}, res.Removed)
	assert.Empty(t, c.kept)

	c.fails = domain.RuntimeError(errors.New("disk"), "cannot remove a payload")
	res, err = ops.PruneReleases(context.Background(), h.Deps, 1, false)
	require.NoError(t, err)
	assert.Equal(t, "cannot remove a payload", res.Images.Skipped)

	// A fetch in progress: its manifest is not there yet.
	storeRelease(t, h.Paths.ReleasesDir(), "1.5.0", pulled(appRepo, 5), pulled(dbRepo, 5))
	staging := filepath.Join(h.Paths.ReleasesDir(), ".staging-123")
	require.NoError(t, os.MkdirAll(staging, 0o755))
	c.kept, c.fails = nil, nil
	res, err = ops.PruneReleases(context.Background(), h.Deps, 1, false)
	require.NoError(t, err)
	assert.Equal(t, []string{"1.4.0"}, res.Removed)
	assert.Contains(t, res.Images.Skipped, staging, "the report names what to remove")
	assert.Empty(t, c.kept, "a release nobody can read may name a payload")
}
