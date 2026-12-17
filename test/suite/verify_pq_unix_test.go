//go:build unix

package suite

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/ports"
)

// Refused without being read whole: a FIFO offering more than the bound, whose
// writer counts what the reader took.
func TestTheManifestsAreReadNoFurtherThanTheBound(t *testing.T) {
	for _, name := range []string{ports.SumsFileName, ports.PQSumsFileName} {
		t.Run(name, func(t *testing.T) {
			dir, mk, pk := dualSignedBundle(t)
			path := filepath.Join(dir, name)
			written := floodFIFO(t, path, '\n')
			done := make(chan error, 1)
			go func() {
				done <- productionChain().Verify(context.Background(), ports.BundlePath(dir),
					ports.Expectation{PublicKeys: []string{mk, pk}, Required: true})
			}()
			select {
			case err := <-done:
				require.Error(t, err)
				assert.Contains(t, err.Error(), "larger than 4194304 bytes")
			case <-time.After(20 * time.Second):
				t.Fatal("reading the manifest blocked")
			}
			assert.Less(t, <-written, 8<<20, "the verifier read on past the bound")
		})
	}
}

// The ML-DSA member bounds its own read of PQSUMS.sigs. In the chain the
// checksum member has streamed the file through its digest first, so the bound
// is what holds for the member asked alone, and for a file that grows between
// the two reads.
func TestTheSignatureSetIsReadNoFurtherThanTheBound(t *testing.T) {
	dir, _, pk := dualSignedBundle(t)
	path := filepath.Join(dir, ports.PQSignatureFileName)
	written := floodFIFO(t, path, ' ')
	done := make(chan error, 1)
	go func() {
		_, err := mldsaverify.New().VerifyCoverage(context.Background(), ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{pk}})
		done <- err
	}()
	select {
	case err := <-done:
		require.Error(t, err)
		assert.Contains(t, err.Error(), "larger than 65536 bytes")
	case <-time.After(20 * time.Second):
		t.Fatal("reading the signature set blocked")
	}
	assert.Less(t, <-written, 8<<20, "the verifier read on past the bound")
}

// floodFIFO replaces path with a FIFO whose writer offers 16 MiB of fill and
// sends how much the reader took before it stopped reading.
func floodFIFO(t *testing.T, path string, fill byte) <-chan int {
	t.Helper()
	require.NoError(t, os.Remove(path))
	require.NoError(t, syscall.Mkfifo(path, 0o644))
	written := make(chan int, 1)
	go func() {
		w, err := os.OpenFile(path, os.O_WRONLY, 0)
		if err != nil {
			written <- -1
			return
		}
		defer func() { _ = w.Close() }()
		chunk := bytes.Repeat([]byte{fill}, 4096)
		n := 0
		for n < 16<<20 {
			k, err := w.Write(chunk)
			n += k
			if err != nil {
				break
			}
		}
		written <- n
	}()
	return written
}
