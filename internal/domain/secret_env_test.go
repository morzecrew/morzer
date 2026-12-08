package domain_test

import (
	"path/filepath"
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
		"a service that climbs out":     "  - name: a\n    env: USER_PASSWORD\n    services: [\"../../etc/foo\"]\n",
		"a service that is a dot":       "  - name: a\n    env: USER_PASSWORD\n    services: [\".\"]\n",
		"an alphabet with a line feed": "  - name: a\n    env: USER_PASSWORD\n    services: [app]\n" +
			"    generator: {kind: password, length: 32, alphabet: \"abcdefgh\\n\"}\n",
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

// The env file is named after its service, so a name that is not one path
// segment would put it outside the env directory (#464).
func TestAnEnvFileIsNeverBuiltOutsideItsDirectory(t *testing.T) {
	paths := domain.PathsUnder(t.TempDir(), "demo")
	for _, service := range []string{"../../etc/foo", "..", ".", "", "a/b", `a\b`} {
		_, err := paths.EnvFile(service)
		assert.Error(t, err, "%q", service)
	}
	got, err := paths.EnvFile("app")
	require.NoError(t, err)
	assert.Equal(t, filepath.Join(paths.EnvDir(), "app.env"), got)
}

// RFC 0074 decision 20: a service a declaration names reads a rendered secret,
// and one that names none could be read by any.
func TestTheReadersOfASecretAreTheServicesItsDeclarationsName(t *testing.T) {
	s, err := envSchema(t, "  - name: a\n    env: A\n    services: [worker, app]\n"+
		"  - name: b\n    services: [app, db]\n")
	require.NoError(t, err)
	readers, all := s.Readers()
	assert.Equal(t, []string{"app", "db", "worker"}, readers)
	assert.False(t, all)

	s, err = envSchema(t, "  - name: a\n    services: [app]\n  - name: b\n")
	require.NoError(t, err)
	readers, all = s.Readers()
	assert.Equal(t, []string{"app"}, readers)
	assert.True(t, all, "a declaration naming no service")

	readers, all = domain.SecretSchema{}.Readers()
	assert.Empty(t, readers)
	assert.False(t, all)
}
