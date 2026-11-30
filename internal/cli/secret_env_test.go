package cli

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/test/fakes"
)

// A value no env file can carry on one line is refused before it is stored,
// for a secret the release delivers as a variable (RFC 0064 decision 3).
func TestSettingAnEnvSecretRefusesAValueOnTwoLines(t *testing.T) {
	bundle := copiedBundle(t)
	for name, edit := range map[string][2]string{
		"manifest.yaml":       {`min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`},
		"secrets.schema.yaml": {"    services: [app, db]\n", "    services: [app, db]\n    env: DB_PASSWORD\n"},
	} {
		path := filepath.Join(bundle, name)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(raw), edit[0])
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), edit[0], edit[1], 1)), 0o600))
	}
	app, _ := restartAppAt(t, bundle)
	store, ok := app.Deps.Secrets.(*fakes.SecretStore)
	require.True(t, ok)

	for _, secret := range []string{"db_password", "session_key"} {
		app.Stream.In = strings.NewReader("first\nsecond")
		cmd := newSecretCommand(app)
		cmd.SetArgs([]string{"set", secret})
		cmd.SilenceUsage, cmd.SilenceErrors = true, true
		cmd.SetContext(context.Background())
		err := cmd.Execute()
		set, loadErr := store.Load(context.Background())
		require.NoError(t, loadErr)
		value, _ := set.Get(secret)
		if secret == "db_password" {
			require.Error(t, err)
			assert.Contains(t, err.Error(), "environment variable")
			assert.Equal(t, "a-stored-password", value.Reveal(), "the refused value was stored")
		} else {
			assert.Equal(t, "first\nsecond", value.Reveal(), "a file secret takes a value on two lines")
		}
	}
}

// A generator whose alphabet holds a line break makes values no env file can
// carry, so for an env secret it is refused before anything is generated
// (#464).
func TestGeneratingAnEnvSecretRefusesAnAlphabetWithALineBreak(t *testing.T) {
	bundle := copiedBundle(t)
	for name, edit := range map[string][2]string{
		"manifest.yaml":       {`min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`},
		"secrets.schema.yaml": {"    required: false\n    services: [app]\n", "    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n"},
	} {
		path := filepath.Join(bundle, name)
		raw, err := os.ReadFile(path)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(raw), edit[0], edit[1], 1)), 0o600))
	}
	app, _ := restartAppAt(t, bundle)
	store, ok := app.Deps.Secrets.(*fakes.SecretStore)
	require.True(t, ok)

	cmd := newSecretCommand(app)
	cmd.SetArgs([]string{"generate", "smtp_password", "--kind", "password", "--alphabet", "abcdefgh\n"})
	cmd.SilenceUsage, cmd.SilenceErrors = true, true
	cmd.SetContext(context.Background())
	err := cmd.Execute()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "environment variable")
	set, err := store.Load(context.Background())
	require.NoError(t, err)
	assert.NotContains(t, set.Names(), "smtp_password", "a value was generated from the refused alphabet")
}
