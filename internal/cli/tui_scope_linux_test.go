package cli

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// A summary that finds another installation under the name connects to it, as a
// status does: a log read next is asked of the runtime it runs on, not of the one
// before's. No docker is on the PATH, so a read asked of compose says so, and one asked
// of quadlet, which finds no unit here, has no lines.
func TestALogIsReadFromTheInstallationASummaryFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir()) // quadlet's units are under it
	app := &App{Deps: &ops.Deps{}}
	app.Flags.root, app.Flags.product = t.TempDir(), "demo"
	logger, redactor := logging.New(logging.Options{})
	require.NoError(t, app.wire(t.Context(), events.NewBus(), redactor, logger))
	paths := domain.PathsUnder(app.Flags.root, "demo")
	store := state.New(paths)
	initialised := func(runtime, bundle string) {
		rel, err := release.Load(filepath.Join("..", "..", "testdata", bundle))
		require.NoError(t, err)
		require.NoError(t, store.SaveInstallation(t.Context(), domain.Installation{Product: "demo", ID: "inst_" + runtime, Runtime: runtime}))
		require.NoError(t, store.SetCurrentRelease(t.Context(), domain.ReleaseRecord{
			SchemaVersion: domain.InstallationSchemaVersion, Name: rel.Name(), Version: rel.Version(), Digest: rel.Digest, Root: rel.Root}))
	}
	reads := newConsoleScopes(app).reads()

	initialised("compose", "bundle")
	_, err := reads.Logs(t.Context(), "demo", "")
	require.ErrorContains(t, err, "docker")
	initialised("quadlet", "bundle-quadlet")
	s, err := reads.Summary(t.Context(), "demo")
	require.NoError(t, err)
	assert.Equal(t, "inst_quadlet", s.InstallationID)
	_, err = reads.Logs(t.Context(), "demo", "")
	assert.NoError(t, err)
}
