package launchd

import (
	"context"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

var _ ports.ImageIngester = (*Runtime)(nil)

// Pull unpacks the payload of each image a service of the selection runs and
// images names, from its registry, into the installation's store (§5.3). One
// already there is not fetched again.
func (r *Runtime) Pull(ctx context.Context, cfg ports.RuntimeConfig, images []string) error {
	p, err := r.plan(cfg)
	if err != nil {
		return err
	}
	return r.store(cfg).Pull(ctx, cfg, p, images)
}

// IngestImages unpacks, from the bundle's layout, the payload of each image
// refs pins that a launchd service file of the release names, into the store
// of the installation the adapter was built for (U5). The release is the
// layout's parent, and its service files are read whole, every profile's
// with the base's, as `release verify` reads them: an image only Compose runs
// is not launchd's to unpack.
func (r *Runtime) IngestImages(ctx context.Context, layoutDir string, refs []string) error {
	rel, err := release.Load(filepath.Dir(layoutDir))
	if err != nil {
		return err
	}
	return r.ingest(ctx, rel, refs)
}

func (r *Runtime) ingest(ctx context.Context, rel domain.Release, refs []string) error {
	return r.store(ports.RuntimeConfig{Product: r.paths.Product}).Ingest(ctx, rel, Name, rules, refs)
}
