package launchd_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

func TestLaunchdRunsOnAMacAlone(t *testing.T) {
	r := launchd.New()
	assert.Equal(t, launchd.Name, r.Name())
	assert.Equal(t, []domain.Platform{domain.PlatformDarwin}, r.Platforms())
}

// Its files are read as P3's deployment will read them: a service names its
// user, and the files need the manager that reads them.
func TestLaunchdReadsItsServiceFiles(t *testing.T) {
	root := t.TempDir()
	write := func(name, data string) {
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(data), 0o644))
	}
	write("services.yaml", "services:\n  xray: {program: {image: xray, path: xray}, user: proxy}\n")
	read, err := launchd.New().ReadBundle("demo", root, []string{"services.yaml"})
	require.NoError(t, err)
	assert.Equal(t, []string{"xray"}, read.Services)
	assert.Equal(t, []string{"xray"}, read.Payloads)
	assert.Equal(t, domain.NativeRuntimesMinManagerVersion, read.MinManagerVersion)

	write("root.yaml", "services:\n  xray: {program: {image: xray, path: xray}}\n")
	_, err = launchd.New().ReadBundle("demo", root, []string{"root.yaml"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "user is required")
}

// There is no container to enter, so Exec and ExecInteractive say so.
func TestLaunchdHasNoContainerToEnter(t *testing.T) {
	r, ctx, cfg := launchd.New(), context.Background(), ports.RuntimeConfig{}
	_, err := r.Exec(ctx, cfg, "x", nil)
	require.ErrorIs(t, err, domain.ErrUnsupported)
	_, err = r.ExecInteractive(ctx, cfg, "x", nil, ports.ExecIO{})
	require.ErrorIs(t, err, domain.ErrUnsupported)
}
