package launchd

import (
	"context"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.PayloadCollector = (*Runtime)(nil)

// CollectPayloads removes each payload no kept release's manifest names
// (decision 35), and each program copy no installed service runs: a copy a
// kept release names is made again at the next Up that runs it (logs/rfc-0074.md,
// row 41's departure). A record naming no program withholds the collection
// of copies, since the copy it runs cannot be told from the others.
func (r *Runtime) CollectPayloads(_ context.Context, kept []domain.Release) error {
	manifests := make([]domain.Manifest, len(kept))
	for i, rel := range kept {
		manifests[i] = rel.Manifest
	}
	if err := nativepayload.New(imagesDir(r.paths)).Collect(manifests); err != nil {
		return err
	}

	m := r.manager(ports.RuntimeConfig{Product: r.paths.Product})
	services, err := m.services()
	if err != nil {
		return err
	}
	dir := programsDir(r.paths)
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
