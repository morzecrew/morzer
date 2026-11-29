//go:build docker

package suite

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/dockerlab"
)

// RFC 0064 on real Compose: the env file morzer writes reaches the container
// byte for byte, a restart keeps the old value, and a re-create takes the new
// one (decisions 4 and 13).
func TestComposeDeliversAnEnvSecretByteForByte(t *testing.T) {
	dockerlab.Require(t)
	dockerlab.Pull(t, dockerlab.ImageBusybox)
	ctx := context.Background()
	rt := compose.New(infraexec.New())

	envFile := filepath.Join(t.TempDir(), "app.env")
	write := func(value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", value)+"\n"), 0o600))
	}
	cfg := dockerlab.Project(t, fmt.Sprintf(`
services:
  app:
    image: %s
    command: ["sleep", "3600"]
    env_file: ${DEMO_ENV_FILE_APP}
`, dockerlab.ImageBusybox))
	cfg.Env = map[string]string{"DEMO_ENV_FILE_APP": envFile}
	read := func() string {
		t.Helper()
		out, err := exec.CommandContext(ctx, "docker", "compose", "--project-name", cfg.Options["project"],
			"--project-directory", cfg.WorkingDir, "--file", cfg.Files[0],
			"exec", "-T", "app", "printenv", "PW").Output()
		require.NoError(t, err)
		return strings.TrimSuffix(string(out), "\n")
	}

	value := `a$HOME'b"c\d \n #x  `
	write(value)
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	assert.Equal(t, value, read(), "the value did not reach the container as written")

	write("changed")
	require.NoError(t, rt.Restart(ctx, cfg, []string{"app"}))
	assert.Equal(t, value, read(), "a restart re-read the env file; the re-create would be needless")

	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Services: []string{"app"}, ForceRecreate: true, Wait: true}))
	assert.Equal(t, "changed", read(), "a re-create kept the old environment")
}
