package launchd

import (
	"context"
	"maps"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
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
	store := nativepayload.New(imagesDir(r.installation(cfg)))
	for _, name := range payloads(p) {
		ref, ok := cfg.Images[name]
		if !ok || !slices.Contains(images, ref) {
			continue
		}
		src, err := r.source(ctx, domain.ImageSpec{Ref: ref}, cfg.WorkingDir)
		if err != nil {
			return err
		}
		if _, err := store.Pull(ctx, src, name, ref, r.platform); err != nil {
			return err
		}
	}
	return nil
}

// payloads is the images the plan's services run, sorted.
func payloads(p nativeplan.Plan) []string {
	var out []string
	for _, s := range p.Services {
		if s.Program.Image != "" && !slices.Contains(out, s.Program.Image) {
			out = append(out, s.Program.Image)
		}
	}
	slices.Sort(out)
	return out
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
	decl, ok := rel.Manifest.DeclaredRuntimes()[Name]
	if !ok {
		return nil
	}
	var files []string
	layers := [][]domain.RuntimeFile{decl.Files}
	for _, profile := range slices.Sorted(maps.Keys(decl.Profiles)) {
		layers = append(layers, decl.Profiles[profile])
	}
	for _, f := range slices.Concat(layers...) {
		if f.On(r.platform.OS) && !slices.Contains(files, f.File) {
			files = append(files, f.File)
		}
	}
	read, err := nativeplan.ReadBundle(rel.Root, files, rules)
	if err != nil {
		return err
	}
	store := nativepayload.New(imagesDir(r.paths))
	for _, name := range read.Payloads {
		spec, ok := rel.Manifest.Images[name]
		if !ok || !slices.Contains(refs, spec.Ref) {
			continue
		}
		src, err := r.source(ctx, spec, rel.Root)
		if err != nil {
			return err
		}
		if _, err := store.Pull(ctx, src, name, spec.Ref, r.platform); err != nil {
			return err
		}
	}
	return nil
}
