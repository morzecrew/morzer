package launchctl

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// LogDir makes dir, an installation's logs, a directory every user passes
// through and only root lists. morzer's jobs and the release's services log to
// it alike, and launchd opens a service's log as that service's user: one that
// cannot reach it never starts, with `EX_CONFIG` for its only reason.
//
// A log in it that others could read is closed to them first. launchd creates
// a job's log at 0644, which the 0700 this directory had up to 0.31.0 covered.
func LogDir(dir string) error {
	if err := atomicfs.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return err
	}
	if err := closeLogs(dir); err != nil {
		return domain.Internal(err, "cannot close the logs in %s to other users", dir)
	}
	return atomicfs.MkdirExact(dir, 0o711)
}

// closeLogs sets each file in dir that others have any right to at 0600, its
// owner's still. One that goes meanwhile, as a rotation takes it, is left.
func closeLogs(dir string) error {
	root, err := os.OpenRoot(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer func() { _ = root.Close() }()
	entries, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return err
	}
	for _, e := range entries {
		info, err := e.Info()
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 == 0 {
			continue
		}
		if err := root.Chmod(e.Name(), 0o600); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return nil
}
