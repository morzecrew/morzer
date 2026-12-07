package suite

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// RFC 0077 P1, readers and refusals: a hybrid post-quantum age key is read
// wherever a key is read, and a set of recipients holding both suites is
// refused by every write. The tests that need sops itself are named for
// `just contract-strict`, which fails when one of them skips.

func hybridKey(t *testing.T) string {
	t.Helper()
	_, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	return public
}

// A hybrid machine key is left off the fleet row, never cut (decision 19). An
// authority reading the schema before this one bounds the field to 300 bytes,
// so the row would carry a key nobody can encrypt to; P3 makes a hybrid key
// need the schema whose readers take it whole.
func TestAHybridMachineKeyIsLeftOffTheRowNotCut(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	pq := hybridKey(t)
	h.Secrets.SetMachineRecipient(pq)

	_, err := ops.FleetPublish(context.Background(), h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	row, body := publishedRow(t, offsite, inst)
	assert.Empty(t, row.AgeRecipient, "the row carries %d characters of a hybrid machine key", len(row.AgeRecipient))
	assert.NotContains(t, string(body), pq[:40], "part of the hybrid machine key reached the row")
}
