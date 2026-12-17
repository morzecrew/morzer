//go:build unix

package lock

import (
	"errors"
	"os"
	"syscall"
)

// tryLockFile takes flock(2)'s exclusive lock without waiting. False with no
// error is somebody else holding it.
func tryLockFile(f *os.File) (bool, error) {
	err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(err, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return err == nil, err
}

// lockFileWait takes the exclusive lock, waiting for it.
func lockFileWait(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if !errors.Is(err, syscall.EINTR) {
			return err
		}
	}
}

func openFile(path string, flag int, perm os.FileMode) (*os.File, error) {
	return os.OpenFile(path, flag, perm) //nolint:gosec // the caller's file
}

func unlockFile(f *os.File) error { return syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }

// openDirectoryLock opens the directory itself, which flock locks.
func openDirectoryLock(dir string) (*os.File, error) {
	return os.Open(dir) //nolint:gosec // the directory the caller names
}

// processAlive reports whether something answers to pid: kill(pid, 0), with
// EPERM counting as alive, since it is a process we may not signal.
func processAlive(pid int) bool {
	err := syscall.Kill(pid, 0)
	return err == nil || errors.Is(err, syscall.EPERM)
}
