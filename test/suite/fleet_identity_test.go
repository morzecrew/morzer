package suite

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// identityRecipient stands in for a machine's age recipient: a reader carries
// it through and never parses it.
const identityRecipient = "age1identityobjectrecipientforthesuite"

// publishIdentityRow publishes a row, then rewrites it as a schema 10 writer
// would: the keys moved into an identity object beside it, the row naming that
// object by digest and stating a heartbeat, and the row signed again by the
// machine's key. named edits the identity's bytes before the row's digest of
// them is taken, published after.
func publishIdentityRow(
	t *testing.T, h *harness, inst domain.Installation, offsite string, named, published func([]byte) []byte,
) domain.FleetIdentity {
	t.Helper()
	ctx := context.Background()
	_, err := ops.FleetPublish(ctx, h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	row, _ := publishedRow(t, offsite, inst)
	identity := domain.FleetIdentity{
		Schema:       10,
		SigningKey:   row.SigningKey,
		SigningKeys:  row.SigningKeys,
		AgeRecipient: identityRecipient,
	}
	idBody, err := json.MarshalIndent(identity, "", "  ")
	require.NoError(t, err)
	if named != nil {
		idBody = named(idBody)
	}
	sum := sha256.Sum256(idBody)

	row.Schema = 10
	row.IdentityDigest = "sha256:" + hex.EncodeToString(sum[:])
	row.Heartbeat = "15m0s"
	row.SigningKey, row.SigningKeys, row.AgeRecipient = "", nil, ""
	body, err := json.MarshalIndent(row, "", "  ")
	require.NoError(t, err)
	sig, err := h.Deps.Signer.Sign(ctx, body, fmt.Sprintf("morzer fleet %s %s", inst.Product, inst.ID))
	require.NoError(t, err)

	rowKey, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	plantAt(t, offsite, rowKey, body)
	plantAt(t, offsite, rowKey+".minisig", sig.Encoded)

	idKey, err := domain.FleetIdentityKey(inst.Product, inst.ID)
	require.NoError(t, err)
	if published != nil {
		idBody = published(idBody)
	}
	if idBody != nil {
		plantAt(t, offsite, idKey, idBody)
		plantAt(t, offsite, idKey+".minisig", notASignatureFile)
	}
	return identity
}

// A schema 10 row is read with the keys its identity object carries, and the
// identity and its signatures are not read as rows of their own.
func TestFleetListReadsARowsKeysFromItsIdentity(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	identity := publishIdentityRow(t, h, inst, offsite, nil, nil)

	report, err := ops.FleetList(context.Background(), h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
	require.NoError(t, err)
	require.Len(t, report.Rows, 1, "the identity or its signature was read as a row")
	row := report.Rows[0]
	require.Empty(t, row.Problem)
	assert.Equal(t, ops.FleetVerified, row.Signature)
	require.NotNil(t, row.Row)
	assert.Equal(t, identityRecipient, row.Row.AgeRecipient)
	assert.Equal(t, identity.SigningKey, row.Row.SigningKey)
	assert.Equal(t, "15m0s", row.Row.Heartbeat)
}

// A row that names an identity is read with it or not at all.
func TestARowWhoseIdentityCannotBeReadIsAProblem(t *testing.T) {
	cases := []struct {
		name             string
		named, published func([]byte) []byte
	}{
		{"missing", nil, func([]byte) []byte { return nil }},
		{"changed", nil, func(b []byte) []byte { return append(b, ' ') }},
		{"of a newer schema", func([]byte) []byte {
			return fmt.Appendf(nil, `{"schema": %d, "age_recipient": %q}`, domain.FleetReadSchema+1, identityRecipient)
		}, nil},
		{"not an identity", func([]byte) []byte { return []byte("not json") }, nil},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			h := fleetHarness(t)
			inst, offsite := h.withFleetTarget(t)
			publishIdentityRow(t, h, inst, offsite, tc.named, tc.published)

			report, err := ops.FleetList(context.Background(), h.Deps, ops.FleetListOptions{Roster: rosterFor(inst)})
			require.NoError(t, err)
			row := rowAt(t, report, inst.ID)
			assert.Contains(t, row.Problem, "identity")
			assert.Contains(t, row.Problem, map[string]string{
				"missing": "cannot be read", "changed": "not the one the row names",
				"of a newer schema": "newer manager", "not an identity": "is not one",
			}[tc.name])
			assert.Nil(t, row.Row, "a row without its identity was rendered")
		})
	}
}

// A heartbeat longer than the reader's threshold keeps a row that has not
// changed from being called stale until the heartbeat has passed too.
func TestARowIsStaleOnlyPastItsHeartbeat(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	publishIdentityRow(t, h, inst, offsite, nil, nil)

	row, _ := publishedRow(t, offsite, inst)
	list := func(age time.Duration) ops.FleetRowStatus {
		h.Deps.Now = func() time.Time { return row.PublishedAt.Add(age) }
		report, err := ops.FleetList(context.Background(), h.Deps,
			ops.FleetListOptions{Roster: rosterFor(inst), StaleAfter: 5 * time.Minute})
		require.NoError(t, err)
		return rowAt(t, report, inst.ID)
	}
	assert.False(t, list(10*time.Minute).Stale, "a row inside its heartbeat was called stale")
	assert.True(t, list(20*time.Minute).Stale, "a row past its heartbeat was not called stale")
}

// The identity's file sits beside the row, under the installation's prefix.
func TestTheIdentityKeyIsBesideTheRow(t *testing.T) {
	rowKey, err := domain.FleetKey("demo", "inst_01M72B61SSWFT54B6KTJC26YD0")
	require.NoError(t, err)
	idKey, err := domain.FleetIdentityKey("demo", "inst_01M72B61SSWFT54B6KTJC26YD0")
	require.NoError(t, err)
	assert.Equal(t, filepath.Dir(rowKey)+"/identity.json", idKey)
	assert.True(t, domain.IsIdentityKey(idKey))
	assert.True(t, domain.IsIdentityKey(idKey+".minisig"))
	assert.False(t, domain.IsIdentityKey(rowKey))
}

// An authority encrypts to the recipient a schema 10 row's identity carries,
// the row having none of its own.
func TestStatePublishEncryptsToTheRecipientInTheRowsIdentity(t *testing.T) {
	ctx := context.Background()
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	_, recipient := generateRecoveryKey(t)
	publishIdentityRow(t, h, inst, offsite, func(b []byte) []byte {
		return bytes.ReplaceAll(b, []byte(identityRecipient), []byte(recipient))
	}, nil)

	authority := signer.New(filepath.Join(t.TempDir(), "authority.key"), "authority")
	_, err := authority.EnsureKey(ctx)
	require.NoError(t, err)
	report, err := ops.StatePublish(ctx, h.Deps, ops.StatePublishOptions{
		TargetOptions: ops.TargetOptions{URL: "file://" + offsite}, Roster: rosterFor(inst),
		Product: inst.Product, InstallationID: inst.ID, Signer: authority, Serial: 1,
		Document: []byte("parameters:\n  log_level: debug\n"),
	})
	require.NoError(t, err)
	assert.Equal(t, recipient, report.Recipient)
}
