//go:build docker

package suite

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/adapters/target/s3"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0082 decision 19: a machine's credential needs `List` on its own
// attestation prefix and `PutObject` under it, and nothing on attestations/.
// Measured with the machine policy objects-on-a-target.md gives, its `List`
// and `Attestations` statements as written, against a real store: a fake
// answers whatever it was written to.
func TestAnAttestationCredentialLimitedToItsPrefix(t *testing.T) {
	root, container := startS3Container(t)
	const bucket = "attestations-scoped"
	createBucket(t, root, bucket)

	h := verifyHarness(t)
	ctx := context.Background()
	registry, err := target.NewRegistry(localdir.New(), s3.New())
	require.NoError(t, err)
	h.Deps.Targets, h.Deps.Objects = registry, registry

	inst := signingInstallation(t, h)
	backups, err := domain.BackupPrefix(inst.Product, inst.ID)
	require.NoError(t, err)
	own, err := domain.AttestationPrefix(inst.Product, inst.ID)
	require.NoError(t, err)
	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[`+
		`{"Effect":"Allow","Action":"s3:ListBucket","Resource":"arn:aws:s3:::%[1]s",`+
		`"Condition":{"StringLike":{"s3:prefix":["%[2]s","%[2]s/*","%[3]s"]}}},`+
		`{"Effect":"Allow","Action":"s3:PutObject","Resource":"arn:aws:s3:::%[1]s/%[3]s/*"}]}`,
		bucket, backups, own)
	scoped := userWithPolicy(t, container, root, "attester", policy)

	h.Secrets.Seed(map[string]string{"att_s3": credentialDocument(scoped)})
	inst.Backup.Targets = []domain.BackupTargetConfig{
		{URL: "s3://" + bucket + "/", Credentials: "att_s3", PrefixOnly: true},
	}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	applyOnce(t, h)
	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "backup.attestations-pushed")
	assert.Equal(t, string(events.CheckOK), check.Status, "%s: %s", check.Message, check.Remedy)

	result, err := ops.AttestPush(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, result.Summary, "every one of 1 attestation(s) is already on 1 target")

	rootRef, err := ports.TargetURL("s3://" + bucket + "/")
	require.NoError(t, err)
	var pushed []string
	for _, key := range listBucket(t, root, rootRef.WithCredentials(root)) {
		require.True(t, strings.HasPrefix(key, own+"/"), "%s was written outside the prefix", key)
		pushed = append(pushed, key)
	}
	assert.Len(t, pushed, 2, "the statement and its signature")

	// And the policy is what scopes it.
	scopedRef := rootRef.WithCredentials(scoped)
	_, err = s3.New().ObjectKeys(ctx, scopedRef, domain.AttestationsPrefix)
	assert.Error(t, err, "attestations/ was listed, so the grant was never limited to the prefix")
	assert.Error(t, s3.New().PutObject(ctx, scopedRef, "attestations/op_01.json", []byte("{}")),
		"a statement was written flat, so the grant was never limited to the prefix")
}

// No listing is capped (decision 13), and S3 returns at most 1,000 keys a
// page: a prefix holding more comes back whole.
func TestAnS3ListingPastOnePageIsWhole(t *testing.T) {
	creds := startS3(t)
	const bucket = "attestations-pages"
	createBucket(t, creds, bucket)
	ref, err := ports.TargetURL("s3://" + bucket + "/")
	require.NoError(t, err)
	ref = ref.WithCredentials(creds)

	ctx := context.Background()
	store := s3.New()
	own, err := domain.AttestationPrefix("demo", "inst_PAGES")
	require.NoError(t, err)
	const n = 1001
	for i := range n {
		require.NoError(t, store.PutObject(ctx, ref, fmt.Sprintf("%s/op_%05d.json", own, i), []byte("{}")))
	}

	keys, err := store.ObjectKeys(ctx, ref, own)
	require.NoError(t, err)
	assert.Len(t, keys, n)
	assert.Equal(t, fmt.Sprintf("%s/op_%05d.json", own, n-1), keys[len(keys)-1], "the second page was not read")
}
