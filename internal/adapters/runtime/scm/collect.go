package scm

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var _ ports.PayloadCollector = (*Runtime)(nil)

// CollectPayloads removes each payload no kept release's manifest names
// (decision 35), each program copy no installed service runs, and each copy
// of morzer.exe no service's registration names (row 89). A service running a
// definition other than the one written, as a restart that failed to stop it
// leaves it, withholds the whole collection: it may run what its record no
// longer names. So does a registration not as Write wrote it, whose record
// cannot be trusted to name what it runs; the next Up writes each again.
func (r *Runtime) CollectPayloads(_ context.Context, kept []domain.Release) error {
	if err := r.onWindows(); err != nil {
		return err
	}
	m := r.manager(ports.RuntimeConfig{Product: r.paths.Product})
	units, err := m.units()
	if err != nil {
		return err
	}
	for _, u := range units {
		if u.Digest == "" {
			return domain.RuntimeError(nil, "scm service %q is not as the last apply wrote it, "+
				"so nothing was collected", u.Service).
				WithHint("run `morzer apply`, which writes it again; the next prune collects")
		}
		if rec := m.read(u.Service); u.Running && u.Loaded != rec.Digest {
			return domain.RuntimeError(nil, "scm service %q runs a definition other than the one written, "+
				"so nothing was collected", u.Service).
				WithHint("run `morzer apply`, which starts it again; the next prune collects")
		}
	}
	manifests := make([]domain.Manifest, len(kept))
	for i, rel := range kept {
		manifests[i] = rel.Manifest
	}
	if err := nativepayload.New(nativehost.ImagesDir(r.paths)).Collect(manifests); err != nil {
		return err
	}

	dir := nativehost.ProgramsDir(r.paths)
	keep := map[string]bool{}
	for _, u := range units {
		rel, err := filepath.Rel(dir, m.read(u.Service).Program)
		if err != nil || strings.HasPrefix(rel, "..") {
			continue // a payload's program, which the store keeps
		}
		copyDir, _, _ := strings.Cut(rel, string(filepath.Separator))
		if hexSum, ok := strings.CutPrefix(copyDir, "sha256-"); ok {
			keep["sha256:"+hexSum] = true
		}
	}
	if err := nativepayload.CollectPrograms(dir, keep); err != nil {
		return err
	}
	copies, err := m.copies()
	if err != nil {
		return err
	}
	return collectRunners(binDir(r.paths), copies)
}

// collectRunners removes each folder under dir that holds no copy in keep.
func collectRunners(dir string, keep map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.Internal(err, "cannot list %s", dir)
	}
	for _, e := range entries {
		path := filepath.Join(dir, e.Name())
		if keep[filepath.Join(path, "morzer.exe")] {
			continue
		}
		if err := os.RemoveAll(path); err != nil {
			return domain.Internal(err, "cannot remove %s", path)
		}
	}
	return nil
}
