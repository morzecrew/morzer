package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// An installation that requires a signature and trusts an ML-DSA key requires
// a signature of that suite too (#776). Otherwise whoever can forge the
// minisign signature removes PQSUMS.sigs, signs SHA256SUMS again, and the
// release installs on minisign alone.

// strippedBundle signs dir with both suites, then removes PQSUMS.sigs and
// signs SHA256SUMS again with the trusted minisign key, as its forger would.
func strippedBundle(t *testing.T, dir string) (minisignKey, pqKey string) {
	t.Helper()
	pq, pqKey := pqKeypair(t, 1)
	signPQ(t, dir, pq)
	require.NoError(t, os.Remove(filepath.Join(dir, ports.PQSignatureFileName)))
	sk, minisignKey := minisignKeypair(t)
	signWith(t, dir, sk)
	return minisignKey, pqKey
}

func trust(t *testing.T, h *harness, required bool, keys ...string) {
	t.Helper()
	ctx := context.Background()
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Policy.RequireSignature = required
	inst.Policy.SigningKeys = keys
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
}

func TestAnUpdateRequiresTheTrustedPostQuantumSuite(t *testing.T) {
	for name, tc := range map[string]struct {
		required bool
		pq       bool
		refused  bool
	}{
		"required, both keys trusted":     {required: true, pq: true, refused: true},
		"required, only the minisign key": {required: true},
		"not required, both keys trusted": {pq: true},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h := newHarness(t)
			h.install()
			h.setHookEnv()
			applyBaseline(t, h)
			h.Deps.Verifier = productionChain()

			src := stageUpgradeSource(t, h)
			mk, pk := strippedBundle(t, src)
			keys := []string{mk}
			if tc.pq {
				keys = append(keys, pk)
			}
			trust(t, h, tc.required, keys...)

			_, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
			current, cerr := h.Deps.State.CurrentRelease(ctx)
			require.NoError(t, cerr)
			if !tc.refused {
				require.NoError(t, err)
				assert.Equal(t, "1.3.0", current.Version.String())
				return
			}
			require.Error(t, err)
			assert.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), "a mldsa65 release key is trusted")
			assert.Contains(t, err.Error(), "there is no PQSUMS.sigs")
			assert.Equal(t, "1.2.0", current.Version.String(), "the stripped release was installed")
		})
	}
}

func TestInitRequiresTheTrustedPostQuantumSuite(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.setHookEnv()
	realIdentity(t, h)
	h.Deps.Verifier = productionChain()

	src := filepath.Join(t.TempDir(), "bundle-1.2.0")
	copyBundle(t, testBundlePath(t), src)
	retargetManifest(t, src, h.Root)
	mk, pk := strippedBundle(t, src)

	_, err := ops.Init(ctx, h.Deps, ops.InitOptions{
		Product: "demo", NoRecoveryKey: true, ReleasePath: src,
		RequireSignature: true, SigningKeys: []string{mk, pk},
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "there is no PQSUMS.sigs")
	exists, err := h.Deps.State.InstallationExists(ctx)
	require.NoError(t, err)
	assert.False(t, exists, "init installed the stripped release")
}
