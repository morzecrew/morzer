package ops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// With backup.data: none, a bind or anonymous mount is not news: the vendor
// has said nothing there is worth keeping. A named volume is, since it is
// captured whatever the release says (RFC 0063 decisions 4 and 9).
func TestVolumeCoverageOfAReleaseThatKeepsNoData(t *testing.T) {
	rt := fakes.NewRuntime()
	d := &Deps{Runtime: rt, Paths: domain.PathsUnder(t.TempDir(), "demo")}
	inst := domain.Installation{ID: "inst_01", Product: "demo"}
	rel := domain.Release{Root: t.TempDir(), Manifest: domain.Manifest{
		Metadata: domain.Metadata{Name: "demo", Version: domain.MustParseVersion("1.0.0")},
		Runtimes: domain.Runtimes{"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}}},
		Backup:   domain.BackupSpec{Data: domain.BackupDataNone},
	}}
	run := func() events.CheckResult { return d.checkVolumeCoverage(inst, rel).Run(context.Background()) }

	rt.Storage = ports.ProjectStorage{
		Binds:     []ports.BindMount{{Source: "/srv/conf", Services: []string{"app"}}},
		Anonymous: []ports.AnonymousVolume{{Service: "app", Target: "/tmp"}},
	}
	got := run()
	assert.Equal(t, events.CheckOK, got.Status, got.Message)
	assert.Contains(t, got.Message, "keeps no data")

	rt.Storage.Volumes = []ports.NamedVolume{{Name: "cache", Services: []string{"app"}}}
	got = run()
	assert.Equal(t, events.CheckWarn, got.Status)
	assert.Contains(t, got.Message, "backup.data: none")
	assert.Contains(t, got.Message, "cache")
}

// A bind mount of morzer's own -- a file the release renders, the release
// store, the rendered secrets -- is put back by an apply or a restore, so it is
// no copy the operator owes and is left out of the warning (#709). Every other
// source still warns, however it is spelled or linked.
func TestVolumeCoverageLeavesOutMorzersOwnBindMounts(t *testing.T) {
	rt := fakes.NewRuntime()
	paths := domain.PathsUnder(t.TempDir(), "demo")
	d := &Deps{Runtime: rt, Paths: paths}
	inst := domain.Installation{ID: "inst_01", Product: "demo"}
	rendered := filepath.Join(paths.EtcDir, "a.json")
	rel := domain.Release{Root: t.TempDir(), Manifest: domain.Manifest{
		Metadata:      domain.Metadata{Name: "demo", Version: domain.MustParseVersion("1.0.0")},
		Runtimes:      domain.Runtimes{"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}}},
		Configuration: []domain.ConfigurationFile{{Template: "a.json.tmpl", Target: "/etc/demo/a.json"}},
	}}
	run := func() events.CheckResult { return d.checkVolumeCoverage(inst, rel).Run(context.Background()) }
	bind := func(sources ...string) {
		rt.Storage = ports.ProjectStorage{}
		for _, s := range sources {
			rt.Storage.Binds = append(rt.Storage.Binds, ports.BindMount{Source: s, Services: []string{"app"}})
		}
	}
	own := []string{
		rendered,
		filepath.Join(paths.ReleaseDir("1.0.0"), "tasks"),
		filepath.Join(paths.SecretsRenderDir(), "db_password"),
	}

	bind(own...)
	got := run()
	assert.Equal(t, events.CheckOK, got.Status, got.Message)
	assert.Contains(t, got.Message, "3 bind mount(s)")

	// A link inside the release store that leads out of it is judged where
	// it leads.
	outside := t.TempDir()
	require.NoError(t, os.MkdirAll(paths.ReleaseDir("1.0.0"), 0o755))
	require.NoError(t, os.Symlink(outside, filepath.Join(paths.ReleaseDir("1.0.0"), "data")))
	for _, theirs := range []string{
		"/srv/site",
		rendered + "x",
		paths.ReleasesDir() + "-old/tasks",
		filepath.Join(paths.ReleasesDir(), "..", "..", "srv"),
		filepath.Join(paths.ReleaseDir("1.0.0"), "data"),
	} {
		bind(append([]string{theirs}, own...)...)
		got = run()
		assert.Equal(t, events.CheckWarn, got.Status, theirs)
		assert.Contains(t, got.Message, "are bind mounts and are never captured", theirs)
		for _, o := range own {
			assert.NotContains(t, got.Message, o+",", theirs)
			assert.NotContains(t, got.Message, o+" are", theirs)
		}
	}
}
