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
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"Validate", func() error { _, err := r.Validate(ctx, cfg); return err }},
		{"Pull", func() error { return r.Pull(ctx, cfg, nil) }},
		{"Up", func() error { return r.Up(ctx, cfg, ports.UpOptions{}) }},
		{"Down", func() error { return r.Down(ctx, cfg, ports.DownOptions{}) }},
		{"Restart", func() error { return r.Restart(ctx, cfg, nil) }},
		{"Stop", func() error { return r.Stop(ctx, cfg, nil, 0) }},
		{"Start", func() error { return r.Start(ctx, cfg, nil) }},
		{"RunOneShot", func() error { _, err := r.RunOneShot(ctx, cfg, "x", ports.RunOptions{}); return err }},
		{"Exec", func() error { _, err := r.Exec(ctx, cfg, "x", nil); return err }},
		{"ExecInteractive", func() error { _, err := r.ExecInteractive(ctx, cfg, "x", nil, ports.ExecIO{}); return err }},
		{"Status", func() error { _, err := r.Status(ctx, cfg); return err }},
		{"Logs", func() error { _, err := r.Logs(ctx, cfg, ports.LogOptions{}); return err }},
		{"Stats", func() error { _, err := r.Stats(ctx, cfg); return err }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.ErrorIs(t, tc.call(), domain.ErrUnsupported)
		})
	}
}
