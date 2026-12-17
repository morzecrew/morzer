//go:build unix

package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/verify"
	"github.com/morzecrew/morzer/internal/adapters/verify/checksum"
	"github.com/morzecrew/morzer/internal/adapters/verify/minisign"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// A bundle's own key is a claim the bundle makes about itself, so the reader
// returns it only once the bundle's signature verifies against it (RFC 0052).
// Through the chain, because that is what production wires.
func TestAShippedKeyMustSignTheBundleThatShipsIt(t *testing.T) {
	v := verify.NewChain(checksum.New(), minisign.New())

	copyBundle := func(t *testing.T) string {
		t.Helper()
		dir := filepath.Join(t.TempDir(), "bundle")
		require.NoError(t, atomicfs.CopyTree(testBundlePath(t), dir, atomicfs.DefaultExtractLimits()))
		return dir
	}

	t.Run("a bundle signed by the key it ships returns it", func(t *testing.T) {
		dir := copyBundle(t)
		sk, key := minisignKeypair(t)
		shipKey(t, dir, key)
		signWith(t, dir, sk)

		shipped, err := v.ShippedKey(ports.BundlePath(dir))
		require.NoError(t, err)
		assert.Equal(t, ports.ShippedKey{Key: key, ID: minisignID(sk)}, shipped)

		// And it is a key the verifier accepts for the bundle, which is
		// what a first-use install will do with it.
		require.NoError(t, v.Verify(context.Background(), ports.BundlePath(dir),
			ports.Expectation{PublicKeys: []string{shipped.Key}, Required: true}))
	})

	t.Run("a bundle that ships no key returns none", func(t *testing.T) {
		dir, _ := signedBundle(t)

		shipped, err := v.ShippedKey(ports.BundlePath(dir))
		require.NoError(t, err)
		assert.Zero(t, shipped)
	})

	t.Run("a key the bundle was not signed by is refused, naming its id", func(t *testing.T) {
		dir := copyBundle(t)
		sk, _ := minisignKeypair(t)
		stale, staleKey := minisignKeypair(t)
		shipKey(t, dir, staleKey)
		signWith(t, dir, sk)

		_, err := v.ShippedKey(ports.BundlePath(dir))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "does not verify against the key it ships")
		assert.Contains(t, err.Error(), minisignID(stale))
		assert.NotContains(t, err.Error(), staleKey)
	})

	t.Run("a key with no signature is refused", func(t *testing.T) {
		dir := copyBundle(t)
		_, key := minisignKeypair(t)
		shipKey(t, dir, key)
		writeSumsFile(t, dir)

		_, err := v.ShippedKey(ports.BundlePath(dir))
		require.Error(t, err)
		assert.Contains(t, err.Error(), "not signed")
	})

	t.Run("a file that is not one minisign key is refused", func(t *testing.T) {
		sk, key := minisignKeypair(t)
		_, other := minisignKeypair(t)
		for name, content := range map[string]string{
			"a bare key line":   key + "\n",
			"two keys":          "untrusted comment: one\n" + key + "\nuntrusted comment: two\n" + other + "\n",
			"not a key":         "untrusted comment: minisign public key\nnot base64 at all\n",
			"an empty file":     "",
			"a comment, no key": "untrusted comment: minisign public key\n",
		} {
			t.Run(name, func(t *testing.T) {
				dir := copyBundle(t)
				require.NoError(t, os.WriteFile(
					filepath.Join(dir, ports.PublicKeyFileName), []byte(content), 0o644))
				signWith(t, dir, sk)

				_, err := v.ShippedKey(ports.BundlePath(dir))
				require.Error(t, err)
				assert.Contains(t, err.Error(), "not a minisign public key file")
			})
		}
	})

	// Each would pass as a key file if it were followed, waited on or read
	// whole, and is refused before the signature is looked at.
	t.Run("a key file that is not a small regular file is refused", func(t *testing.T) {
		_, key := minisignKeypair(t)
		keyFile := "untrusted comment: minisign public key\n" + key + "\n"
		for name, plant := range map[string]func(t *testing.T, path string){
			"a symlink to a key file": func(t *testing.T, path string) {
				target := filepath.Join(t.TempDir(), "key.pub")
				require.NoError(t, os.WriteFile(target, []byte(keyFile), 0o644))
				require.NoError(t, os.Symlink(target, path))
			},
			"a FIFO": func(t *testing.T, path string) {
				require.NoError(t, syscall.Mkfifo(path, 0o644))
			},
			"a directory": func(t *testing.T, path string) {
				require.NoError(t, os.Mkdir(path, 0o755))
			},
			"a key file past the size bound": func(t *testing.T, path string) {
				// Two bytes past the 4 KiB bound, so a read cut off one byte
				// past it loses only the last newline and still finds a key.
				head, tail := "untrusted comment: ", "\n"+key+"\n"
				pad := strings.Repeat("x", 4<<10+2-len(head)-len(tail))
				require.NoError(t, os.WriteFile(path, []byte(head+pad+tail), 0o644))
			},
		} {
			t.Run(name, func(t *testing.T) {
				dir := copyBundle(t)
				plant(t, filepath.Join(dir, ports.PublicKeyFileName))

				done := make(chan error, 1)
				go func() { _, err := v.ShippedKey(ports.BundlePath(dir)); done <- err }()
				select {
				case err := <-done:
					require.Error(t, err)
					assert.Contains(t, err.Error(), "not a minisign public key file")
				case <-time.After(5 * time.Second):
					t.Fatal("reading the key file blocked")
				}
			})
		}
	})

	t.Run("a key file written with CRLF line ends is read", func(t *testing.T) {
		dir := copyBundle(t)
		sk, key := minisignKeypair(t)
		require.NoError(t, os.WriteFile(filepath.Join(dir, ports.PublicKeyFileName),
			[]byte("untrusted comment: minisign public key\r\n"+key+"\r\n"), 0o644))
		signWith(t, dir, sk)

		shipped, err := v.ShippedKey(ports.BundlePath(dir))
		require.NoError(t, err)
		assert.Equal(t, key, shipped.Key)
	})
}

