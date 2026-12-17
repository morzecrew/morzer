//go:build unix

package atomicfs_test

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

func TestCopyTreeRefusesEverythingThatIsNotAFileOrADirectory(t *testing.T) {
	t.Run("a symlink", func(t *testing.T) {
		src := tree(t, map[string]string{"manifest.yaml": "x"})
		if err := os.Symlink("/etc/shadow", filepath.Join(src, "sneaky")); err != nil {
			t.Skipf("cannot create a symlink here: %v", err)
		}

		err := atomicfs.CopyTree(src, filepath.Join(t.TempDir(), "out"),
			atomicfs.DefaultExtractLimits())
		if err == nil {
			t.Fatal("a bundle containing a symlink was copied")
		}
		if !strings.Contains(err.Error(), "symlink") {
			t.Errorf("the refusal does not say what it found: %v", err)
		}
		if !strings.Contains(err.Error(), "sneaky") {
			t.Errorf("the refusal does not name the entry: %v", err)
		}
	})

	t.Run("a fifo", func(t *testing.T) {
		src := tree(t, map[string]string{"manifest.yaml": "x"})
		fifo := filepath.Join(src, "pipe")
		if err := syscall.Mkfifo(fifo, 0o600); err != nil {
			t.Skipf("cannot create a fifo here: %v", err)
		}

		err := atomicfs.CopyTree(src, filepath.Join(t.TempDir(), "out"),
			atomicfs.DefaultExtractLimits())
		if err == nil {
			t.Fatal("a bundle containing a fifo was copied")
		}
		if !strings.Contains(err.Error(), "non-regular") {
			t.Errorf("the refusal does not say what it found: %v", err)
		}
	})
}

func TestDigestTreeRefusesANonRegularFile(t *testing.T) {
	dir := tree(t, map[string]string{"a.txt": "x"})
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe"), 0o600); err != nil {
		t.Skipf("cannot create a fifo here: %v", err)
	}

	if _, err := atomicfs.DigestTree(dir); err == nil {
		t.Fatal("a tree containing a fifo was digested, so what the digest " +
			"covers depends on what the filesystem happened to hold")
	}
}
