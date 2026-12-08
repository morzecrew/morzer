package launchd

import (
	"path/filepath"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// imagesDir holds an installation's payloads, and programsDir the copies of
// its `release:` programs, both under OptDir and root's (§5.3; row 41).
func imagesDir(p domain.Paths) string   { return filepath.Join(p.OptDir, "images") }
func programsDir(p domain.Paths) string { return filepath.Join(p.OptDir, "programs") }

// locate finds each program a service runs: an image's in the payload a pull
// left, never fetching, and a release file's as a copy under its digest,
// which it writes when there is none.
func (r *Runtime) locate(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.locator(cfg, nativepayload.CopyProgram)
}

// lookup is locate writing nothing: a release file's copy is where it would
// be, there or not.
func (r *Runtime) lookup(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.locator(cfg, nativepayload.ProgramAt)
}

func (r *Runtime) locator(cfg ports.RuntimeConfig, program func(dir, src string) (nativepayload.Program, error)) nativeplan.Locate {
	p := r.installation(cfg)
	store := nativepayload.New(imagesDir(p))
	return func(prog nativeplan.Program) (nativeplan.Located, error) {
		if prog.Release != "" {
			c, err := program(programsDir(p), filepath.Join(cfg.WorkingDir, prog.Release))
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
		payload, found, err := store.Lookup(prog.Image, ref, r.platform)
		if err != nil {
			return nativeplan.Located{}, err
		}
		if !found {
			return nativeplan.Located{}, domain.RuntimeError(nil,
				"image %q has no payload for %s/%s on this host", prog.Image, r.platform.OS, r.platform.Architecture).
				WithHint("`morzer apply` pulls it, or loads it out of the bundle")
		}
		return nativeplan.Located{
			Path: filepath.Join(payload.Root, prog.Path), Dir: payload.Root, Digest: payload.Digest,
		}, nil
	}
}
