//go:build unix

package lock_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/morzecrew/morzer/internal/infra/lock"
	"github.com/morzecrew/morzer/internal/ports"
)

// TestAcquireCreatesTheLockDirectory: the first mutating command on a fresh
// machine runs before anything has created it.
func TestAcquireCreatesTheLockDirectory(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "deep", "not", "created", "locks")
	l := lock.New(dir)

	release, err := l.Acquire(context.Background(), "deployment", ports.LockOptions{})
	if err != nil {
		t.Fatalf("the lock directory was not created: %v", err)
	}
	defer func() { _ = release() }()

	info, err := os.Stat(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o750 {
		t.Errorf("the lock directory is mode %04o, want 0750", got)
	}
}

// TestAcquireRefusesADirectoryItCannotCreate is the fault-injection case: a
// read-only parent, which is what a machine with a full or remounted /var
// looks like.
func TestAcquireRefusesADirectoryItCannotCreate(t *testing.T) {
	t.Parallel()

	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions, so this proves nothing as root")
	}

	parent := t.TempDir()
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	_, err := lock.New(filepath.Join(parent, "locks")).
		Acquire(context.Background(), "deployment", ports.LockOptions{})
	if err == nil {
		t.Fatal("a lock was taken in a directory that could not be created")
	}
}
