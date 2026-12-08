package ops

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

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
