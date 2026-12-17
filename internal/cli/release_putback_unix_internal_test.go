//go:build unix

package cli

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A file to put back that is not a regular file is refused, never read. Pack
// loads only the manifest before keeping SHA256SUMS, so nothing earlier has
// refused a FIFO there, and reading one with no writer would hold the
// command after it has copied every image.
func TestPutBackRefusesAFileThatIsNotRegular(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "SHA256SUMS"), 0o644); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := putBackOnRefusal(dir, "SHA256SUMS")
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a FIFO was kept as a file to put back")
		}
	case <-time.After(5 * time.Second):
		// Unblock the reader so the test binary can exit.
		if w, err := os.OpenFile(filepath.Join(dir, "SHA256SUMS"), os.O_WRONLY, 0); err == nil {
			_ = w.Close()
		}
		t.Fatal("keeping SHA256SUMS read a FIFO and waited for a writer")
	}
}
