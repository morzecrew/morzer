package suite

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0064: a secret a stock image reads from its environment alone reaches it
// through an env file per service, rendered beside the secret files.

// onEnvRelease is an installation of a release that gives db_password to app
// and db as DB_PASSWORD, and the optional smtp_password to app as
// SMTP_PASSWORD.
func onEnvRelease(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	patchManifest(t, h.Release.Root, `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.SecretEnvMinManagerVersion+`"`)
	path := filepath.Join(h.Release.Root, "secrets.schema.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)
	schema := strings.Replace(string(raw), "    services: [app, db]\n",
		"    services: [app, db]\n    env: DB_PASSWORD\n", 1)
	schema = strings.Replace(schema, "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n", 1)
	require.NoError(t, os.WriteFile(path, []byte(schema), 0o644))
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	return h
}

func (h *harness) renderEnv(t *testing.T) error {
	t.Helper()
	schema, err := release.LoadSecretSchema(h.Release)
	require.NoError(t, err)
	_, err = h.Deps.RenderSecrets(context.Background(), schema)
	return err
}

func TestEachServiceGetsAnEnvFileOfTheSecretsItTakes(t *testing.T) {
	ctx := context.Background()
	h := onEnvRelease(t)
	require.NoError(t, h.Secrets.Set(ctx, "db_password", domain.NewSecret(`p$w'd"\x`)))
	stray := filepath.Join(h.Deps.Paths.EnvDir(), "gone.env")
	require.NoError(t, os.MkdirAll(h.Deps.Paths.EnvDir(), 0o700))
	require.NoError(t, os.WriteFile(stray, []byte("OLD=1\n"), 0o400))

	require.NoError(t, h.renderEnv(t))
	app, err := os.ReadFile(envFile(t, h, "app"))
	require.NoError(t, err)
	const dbLine = `DB_PASSWORD="p\$w'd\"\\x"` + "\n" // the Compose form, escaped and quoted
	assert.Equal(t, dbLine, string(app),
		"an unset optional secret has no line, so the image's own default applies")
	db, err := os.ReadFile(envFile(t, h, "db"))
	require.NoError(t, err)
	assert.Equal(t, dbLine, string(db))
	info, err := os.Stat(envFile(t, h, "app"))
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())
	assert.NoFileExists(t, stray, "a file no service takes stayed on the tmpfs")

	require.NoError(t, h.Secrets.Set(ctx, "smtp_password", domain.NewSecret("mail-secret")))
	require.NoError(t, h.renderEnv(t))
	app, err = os.ReadFile(envFile(t, h, "app"))
	require.NoError(t, err)
	assert.Equal(t, dbLine+`SMTP_PASSWORD="mail-secret"`+"\n", string(app), "one line per secret, sorted")

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	cfg, err := h.Deps.RuntimeConfigFor(h.Release, inst)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		"app": envFile(t, h, "app"), "db": envFile(t, h, "db"),
	}, cfg.EnvFiles)
	assert.Equal(t, envFile(t, h, "app"), cfg.Env["DEMO_ENV_FILE_APP"])
	assert.Equal(t, map[string][]string{"app": {"DB_PASSWORD", "SMTP_PASSWORD"}, "db": {"DB_PASSWORD"}},
		cfg.EnvFileVariables, "the names each env file sets, which the Quadlet hash takes")
	for k, v := range cfg.Env {
		assert.NotContains(t, v, "mail-secret", "%s carries a secret value", k)
	}
}

// The services a secret's declaration names are what the runtime is told
// reads one (RFC 0074 decision 20).
func TestTheConfigurationNamesTheServicesThatReadASecret(t *testing.T) {
	h := newHarness(t)
	h.install()
	inst, err := h.Deps.State.LoadInstallation(context.Background())
	require.NoError(t, err)
	cfg, err := h.Deps.RuntimeConfigFor(h.Release, inst)
	require.NoError(t, err)
	assert.Equal(t, []string{"app", "db"}, cfg.SecretReaders)
	assert.False(t, cfg.AllReadSecrets)
	assert.True(t, cfg.ReadsSecret("db"))
	assert.False(t, cfg.ReadsSecret("proxy"))
	for name, spec := range h.Release.Manifest.Images {
		assert.Equal(t, spec.Ref, cfg.Images[name], name)
	}
	assert.NotEmpty(t, cfg.Images)
}

func TestAnEnvValueThatCannotBeOneLineIsRefusedAtRender(t *testing.T) {
	ctx := context.Background()
	h := onEnvRelease(t)
	require.NoError(t, h.Secrets.Set(ctx, "db_password", domain.NewSecret("first\nsecond")))
	err := h.renderEnv(t)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "db_password")
	assert.NotContains(t, err.Error(), "second", "the value reached the message")
	assert.NoFileExists(t, envFile(t, h, "app"))
}

// A restarted container keeps the environment it was created with, so a
// service that takes a secret as a variable is re-created instead, and the
// rest restart as before (RFC 0064 decision 4).
func TestAServiceTakingAnEnvSecretIsRecreatedNotRestarted(t *testing.T) {
	h := newHarness(t)
	h.install()
	cfg := ports.RuntimeConfig{EnvFiles: map[string]string{"app": "/run/demo/env/app.env"}}
	h.Runtime.ValidateResult.Services = []string{"app", "db"}

	require.NoError(t, h.Deps.RestartServices(context.Background(), cfg, []string{"app", "db"}))
	require.Len(t, h.Runtime.UpOptions, 1)
	assert.Equal(t, ports.UpOptions{Services: []string{"app"}, ForceRecreate: true}, h.Runtime.UpOptions[0])
	assert.Contains(t, h.Runtime.Calls, "Restart:db")
	assert.NotContains(t, h.Runtime.Calls, "Restart:app,db")
}

// The value in an env file is the secret's own, so the support bundle and the
// container logs it collects hold none of it, whatever the image logs of its
// environment (RFC 0064 decision 5).
func TestAnEnvSecretStaysOutOfTheSupportBundle(t *testing.T) {
	h := onEnvRelease(t)
	holdSecret(h)
	require.NoError(t, h.renderEnv(t))
	app, err := os.ReadFile(envFile(t, h, "app"))
	require.NoError(t, err)
	require.Contains(t, string(app), leaked, "the env file does not hold the value the test looks for")

	h.Runtime.LogOutput = "app-1| environment: DB_PASSWORD=" + leaked + "\n"
	report, err := ops.SupportBundle(context.Background(), h.Deps, ops.SupportOptions{Dir: t.TempDir()})
	require.NoError(t, err)
	entries := archiveEntries(t, report.Path)
	require.NotEmpty(t, entries)
	for name, body := range entries {
		assert.NotContainsf(t, body, leaked, "%s carries the value of a secret delivered as a variable", name)
	}
}

func envFile(t *testing.T, h *harness, service string) string {
	t.Helper()
	path, err := h.Deps.Paths.EnvFile(service)
	require.NoError(t, err)
	return path
}

// The fake stands in for Compose unless told otherwise, so it writes the line
// each real adapter writes for its runtime; a fake that wrote Podman's form for
// Compose would bless a file Compose interpolates (#464).
func TestTheFakeWritesEachRuntimesEnvFileLine(t *testing.T) {
	const value = `a$HOME'b"c\d`
	assert.Equal(t, compose.New(nil).EnvFileLine("PW", value), fakes.NewRuntime().EnvFileLine("PW", value))
	podman := fakes.NewRuntime()
	podman.RuntimeName = quadlet.Name
	assert.Equal(t, quadlet.New(nil).EnvFileLine("PW", value), podman.EnvFileLine("PW", value))
}
