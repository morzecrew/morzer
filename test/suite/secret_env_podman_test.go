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

	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0064 on real Quadlet: morzer's drop-in names the env file, its value
// reaches the container byte for byte, and a restart, which runs a new
// container, takes a changed one (decisions 2, 4 and 13).
func TestQuadletDeliversAnEnvSecretByteForByte(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"app.container": fmt.Sprintf(`[Container]
Image=%s
RunInit=true
Exec=sh -c "while true; do sleep 1; done"
`, quadletBusybox),
	})
	envFile := filepath.Join(t.TempDir(), "app.env")
	write := func(value string) {
		t.Helper()
		require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", value)+"\n"), 0o600))
	}
	cfg.EnvFiles = map[string]string{"app": envFile}
	read := func() string {
		t.Helper()
		res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$PW"`})
		require.NoError(t, err)
		return res.Stdout
	}

	value := `a$HOME'b"c\d \n #x  `
	write(value)
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	assert.Equal(t, value, read(), "the value did not reach the container as written")

	write("changed")
	require.NoError(t, rt.Restart(ctx, cfg, []string{"app"}))
	assert.Equal(t, "changed", read(), "a restart kept the old environment")

	// A one-shot of the service, a migrate or a task, runs with it too (#464).
	res, err := rt.RunOneShot(ctx, cfg, "app", ports.RunOptions{Argv: []string{"sh", "-c", `printf %s "$PW"`}})
	require.NoError(t, err)
	assert.Equal(t, "changed", res.Stdout, "a one-shot ran without the service's env file")
}

// A release that starts giving a service an env secret changes what its
// container must run with, so Up re-creates it rather than leaving it on the
// old environment (#464).
func TestQuadletUpRecreatesAServiceThatGainsAnEnvFile(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"app.container": fmt.Sprintf(`[Container]
Image=%s
RunInit=true
Exec=sh -c "while true; do sleep 1; done"
`, quadletBusybox),
	})
	read := func() string {
		t.Helper()
		res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$PW"`})
		require.NoError(t, err)
		return res.Stdout
	}
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	require.Empty(t, read())

	envFile := filepath.Join(t.TempDir(), "app.env")
	require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", "now-set")+"\n"), 0o600))
	cfg.EnvFiles = map[string]string{"app": envFile}
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	assert.Equal(t, "now-set", read(), "Up left the service on the environment it had before the env file")
}

// A release that renames the variable a secret is delivered as changes what
// the container must run with, so Up re-creates it (#464).
func TestQuadletUpRecreatesAServiceWhoseEnvVariableIsRenamed(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"app.container": fmt.Sprintf(`[Container]
Image=%s
RunInit=true
Exec=sh -c "while true; do sleep 1; done"
`, quadletBusybox),
	})
	envFile := filepath.Join(t.TempDir(), "app.env")
	set := func(variable string) {
		t.Helper()
		require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine(variable, "the-value")+"\n"), 0o600))
		cfg.EnvFiles = map[string]string{"app": envFile}
		cfg.EnvFileVariables = map[string][]string{"app": {variable}}
	}
	read := func(variable string) string {
		t.Helper()
		res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$` + variable + `"`})
		require.NoError(t, err)
		return res.Stdout
	}
	set("PW")
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	require.Equal(t, "the-value", read("PW"))

	set("PASSWORD")
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	assert.Equal(t, "the-value", read("PASSWORD"), "Up left the service on the variable it was created with")
}

// Through Quadlet itself: a unit's own Environment= wins over the env file the
// manager's drop-in names, whatever their order, so the runtime refuses a unit
// that sets a variable an env secret delivers (#464).
func TestQuadletEnvironmentWinsOverTheEnvFile(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"app.container": fmt.Sprintf(`[Container]
Image=%s
RunInit=true
Exec=sh -c "while true; do sleep 1; done"
Environment=PW=from-unit
`, quadletBusybox),
	})
	envFile := filepath.Join(t.TempDir(), "app.env")
	require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", "from-env-file")+"\n"), 0o600))
	cfg.EnvFiles = map[string]string{"app": envFile}

	// Unrecorded as the env file's variable, the refusal does not fire, and
	// what Podman does with the two is on show.
	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}))
	res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$PW"`})
	require.NoError(t, err)
	assert.Equal(t, "from-unit", res.Stdout, "the env file won over Environment=; the refusal would be needless")

	cfg.EnvFileVariables = map[string][]string{"app": {"PW"}}
	err = rt.Up(ctx, cfg, ports.UpOptions{Wait: true})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "wins over the env file")
}

// An empty Environment= resets the list, as systemd's lists reset: a unit that
// sets a variable and then empties the list leaves the env file's value in
// force, so it is not refused (#464).
func TestQuadletAnEmptyEnvironmentResetsTheList(t *testing.T) {
	requirePodman(t)
	ctx := context.Background()
	pullPodman(t, quadletBusybox)
	rt, cfg := quadletProject(t, map[string]string{
		"app.container": fmt.Sprintf(`[Container]
Image=%s
RunInit=true
Exec=sh -c "while true; do sleep 1; done"
Environment=PW=from-unit
Environment=
`, quadletBusybox),
	})
	envFile := filepath.Join(t.TempDir(), "app.env")
	require.NoError(t, os.WriteFile(envFile, []byte(rt.EnvFileLine("PW", "from-env-file")+"\n"), 0o600))
	cfg.EnvFiles = map[string]string{"app": envFile}
	cfg.EnvFileVariables = map[string][]string{"app": {"PW"}}

	require.NoError(t, rt.Up(ctx, cfg, ports.UpOptions{Wait: true}), "a unit whose list was reset was refused")
	res, err := rt.Exec(ctx, cfg, "app", []string{"sh", "-c", `printf %s "$PW"`})
	require.NoError(t, err)
	assert.Equal(t, "from-env-file", res.Stdout, "the empty Environment= did not reset the list")
}
