package domain_test

import (
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// RFC 0064: a secret a stock image reads from its environment alone.

func envSchema(t *testing.T, body string) (domain.SecretSchema, error) {
	t.Helper()
	var s domain.SecretSchema
	require.NoError(t, yaml.UnmarshalWithOptions([]byte("secrets:\n"+body), &s, yaml.Strict()))
	return s, s.Validate()
}

func TestASecretDeclaresTheVariableItsServicesGetItAs(t *testing.T) {
	s, err := envSchema(t, "  - name: admin_password\n    env: USER_PASSWORD\n    services: [app, worker]\n"+
		"  - name: api_token\n    env: API_TOKEN\n    services: [app]\n  - name: tls_key\n    services: [app]\n")
	require.NoError(t, err)
	assert.True(t, s.DeclaresEnv())

	byService := s.EnvByService()
	require.Len(t, byService["app"], 2)
	assert.Equal(t, "API_TOKEN", byService["app"][0].Env, "lines are sorted by variable")
	assert.Equal(t, "USER_PASSWORD", byService["app"][1].Env)
	require.Len(t, byService["worker"], 1)
	assert.NotContains(t, byService, "tls_key")
}

func TestAnEnvDeclarationIsRefusedWhereNoFileCouldHoldIt(t *testing.T) {
	for name, body := range map[string]string{
		"a name that is not a variable": "  - name: a\n    env: 1PASSWORD\n    services: [app]\n",
		"a name with a dash":            "  - name: a\n    env: USER-PASSWORD\n    services: [app]\n",
		"no service to deliver it to":   "  - name: a\n    env: USER_PASSWORD\n",
		"one variable twice for one service": "  - name: a\n    env: PASSWORD\n    services: [app]\n" +
			"  - name: b\n    env: PASSWORD\n    services: [db, app]\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := envSchema(t, body)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "env")
		})
	}

	_, err := envSchema(t, "  - name: a\n    env: PASSWORD\n    services: [app]\n"+
		"  - name: b\n    env: PASSWORD\n    services: [db]\n")
	assert.NoError(t, err, "one variable for two different services is two env files")
}

func TestAnEnvValueMustFitOnOneLine(t *testing.T) {
	for _, v := range []string{"a\nb", "a\rb", "a\x00b"} {
		assert.Error(t, domain.CheckEnvValue("admin_password", v), "%q was accepted", v)
	}
	assert.NoError(t, domain.CheckEnvValue("admin_password", `a$HOME'b"c\d`))
}
