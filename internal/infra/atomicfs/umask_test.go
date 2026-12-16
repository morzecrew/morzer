//go:build unix

package atomicfs_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// A directory a write makes on the way to its file is 0755 whatever the
// process's umask: a secret declared as `file: sub/x` is read by a service
// whose user passes through `sub` to reach it (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15).
func TestAWriteMakesItsDirectoriesAt0755UnderAnyUmask(t *testing.T) {
	old := syscall.Umask(0o077)
	defer syscall.Umask(old)
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = root.Close() }()

	if err := atomicfs.WriteFileIn(root, "sub/deeper/x", []byte("v"), 0o400); err != nil {
		t.Fatal(err)
	}
	for _, d := range []string{"sub", "sub/deeper"} {
		info, err := os.Stat(filepath.Join(dir, d))
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o755 {
			t.Errorf("%s is %04o, not 0755", d, got)
		}
	}
}
