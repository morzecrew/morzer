//go:build podman

package suite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0067 on real Quadlet: a unit's `PodmanArgs=--env` sets the variable over
// the env file. No static check reads PodmanArgs, and Podman hands the
// container that value; the check, reading the command the generator prints,
// refuses it.
func TestQuadletResolutionCatchesAValueSetOverTheEnvFile(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	const secret = "real-podman-secret-0067"
	store := fakes.NewSecretStore()
	store.Seed(map[string]string{"db_password": secret})
	deps := &ops.Deps{Secrets: store}
	schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
		{Name: "db_password", Required: true, Services: []string{"app"}, Env: "PW"},
	}}

	for name, extra := range map[string]string{
		"no override":      "",
		"PodmanArgs":       "PodmanArgs=--env PW=from-podman-args\n",
		"PodmanArgs short": "PodmanArgs=-ie PW=from-podman-args\n",
		"an app argument":  "",
	} {
		t.Run(name, func(t *testing.T) {
			exec := `sh -c "while true; do sleep 1; done"`
			if name == "an app argument" {
				exec = `sh -c "while true; do sleep 1; done" --env PW=an-app-argument`
			}
			rt, cfg := quadletProject(t, map[string]string{
				"app.container": fmt.Sprintf("[Container]\nImage=%s\nRunInit=true\nExec=%s\n%s",
					quadletBusybox, exec, extra),
			})
			envFile := filepath.Join(t.TempDir(), "app.env")
			require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", secret)+"\n"), 0o600))
			cfg.EnvFiles = map[string]string{"app": envFile}
			cfg.EnvFileVariables = map[string][]string{"app": {"PW"}}

			rendered, err := rt.Validate(ctx, cfg)
			require.NoError(t, err)
			err = deps.CheckEnvDelivery(ctx, schema, rendered)
			if extra == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "app gets PW with another value than secret db_password")

			// What the check refused is what Podman does: the container
			// would have run on the unit's value, not the secret.
			require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
			res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$PW"`})
			require.NoError(t, err)
			assert.Equal(t, "from-podman-args", res.Stdout)
		})
	}
}
