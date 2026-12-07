package suite

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
)

// The channel index's post-quantum signature set (RFC 0078 D2, D7): checked
// after the minisign signature, against the trusted ML-DSA keys, in context
// morzer-channel-index. A refusal leaves the accepted index where it was.

// publishSigned publishes an index signed with minisign and, as a third layer,
// the set sets returns for its bytes.
func (v indexVendor) publishSigned(seq int64, sets func(data []byte) []byte) {
	idx := domain.ChannelIndex{
		Schema: domain.ChannelIndexSchema, Channel: "stable", Sequence: seq,
		IssuedAt: domain.NewTime(v.issued), ExpiresAt: domain.NewTime(v.issued.Add(7 * 24 * time.Hour)),
		Release: v.release,
	}
	data, err := idx.Encode()
	require.NoError(v.t, err)
	sig, err := signer.New(v.keyPath, "vendor").Sign(context.Background(), data, idx.Comment())
	require.NoError(v.t, err)
	v.registry.publishIndex(data, sig.Encoded, sets(data))
}

// pqIndexedChannel is indexedChannel with the vendor's ML-DSA key trusted too
// when trustPQ, and the production checker.
func pqIndexedChannel(t *testing.T, trustPQ bool) (*harness, indexVendor) {
	t.Helper()
	h, vendor, _ := indexedChannel(t)
	h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	if trustPQ {
		_, pk := pqKeypair(t, 1)
		ctx := context.Background()
		inst, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Policy.SigningKeys = append(inst.Policy.SigningKeys, pk)
		require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	}
	return h, vendor
}

func TestAChannelIndexsSignatureSetIsChecked(t *testing.T) {
	sk, _ := pqKeypair(t, 1)
	other, _ := pqKeypair(t, 2)
	accepted := func(t *testing.T, h *harness, seq int64) {
		t.Helper()
		res := followOnce(t, h)
		require.NotNil(t, res.Index)
		require.NotNil(t, res.Index.Accepted, res.Index.Problem)
		assert.Equal(t, seq, res.Index.Accepted.Sequence)
		assert.Empty(t, res.Index.Problem)
	}
	refusedAfter := func(t *testing.T, h *harness, says string) {
		t.Helper()
		res := followOnce(t, h)
		require.NotNil(t, res.Index)
		require.NotNil(t, res.Index.Accepted, "the accepted index was dropped")
		assert.Equal(t, int64(1000), res.Index.Accepted.Sequence, "the refused index replaced the accepted one")
		assert.Contains(t, res.Index.Problem, says)
	}

	t.Run("a valid set by a trusted key is accepted", func(t *testing.T) {
		h, vendor := pqIndexedChannel(t, true)
		vendor.publishSigned(1000, func(d []byte) []byte {
			return sigsFile("channel-index", pqEntry(t, sk, d, "morzer-channel-index"))
		})
		accepted(t, h, 1000)
	})

	for name, c := range map[string]struct {
		sets func([]byte) []byte
		says string
	}{
		"signed for a release": {func(d []byte) []byte {
			return sigsFile("channel-index", pqEntry(t, sk, d, "morzer-release"))
		}, "does not verify against any trusted mldsa65 key"},
		"signed by a key that is not trusted": {func(d []byte) []byte {
			return sigsFile("channel-index", pqEntry(t, other, d, "morzer-channel-index"))
		}, "does not verify against any trusted mldsa65 key"},
		"not a signature file": {func([]byte) []byte { return []byte("{}") }, "index.json.sigs"},
	} {
		t.Run(name+" is refused and the accepted index stands", func(t *testing.T) {
			h, vendor := pqIndexedChannel(t, true)
			vendor.publishSigned(1000, func(d []byte) []byte {
				return sigsFile("channel-index", pqEntry(t, sk, d, "morzer-channel-index"))
			})
			accepted(t, h, 1000)
			vendor.publishSigned(1001, c.sets)
			refusedAfter(t, h, c.says)
		})
	}

	t.Run("with no ML-DSA key trusted the minisign signature decides", func(t *testing.T) {
		h, vendor := pqIndexedChannel(t, false)
		vendor.publishSigned(1000, func(d []byte) []byte {
			return sigsFile("channel-index", pqEntry(t, other, d, "morzer-channel-index"))
		})
		accepted(t, h, 1000)
	})

	t.Run("a machine trusting only an ML-DSA key does not consult the index", func(t *testing.T) {
		h, vendor := pqIndexedChannel(t, true)
		ctx := context.Background()
		inst, err := h.Deps.State.LoadInstallation(ctx)
		require.NoError(t, err)
		inst.Policy.SigningKeys = inst.Policy.SigningKeys[1:]
		require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
		vendor.publishSigned(1000, func(d []byte) []byte {
			return sigsFile("channel-index", pqEntry(t, sk, d, "morzer-channel-index"))
		})
		res := followOnce(t, h)
		require.NotNil(t, res.Index)
		assert.True(t, res.Index.Unchecked)
	})
}
