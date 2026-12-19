package launchd

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.PayloadCollector = (*Runtime)(nil)

// CollectPayloads removes each payload no kept release's manifest names
// (decision 35), and each program copy no installed service runs: a copy a
// kept release names is made again at the next Up that runs it (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md,
// row 41's departure). A job launchd holds from a definition other than the
// one written, as a restart whose bootout failed leaves it, withholds the
// whole collection: it may run a payload or a copy its record no longer
// names, until an Up loads it. So does a plist that is not the one recorded,
// as an apply stopped between the two writes leaves it, a record gone or
// unreadable, which names nothing, and a record naming no program, whose copy
// cannot be told from the others; the next Up writes each of them again.
func (r *Runtime) CollectPayloads(ctx context.Context, kept []domain.Release) error {
	m := r.manager(ports.RuntimeConfig{Product: r.paths.Product})
	jobs, err := m.jobs(ctx)
	if err != nil {
		return err
	}
	for _, j := range jobs {
		if j.Digest == "" {
			return domain.RuntimeError(nil, "launchd service %q is not as the last apply wrote it, "+
				"so nothing was collected", j.Service).
				WithHint("run `morzer apply`, which writes it again; the next prune collects")
		}
		if rec := m.read(j.Service); j.loaded && rec.Loaded != rec.Digest {
			return domain.RuntimeError(nil, "launchd service %q runs a definition other than the one written, "+
				"so nothing was collected", j.Service).
				WithHint("run `morzer apply`, which loads it; the next prune collects")
		}
	}
	manifests := make([]domain.Manifest, len(kept))
	for i, rel := range kept {
		manifests[i] = rel.Manifest
	}
	if err := nativepayload.New(nativehost.ImagesDir(r.paths)).Collect(manifests); err != nil {
		return err
	}

	services, err := m.services()
	if err != nil {
		return err
	}
	dir := nativehost.ProgramsDir(r.paths)
	keep := map[string]bool{}
	for service := range services {
		program := m.read(service).Program
		if program == "" {
			return domain.RuntimeError(nil, "the record of launchd service %q names no program, "+
				"so no program copy was collected", service).
				WithHint("the next `morzer apply` writes it")
		}
		rel, err := filepath.Rel(dir, program)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue // a payload's program, which the store keeps
		}
		copyDir, _, _ := strings.Cut(rel, string(filepath.Separator))
		if hexSum, ok := strings.CutPrefix(copyDir, "sha256-"); ok {
			keep["sha256:"+hexSum] = true
		}
	}
	return nativepayload.CollectPrograms(dir, keep)
}
