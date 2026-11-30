package suite

import (
	"context"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// RFC 0067: a variable an `env` secret delivers is checked in the runtime's
// own resolution before anything starts, whatever the files look like to
// `release verify`.

func strp(s string) *string { return &s }

// TestAnApplyRefusesAVariableSetOverItsEnvSecret. The configuration sets
// DB_PASSWORD over app's env file, as an `environment:` entry the static
// checks missed would: nothing starts, and the refusal names the service, the
// variable and the secret, and no value.
func TestAnApplyRefusesAVariableSetOverItsEnvSecret(t *testing.T) {
	for name, tc := range map[string]struct {
		override *string
		says     string
	}{
		"another value": {strp("from-the-compose-file"), "app gets DB_PASSWORD with another value than secret db_password"},
		"a bare name":   {nil, "app takes DB_PASSWORD from the runtime's own environment, not from secret db_password"},
	} {
		override := tc.override
		t.Run(name, func(t *testing.T) {
			h := onEnvRelease(t)
			holdSecret(h)
			h.Runtime.EnvOverrides = map[string]map[string]*string{"app": {"DB_PASSWORD": override}}

			_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
			require.Error(t, err, "a service would have started without its secret")
			assert.ErrorIs(t, err, domain.ErrValidation)
			msg := err.Error()
			assert.Contains(t, msg, "app")
			assert.Contains(t, msg, "DB_PASSWORD")
			assert.Contains(t, msg, tc.says)
			assert.NotContains(t, msg, leaked)
			assert.NotContains(t, msg, "from-the-compose-file")
			assert.NotContains(t, h.Runtime.Calls, "Up", "something started before the check")
		})
	}
}

// TestAnApplyWhoseEnvSecretsArriveStarts. With nothing set over the env file
// the check passes, and an optional secret that is unset, which delivers
// nothing, is not counted against it.
func TestAnApplyWhoseEnvSecretsArriveStarts(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Contains(t, h.Runtime.Calls, "Up")
}

// TestAServiceTheConfigurationDoesNotRunIsNotChecked: one behind an inactive
// profile has no resolved environment and nothing to receive.
func TestAServiceTheConfigurationDoesNotRunIsNotChecked(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	h.Runtime.ValidateResult.Services = []string{"app"}
	h.Runtime.EnvOverrides = map[string]map[string]*string{"app": {}}
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err, "db is not in the configuration, so it has nothing to receive")
}

// TestARecreateRefusesAVariableSetOverItsEnvSecret: a re-create after a
// change validates once and refuses before anything is re-created.
func TestARecreateRefusesAVariableSetOverItsEnvSecret(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	h.Runtime.EnvOverrides = map[string]map[string]*string{"db": {"DB_PASSWORD": strp("other")}}
	h.Runtime.Calls = nil

	_, err = ops.Restart(context.Background(), h.Deps, ops.RestartOptions{Services: []string{"db"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db gets DB_PASSWORD with another value than secret db_password")
	assert.NotContains(t, h.Runtime.Calls, "Up")
}

// TestDoctorReportsAVariableSetOverItsEnvSecret.
func TestDoctorReportsAVariableSetOverItsEnvSecret(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	assert.Equal(t, string(events.CheckOK), findCheck(t, report, "secrets.env-delivered").Status)

	h.Runtime.EnvOverrides = map[string]map[string]*string{"app": {"DB_PASSWORD": strp("other")}}
	report, err = ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "secrets.env-delivered")
	assert.Equal(t, string(events.CheckFail), check.Status)
	assert.Contains(t, check.Message, "DB_PASSWORD")
	assert.NotContains(t, check.Message, leaked)
}

// TestARefusedDeliveryLeavesNoValueAnywhere: after a refusal, neither the
// error, the journal nor a support bundle holds the secret's value or the one
// set over it.
func TestARefusedDeliveryLeavesNoValueAnywhere(t *testing.T) {
	const over = "value-set-over-the-env-file-0067"
	h := onEnvRelease(t)
	holdSecret(h)
	h.Runtime.EnvOverrides = map[string]map[string]*string{"app": {"DB_PASSWORD": strp(over)}}

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), leaked)
	assert.NotContains(t, err.Error(), over)

	report, err := ops.SupportBundle(context.Background(), h.Deps, ops.SupportOptions{Dir: t.TempDir()})
	require.NoError(t, err)
	entries := archiveEntries(t, report.Path)
	require.NotEmpty(t, entries)
	journaled := false
	for name, body := range entries {
		assert.NotContainsf(t, body, leaked, "%s carries the secret", name)
		assert.NotContainsf(t, body, over, "%s carries the value set over it", name)
		journaled = journaled || strings.Contains(body, "DB_PASSWORD")
	}
	assert.True(t, journaled, "the refusal is not in the bundle's journal, so the scan proved nothing")
}

// TestASecretOnlyConfigApplyRefusesAVariableSetOverItsEnvSecret: the change
// re-creates the services that take the secret, so it is checked first, and
// nothing is re-created when the runtime would hand app something else.
func TestASecretOnlyConfigApplyRefusesAVariableSetOverItsEnvSecret(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	h.setHookEnv()
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	ups := len(h.Runtime.UpOptions)
	h.Runtime.EnvOverrides = map[string]map[string]*string{"app": {"DB_PASSWORD": strp("set-over-it")}}

	_, err = configApply(t, h, "secrets:\n  db_password: a-new-db-password-value\n", ops.Options{})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "app gets DB_PASSWORD")
	assert.Len(t, h.Runtime.UpOptions, ups, "a service was re-created without its secret")
	got, _ := storedSecret(t, h, "db_password")
	assert.Equal(t, leaked, got, "the refused change was kept")
}

// TestDoctorFailsWhenTheRuntimeRefusesTheConfiguration: a validation refusal,
// such as a unit's Environment= naming a delivered variable, is a failure;
// a runtime that cannot answer is only a warning (#471).
func TestDoctorFailsWhenTheRuntimeRefusesTheConfiguration(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	for want, failure := range map[events.CheckStatus]error{
		events.CheckFail: domain.ValidationError(nil, "a unit sets DB_PASSWORD over its env file"),
		events.CheckWarn: domain.RuntimeError(nil, "cannot connect to the Docker daemon"),
	} {
		h.Runtime.Fail = map[string]error{"Validate": failure}
		report, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		assert.Equal(t, string(want), findCheck(t, report, "secrets.env-delivered").Status, "%v", failure)
	}
}

// TestARecreateRefusesARequiredEnvSecretWithNoValue: after `secret remove
// --force` nothing is rendered, so the env file still holds the old value;
// re-creating a service on it hands out a value the store no longer has
// (#471).
func TestARecreateRefusesARequiredEnvSecretWithNoValue(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	require.NoError(t, h.Secrets.Remove(context.Background(), "db_password"))
	h.Runtime.Calls = nil

	_, err = ops.Restart(context.Background(), h.Deps, ops.RestartOptions{Services: []string{"db"}})
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(),
		"db would get DB_PASSWORD from a stale env file: secret db_password is required and has no value")
	assert.Equal(t, "store a value with `morzer secret set db_password`", domain.AsError(err).Hint)
	assert.NotContains(t, h.Runtime.Calls, "Up")
}
