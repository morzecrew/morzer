package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// RFC 0082 P2: a bound on the statements each target keeps, the window it
// sets, and the prune that applies it.

func TestRetentionAttestationsRemoteIsASetting(t *testing.T) {
	h := newHarness(t)
	h.install()

	_, err := setSetting(t, h, false, map[string]string{"retention.attestations_remote": "0"})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "removes nothing from a target")

	_, err = setSetting(t, h, false, map[string]string{"retention.attestations_remote": "500"})
	require.NoError(t, err)
	assert.Equal(t, 500, installation(t, h).Policy.RetainAttestationsRemote)

	_, err = ops.SetSettings(context.Background(), h.Deps,
		ops.SetSettingsOptions{Unset: []string{"retention.attestations_remote"}})
	require.NoError(t, err)
	assert.Zero(t, installation(t, h).Policy.RetainAttestationsRemote)
}
