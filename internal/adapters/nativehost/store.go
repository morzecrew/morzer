// Package nativehost is what the native runtimes, launchd on a Mac and scm on
// Windows, do alike on their host (RFC 0074 §5.1): find a service's program in
// the installation's stores, fetch and unpack the payloads it runs, read a
// service's log and a task's output, and probe a running service's checks.
package nativehost

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// ImagesDir holds an installation's payloads, and ProgramsDir the copies of its
// `release:` programs, both under OptDir and the manager's (§5.3; row 41).
func ImagesDir(p domain.Paths) string   { return filepath.Join(p.OptDir, "images") }
func ProgramsDir(p domain.Paths) string { return filepath.Join(p.OptDir, "programs") }

// Source opens where an image's payload is read from.
type Source func(ctx context.Context, spec domain.ImageSpec, releaseRoot string) (oras.ReadOnlyTarget, error)

// Store is one installation's payloads and program copies, for one platform.
type Store struct {
	Paths    domain.Paths
	Platform ocispec.Platform
	Source   Source
}

// Locate finds each program a service runs: an image's in the payload a pull
// left, never fetching, and a release file's as a copy under its digest, which
// program writes, or names without writing.
func (s Store) Locate(cfg ports.RuntimeConfig, program func(dir, src string) (nativepayload.Program, error)) nativeplan.Locate {
	store := nativepayload.New(ImagesDir(s.Paths))
	return func(prog nativeplan.Program) (nativeplan.Located, error) {
		if prog.Release != "" {
			c, err := program(ProgramsDir(s.Paths), filepath.Join(cfg.WorkingDir, prog.Release))
			if err != nil {
				return nativeplan.Located{}, err
			}
			return nativeplan.Located{Path: c.Path, Dir: c.Root, Digest: c.Digest}, nil
		}
		ref, ok := cfg.Images[prog.Image]
		if !ok {
			return nativeplan.Located{}, domain.ValidationError(nil,
				"a service runs a program of image %q, which the manifest does not declare", prog.Image)
		}
		payload, found, err := store.Lookup(prog.Image, ref, s.Platform)
		if err != nil {
			return nativeplan.Located{}, err
		}
		if !found {
			return nativeplan.Located{}, domain.RuntimeError(nil,
				"image %q has no payload for %s/%s on this host", prog.Image, s.Platform.OS, s.Platform.Architecture).
				WithHint("`morzer apply` pulls it, or loads it out of the bundle")
		}
		// Checked here, as a release file is where it is read: a definition
		// naming a program that is not there is loaded and never starts.
		at := filepath.Join(payload.Root, prog.Path)
		if info, err := os.Stat(at); err != nil || !s.runnable(info) {
			return nativeplan.Located{}, domain.ValidationError(err,
				"image %q holds no program it can run at %s", prog.Image, prog.Path).
				WithHint("program.path names a file inside the image, relative to its root")
		}
		return nativeplan.Located{Path: at, Dir: payload.Root, Digest: payload.Digest}, nil
	}
}

// runnable says a file is one the platform runs: one with an execute bit, or
// on Windows, which has none, an .exe (RFC 0074 row 97).
func (s Store) runnable(info os.FileInfo) bool {
	if !info.Mode().IsRegular() {
		return false
	}
	if s.Platform.OS == "windows" {
		return strings.EqualFold(filepath.Ext(info.Name()), ".exe")
	}
	return info.Mode()&0o111 != 0
}

// Pull unpacks the payload of each image a service of p runs and images
// names, from its registry, into the store (§5.3). One already there is not
// fetched again.
func (s Store) Pull(ctx context.Context, cfg ports.RuntimeConfig, p nativeplan.Plan, images []string) error {
	store := nativepayload.New(ImagesDir(s.Paths))
	for _, name := range Payloads(p) {
		ref, ok := cfg.Images[name]
		if !ok || !slices.Contains(images, ref) {
			continue
		}
		src, err := s.Source(ctx, domain.ImageSpec{Ref: ref}, cfg.WorkingDir)
		if err != nil {
			return err
		}
		if _, err := store.Pull(ctx, src, name, ref, s.Platform); err != nil {
			return err
		}
	}
	return nil
}

// Payloads is the images p's services run, sorted.
func Payloads(p nativeplan.Plan) []string {
	var out []string
	for _, svc := range p.Services {
		if svc.Program.Image != "" && !slices.Contains(out, svc.Program.Image) {
			out = append(out, svc.Program.Image)
		}
	}
	slices.Sort(out)
	return out
}

// Ingest unpacks, from rel's bundle layout, the payload of each image refs
// pins that a service file of runtime name names, into the store (U5). The
// service files are read whole, every profile's with the base's, as `release
// verify` reads them: an image another runtime alone runs is not this one's to
// unpack.
func (s Store) Ingest(ctx context.Context, rel domain.Release, name string, rules nativeplan.Rules, refs []string) error {
	decl, ok := rel.Manifest.DeclaredRuntimes()[name]
	if !ok {
		return nil
	}
	var files []string
	layers := [][]domain.RuntimeFile{decl.Files}
	for _, profile := range slices.Sorted(maps.Keys(decl.Profiles)) {
		layers = append(layers, decl.Profiles[profile])
	}
	for _, f := range slices.Concat(layers...) {
		if f.On(s.Platform.OS) && !slices.Contains(files, f.File) {
			files = append(files, f.File)
		}
	}
	read, err := nativeplan.ReadBundle(rel.Root, files, rules)
	if err != nil {
		return err
	}
	store := nativepayload.New(ImagesDir(s.Paths))
	for _, image := range read.Payloads {
		spec, ok := rel.Manifest.Images[image]
		if !ok || !slices.Contains(refs, spec.Ref) {
			continue
		}
		src, err := s.Source(ctx, spec, rel.Root)
		if err != nil {
			return err
		}
		if _, err := store.Pull(ctx, src, image, spec.Ref, s.Platform); err != nil {
			return err
		}
	}
	return nil
}
