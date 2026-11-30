package ops

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The warning for a partial copy that could not be removed names the target
// and why, and none of the secrets the target is reached with, even when the
// error quotes them and nothing downstream scrubs the line (RFC 0066
// decision 4).
func TestAFailedCleanupNeverLogsATargetsSecrets(t *testing.T) {
	const proxyPassword, filePassword, secretKey = "PROXY-PW-7f3a9c", "FILE-PROXY-PW-2b8e", "S3-SECRET-9d1c4e"
	store := fakes.NewBackupTarget()
	store.Scheme = "s3"
	store.FailRemoveWith = fmt.Errorf("socks5h://relay:%s@127.0.0.1:1080 refused; key %s; login %s",
		proxyPassword, secretKey, filePassword)

	ref, err := ports.TargetURL("s3://fleet/backups")
	require.NoError(t, err)
	ref = ref.WithCredentials(ports.TargetCredentials{AccessKeyID: "AKIA", SecretAccessKey: secretKey, ProxyPassword: filePassword})
	ref.Proxies = []ports.ProxyRoute{{URL: "socks5h://127.0.0.1:1080", Username: "relay", Password: proxyPassword}}

	var out bytes.Buffer
	ctx := logging.WithLogger(context.Background(), slog.New(slog.NewTextHandler(&out, nil)))
	(&Deps{Targets: store}).unpush(ctx, []ports.RemoteRef{{Target: ref, ID: "20261130T120000Z"}})

	require.Contains(t, out.String(), "cannot remove a partial backup copy")
	require.Contains(t, out.String(), "s3://fleet/backups")
	for _, secret := range []string{proxyPassword, filePassword, secretKey} {
		assert.NotContains(t, out.String(), secret)
	}
}
