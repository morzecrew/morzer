package launchd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A service's log past logBound is rotated into logKeep generations, the
// bound the supervisor's newsyslog line gives its own jobs' logs (#661).
const (
	logBound = 10 << 20
	logKeep  = 5
)

var _ ports.LogRotator = (*Runtime)(nil)

// RotateLogs rotates each of the installation's service logs that is past the
// bound, and names the services it rotated. A log is copied to <log>.0, the
// older generations moving up one and the oldest dropped, then truncated in
// place: launchd opens it to append, so the service's next write lands at the
// new end, where a renamed log would be the one it goes on writing
// (logs/rfc-0074.md, #661). Lines written between the copy and the truncate
// are lost.
func (r *Runtime) RotateLogs(ctx context.Context, cfg ports.RuntimeConfig) ([]string, error) {
	m := r.manager(cfg)
	services, err := m.services()
	if err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(m.logDir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.Internal(err, "cannot open %s", m.logDir)
	}
	defer func() { _ = root.Close() }()

	var rotated []string
	for _, service := range slices.Sorted(maps.Keys(services)) {
		if err := ctx.Err(); err != nil {
			return rotated, domain.Interrupted("the rotation of the services' logs was cancelled")
		}
		done, err := rotate(root, filepath.Base(m.logPath(service)))
		if err != nil {
			return rotated, domain.Internal(err, "cannot rotate the log of %s in %s", service, m.logDir)
		}
		if done {
			rotated = append(rotated, service)
		}
	}
	return rotated, nil
}

// rotate rotates name under root when it is a regular file past the bound.
func rotate(root *os.Root, name string) (bool, error) {
	info, err := root.Lstat(name)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() || info.Size() <= logBound {
		return false, nil
	}
	for i := logKeep - 1; i > 0; i-- {
		err := root.Rename(generation(name, i-1), generation(name, i))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return false, err
		}
	}
	if err := copyAside(root, name, generation(name, 0)); err != nil {
		return false, err
	}
	live, err := root.OpenFile(name, os.O_WRONLY, 0)
	if err != nil {
		return false, err
	}
	defer func() { _ = live.Close() }()
	return true, live.Truncate(0)
}

// copyAside copies name to to, root's at 0600, through a temporary file so a
// crash leaves no half generation under to's name.
func copyAside(root *os.Root, name, to string) (err error) {
	src, err := root.Open(name)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	tmp := to + ".tmp"
	dst, err := root.OpenFile(tmp, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = root.Remove(tmp)
		}
	}()
	if _, err = io.Copy(dst, src); err == nil {
		err = dst.Sync()
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return root.Rename(tmp, to)
}

func generation(name string, i int) string { return fmt.Sprintf("%s.%d", name, i) }