// Refused without being read whole, which a size check after a full read
// would also refuse. A FIFO stands in for a file too large to read, and its
// writer counts what the verifier took before it stopped. And a signature that
// cannot be read says why, as it did before the bound.
func TestASignatureIsReadNoFurtherThanTheBound(t *testing.T) {
	ctx := context.Background()
	verifyAt := func(t *testing.T, plant func(path string)) (string, error) {
		dir, key := signedBundle(t)
		path := filepath.Join(dir, ports.SignatureFileName)
		require.NoError(t, os.Remove(path))
		plant(path)
		done := make(chan error, 1)
		go func() {
			done <- minisign.New().Verify(ctx, ports.BundlePath(dir),
				ports.Expectation{PublicKeys: []string{key}, Required: true})
		}()
		select {
		case err := <-done:
			return path, err
		case <-time.After(10 * time.Second):
			t.Fatal("reading the signature blocked")
			return "", nil
		}
	}

	t.Run("a FIFO offering more than the bound", func(t *testing.T) {
		const offered = 4 << 20
		written := make(chan int, 1)
		_, err := verifyAt(t, func(path string) {
			require.NoError(t, syscall.Mkfifo(path, 0o644))
			go func() {
				w, err := os.OpenFile(path, os.O_WRONLY, 0)
				if err != nil {
					written <- -1
					return
				}
				defer func() { _ = w.Close() }()
				chunk := []byte(strings.Repeat("\n", 4096))
				n := 0
				for n < offered {
					k, err := w.Write(chunk)
					n += k
					if err != nil {
						break
					}
				}
				written <- n
			}()
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "larger than 65536 bytes")
		assert.Less(t, <-written, 1<<20, "the verifier read on past the bound")
	})

	t.Run("a directory", func(t *testing.T) {
		path, err := verifyAt(t, func(path string) { require.NoError(t, os.Mkdir(path, 0o755)) })
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot read the signature at "+path)
		assert.Contains(t, err.Error(), "is a directory")
	})

	t.Run("a file that is not minisign output", func(t *testing.T) {
		path, err := verifyAt(t, func(path string) {
			require.NoError(t, os.WriteFile(path, []byte("not a signature\n"), 0o644))
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot read the signature at "+path)
		assert.NotContains(t, err.Error(), "does not verify", "a malformed file is not a wrong key")
	})

	t.Run("a file this user may not read", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root reads a file whatever its mode")
		}
		path, err := verifyAt(t, func(path string) {
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o000))
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "cannot read the signature at "+path)
		assert.Contains(t, err.Error(), "permission denied")
	})
}
