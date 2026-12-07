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

// Until P3 nothing runs a service: each method says so rather than doing part
// of it.
func TestLaunchdRunsNothingYet(t *testing.T) {
	r, ctx, cfg := launchd.New(), context.Background(), ports.RuntimeConfig{}
	_, validate := r.Validate(ctx, cfg)
	_, oneShot := r.RunOneShot(ctx, cfg, "x", ports.RunOptions{})
	_, exec := r.Exec(ctx, cfg, "x", nil)
	_, interactive := r.ExecInteractive(ctx, cfg, "x", nil, ports.ExecIO{})
	_, status := r.Status(ctx, cfg)
	_, logs := r.Logs(ctx, cfg, ports.LogOptions{})
	_, stats := r.Stats(ctx, cfg)
	for _, err := range []error{
		validate, r.Pull(ctx, cfg, nil), r.Up(ctx, cfg, ports.UpOptions{}), r.Down(ctx, cfg, ports.DownOptions{}),
		r.Restart(ctx, cfg, nil), r.Stop(ctx, cfg, nil, 0), r.Start(ctx, cfg, nil),
		oneShot, exec, interactive, status, logs, stats,
	} {
		require.ErrorIs(t, err, domain.ErrUnsupported)
	}
}
