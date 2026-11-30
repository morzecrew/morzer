//go:build docker

package suite

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/domain"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/test/dockerlab"
	"github.com/morzecrew/morzer/test/fakes"
)

// envDelivery is a check over one secret, db_password, delivered to app as
// PW, whatever the release's files look like to `release verify`.
func envDelivery(t *testing.T, secret string) (*ops.Deps, domain.SecretSchema) {
	t.Helper()
	store := fakes.NewSecretStore()
	store.Seed(map[string]string{"db_password": secret})
	return &ops.Deps{Secrets: store}, domain.SecretSchema{Secrets: []domain.SecretDeclaration{
		{Name: "db_password", Required: true, Services: []string{"app"}, Env: "PW"},
	}}
}

// RFC 0067 on real Compose: the check reads what `compose config` resolves,
// so an `environment:` entry set over the env file is refused, and the
// secret's value is nowhere in what Validate returns.
func TestComposeResolutionCatchesAValueSetOverTheEnvFile(t *testing.T) {
	dockerlab.Require(t)
	ctx := context.Background()
	const secret = "real-compose-$ecret-$$-0067"
	rt := compose.New(infraexec.New())
	envFile := filepath.Join(t.TempDir(), "app.env")
	require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", secret)+"\n"), 0o600))
	deps, schema := envDelivery(t, secret)

	for name, extra := range map[string]string{"no override": "", "an environment entry": "    environment: {PW: from-compose}\n"} {
		t.Run(name, func(t *testing.T) {
			cfg := dockerlab.Project(t, fmt.Sprintf(`
services:
  app:
    image: %s
    env_file: ${DEMO_ENV_FILE_APP}
%s`, dockerlab.ImageBusybox, extra))
			cfg.Env = map[string]string{"DEMO_ENV_FILE_APP": envFile}
			cfg.EnvFiles = map[string]string{"app": envFile}
			cfg.EnvFileVariables = map[string][]string{"app": {"PW"}}

			rendered, err := rt.Validate(ctx, cfg)
			require.NoError(t, err)
			assert.NotContains(t, string(rendered.Config), secret, "a delivered secret left the adapter")

			err = deps.CheckEnvDelivery(ctx, schema, rendered)
			if extra == "" {
				require.NoError(t, err)
				return
			}
			require.Error(t, err)
			assert.Contains(t, err.Error(), "app gets PW with another value than secret db_password")
			assert.NotContains(t, err.Error(), secret)
		})
	}
}
