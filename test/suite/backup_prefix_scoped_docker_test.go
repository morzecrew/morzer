//go:build docker

package suite

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/target/s3"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/dockerlab"
)

// RFC 0062 P2 promises that a target added with --prefix-only works with a
// credential limited to the installation's prefix. On S3 that credential is a
// ListBucket grant conditioned on s3:prefix, and every backup operation began
// with a HeadBucket, which carries no prefix. Measured here against a real
// store with a real policy, since a fake answers whatever it was written to.
func TestABackupCredentialLimitedToItsPrefix(t *testing.T) {
	dockerlab.Require(t)

	root, container := startS3Container(t)
	const bucket = "backups-scoped"
	createBucket(t, root, bucket)

	prefix, err := domain.BackupPrefix("demo", "inst_SCOPED")
	require.NoError(t, err)
	policy := fmt.Sprintf(`{"Version":"2012-10-17","Statement":[`+
		`{"Effect":"Allow","Action":["s3:ListBucket"],"Resource":["arn:aws:s3:::%[1]s"],`+
		`"Condition":{"StringLike":{"s3:prefix":["%[2]s","%[2]s/*"]}}},`+
		`{"Effect":"Allow","Action":["s3:PutObject","s3:GetObject","s3:DeleteObject"],`+
		`"Resource":["arn:aws:s3:::%[1]s/%[2]s/*"]}]}`, bucket, prefix)
	creds := userWithPolicy(t, container, root, "scoped", policy)

	at, err := ports.TargetURL("s3://" + bucket)
	require.NoError(t, err)
	at = at.WithCredentials(creds)
	own := at.Under(prefix)

	target := s3.New()
	ctx := context.Background()

	const id = "20261129T150000Z"
	local := writeTestBackup(t, id, map[string]string{"database.sql.age": "ciphertext"})
	remote, err := target.Push(ctx, own, local, id)
	require.NoError(t, err, "a credential limited to the prefix could not push under it")

	listed, err := target.List(ctx, own)
	require.NoError(t, err, "a credential limited to the prefix could not list it")
	require.Len(t, listed, 1)
	assert.Equal(t, id, listed[0].ID)

	require.NoError(t, target.Verify(ctx, remote))
	require.NoError(t, target.Fetch(ctx, remote, filepath.Join(t.TempDir(), id)))
	require.NoError(t, target.Remove(ctx, remote))

	// And the policy is what scopes it: the root stays out of reach.
	_, err = target.List(ctx, at)
	assert.Error(t, err, "the root was listed, so the grant was never limited to the prefix")
}
