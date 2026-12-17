//go:build unix

package atomicfs

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/morzecrew/morzer/internal/domain"
)

// dirHandle is an open directory the descent starts from: a descriptor.
type dirHandle = int

func closeDir(dir dirHandle) { _ = unix.Close(dir) }

// openDirNoFollow opens a directory, refusing it if it is a symlink.
func openDirNoFollow(dir string) (dirHandle, error) {
	return unix.Open(dir,
		unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
}

// openFileNoFollow opens rel beneath an already-open directory, refusing a
// symlink at *every* component rather than only at the last one.
//
// This is the read side of the copy's containment, and it is a descent rather
// than one open because that is what closes the window: the walk decided this
// entry was a regular file, and between that decision and this open anything
// could have replaced any part of the path. Following even one link would mean
// copying bytes the walk never saw -- under the name it did see, and into a
// tree whose digest is then computed and trusted.
//
// It needs no separate containment check. A path that follows no symlink and
// contains no "..", starting from a descriptor for the source directory, cannot
// name anything outside it.
func openFileNoFollow(dir dirHandle, rel string) (*os.File, error) {
	parts := strings.Split(filepath.ToSlash(rel), "/")

	current := dir
	// Closed only if this function opened it: the caller owns the one it
	// passed in.
	opened := false
	defer func() {
		if opened {
			_ = unix.Close(current)
		}
	}()

	for _, part := range parts[:len(parts)-1] {
		if part == "" || part == "." || part == ".." {
			return nil, domain.ValidationError(nil,
				"bundle path %q cannot be resolved safely", rel)
		}
		next, err := unix.Openat(current, part,
			unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
		if err != nil {
			return nil, classifyDescent(current, part, err)
		}
		if opened {
			_ = unix.Close(current)
		}
		current, opened = next, true
	}

	name := parts[len(parts)-1]
	if name == "" || name == "." || name == ".." {
		return nil, domain.ValidationError(nil,
			"bundle path %q cannot be resolved safely", rel)
	}
	// O_NONBLOCK, because this open is the far side of a race and the walk's
	// verdict is not binding: if a regular file has been replaced by a FIFO
	// since, a blocking open would wait for a writer that never comes and
	// hang the copy outright. Non-blocking, the descriptor opens, the caller
	// stats it, and a non-regular file is refused as it always was. On a
	// regular file the flag does nothing at all.
	fd, err := unix.Openat(current, name,
		unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, classifyDescent(current, name, err)
	}
	return os.NewFile(uintptr(fd), rel), nil
}

// classifyDescent says whether a failed open was a symlink refusal.
func classifyDescent(dir int, name string, cause error) error {
	var st unix.Stat_t
	if statErr := unix.Fstatat(dir, name, &st, unix.AT_SYMLINK_NOFOLLOW); statErr != nil {
		return cause
	}
	if st.Mode&unix.S_IFMT == unix.S_IFLNK {
		return fmt.Errorf("%w: %w", errSymlinkComponent, cause)
	}
	return cause
}
