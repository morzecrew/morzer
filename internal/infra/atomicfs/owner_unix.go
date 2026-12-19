//go:build unix

package atomicfs

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"

	"github.com/morzecrew/morzer/internal/domain"
)

// Owner is the uid and gid a stat reported, or -1 for each where the platform
// reports none.
func Owner(info fs.FileInfo) (uid, gid int) {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid), int(st.Gid)
	}
	return -1, -1
}

// exactDir sets a directory's mode through a descriptor opened without
// following a link, refusing one owner does not own unless owner is negative.
func exactDir(path string, mode fs.FileMode, owner int) error {
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return domain.Internal(err, "%s is not a directory, or is a link", path)
	}
	f := os.NewFile(uintptr(fd), path)
	defer func() { _ = f.Close() }()
	if owner >= 0 {
		var st unix.Stat_t
		if err := unix.Fstat(fd, &st); err != nil {
			return domain.Internal(err, "cannot stat %s", path)
		}
		if int(st.Uid) != owner {
			return domain.Internal(nil, "%s belongs to uid %d, not to uid %d, which writes under it", path, st.Uid, owner)
		}
	}
	if err := f.Chmod(mode); err != nil {
		return domain.Internal(err, "cannot set mode %04o on %s", mode.Perm(), path)
	}
	return nil
}

// replaceableByOthersHere walks the path as the kernel resolves it.
func replaceableByOthersHere(path string, uid int) (string, error) {
	wd := "/"
	if !filepath.IsAbs(path) {
		var err error
		if wd, err = os.Getwd(); err != nil {
			return "", domain.Internal(err, "cannot resolve %s", path)
		}
	}
	return replaceableByOthers(absolute(path, wd), uid, os.Lstat, os.Readlink, aclOf)
}

// replaceFile renames from over to: rename(2), atomic over whatever was there.
func replaceFile(from, to string) error { return os.Rename(from, to) }

// renameIn is root's own rename, which refuses a name that leaves it.
func renameIn(root *os.Root, from, to string) error { return root.Rename(from, to) }

// uidsNameAccounts: a uid is an account here, set and compared.
const uidsNameAccounts = true

// samePerm compares a file's mode with the one it should have.
func samePerm(_ string, got, want fs.FileMode, _ ...string) bool { return got == want }

// available is the free space statfs reports for path.
func available(path string) (int64, error) {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return 0, err
	}
	return availableBytes(&stat), nil
}

// Writable reports whether this process may create entries in dir, as
// access(2) answers for its effective ids.
func Writable(dir string) error { return unix.Access(dir, unix.W_OK) }

// openToSync opens path for fsync, which reading is enough for.
func openToSync(path string) (*os.File, error) { return os.Open(path) }

// applyTemplate does nothing on Unix, where the mode is the access list, and
// a file's readers are its owner and group.
func applyTemplate(string, fs.FileMode, bool, ...string) error { return nil }

// modeDiffers says how path's mode differs from want, or "".
func modeDiffers(_ string, info fs.FileInfo, want fs.FileMode, _ ...string) (string, error) {
	if got := info.Mode().Perm(); got != want.Perm() {
		return fmt.Sprintf("mode is %04o, expected %04o", got, want.Perm()), nil
	}
	return "", nil
}

// HeldOpen reports whether err is Windows refusing a file another handle
// holds; nothing is refused for that here.
func HeldOpen(error) bool { return false }
