package launchd

import (
	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativeplan"
	"github.com/morzecrew/morzer/internal/ports"
)

// store is the installation's payloads and program copies.
func (r *Runtime) store(cfg ports.RuntimeConfig) nativehost.Store {
	return nativehost.Store{Paths: r.installation(cfg), Platform: r.platform, Source: r.source}
}

// locate finds each program a service runs: an image's in the payload a pull
// left, never fetching, and a release file's as a copy under its digest,
// which it writes when there is none.
func (r *Runtime) locate(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.store(cfg).Locate(cfg, nativepayload.CopyProgram)
}

// lookup is locate writing nothing: a release file's copy is where it would
// be, there or not.
func (r *Runtime) lookup(cfg ports.RuntimeConfig) nativeplan.Locate {
	return r.store(cfg).Locate(cfg, nativepayload.ProgramAt)
}
