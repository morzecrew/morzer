package quadlet

import (
	"context"
	"crypto/sha256"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// stagingRun answers the generator's dry run with stdout, and keeps what was
// staged for it to read.
type stagingRun struct {
	stdout string
	staged map[string]string
}

func (s *stagingRun) Run(_ context.Context, cmd exec.Command) (exec.Result, error) {
	for _, kv := range cmd.Env {
		dir, ok := strings.CutPrefix(kv, "QUADLET_UNIT_DIRS=")
		if !ok {
			continue
		}
		s.staged = map[string]string{}
		_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				data, _ := os.ReadFile(path)
				rel, _ := filepath.Rel(dir, path)
				s.staged[rel] = string(data)
			}
			return nil
		})
	}
	return exec.Result{Stdout: s.stdout}, nil
}

func (*stagingRun) Look(name string) (string, error) { return name, nil }

// The dry run sees the drop-in that names the env file, so the command it
// prints is the one Podman runs (RFC 0067, .telltale/specs/0067-env-secret-delivery-checked-against-the-runtime/phases/p1.yaml).
func TestTheDryRunSeesTheEnvFileDropIn(t *testing.T) {
	b := bundle{product: "demo", units: []unitFile{
		{name: "demo-app.container", kind: kindContainer, service: "app", text: []byte("[Container]\n")},
		{name: "demo-db.container", kind: kindContainer, service: "db", text: []byte("[Container]\n")},
	}}
	run := &stagingRun{stdout: "---demo-app.service---\n---demo-db.service---\n"}
	r := &Runtime{runner: run, generator: "generator"}

	_, err := r.generateWith(context.Background(), b, map[string]string{"app": "/run/demo/env/app.env"})
	require.NoError(t, err)
	assert.Equal(t, "[Container]\nEnvironmentFile=/run/demo/env/app.env\n",
		run.staged[filepath.Join("demo-app.container.d", envDropIn)])
	assert.NotContains(t, run.staged, filepath.Join("demo-db.container.d", envDropIn))
}

// What each container gets, resolved as Podman resolves it: env files in
// order, the later winning, then every --env over them; a bare name is
// Podman's own environment. Measured on Podman 6.1.1.
func TestTheEnvironmentIsResolvedAsPodmanResolvesIt(t *testing.T) {
	dir := t.TempDir()
	vendor := filepath.Join(dir, "vendor.env")
	managed := filepath.Join(dir, "app.env")
	require.NoError(t, os.WriteFile(vendor, []byte("# defaults\nPW=from-vendor\nLEVEL=debug\nFWD\n"), 0o600))
	require.NoError(t, os.WriteFile(managed, []byte("PW=the-secret\nTOKEN=t0k\n"), 0o600))
	stdout := "---demo-app.service---\n[Service]\n" +
		`ExecStart=/usr/bin/podman run --name systemd-%N --env TOKEN=override --env "Q=a\x20b" --env BARE ` +
		"--env-file " + vendor + " --env-file " + managed + " busybox\n" +
		"---demo-db.service---\n[Service]\nExecStart=/usr/bin/podman run --name systemd-%N busybox\n"
	units := []unitFile{
		{name: "demo-app.container", kind: kindContainer, service: "app"},
		{name: "demo-db.container", kind: kindContainer, service: "db"},
	}

	env := environmentOf(stdout, units)
	got := map[string]ports.ResolvedVariable{}
	for _, v := range env["app"] {
		got[v.Name] = v
	}
	assert.Equal(t, sha256.Sum256([]byte("the-secret")), got["PW"].Digest, "the later env file wins")
	assert.Equal(t, sha256.Sum256([]byte("override")), got["TOKEN"].Digest, "--env wins over every env file")
	assert.Equal(t, sha256.Sum256([]byte("a b")), got["Q"].Digest, "escapes are undone")
	assert.Equal(t, sha256.Sum256([]byte("debug")), got["LEVEL"].Digest)
	assert.True(t, got["BARE"].Bare)
	assert.True(t, got["FWD"].Bare, "a name alone in an env file is Podman's own environment")
	assert.Empty(t, env["db"])
}

// The words after the image are the container's command, which the generator
// writes last from Exec=; an `--env` there is the app's argument, not
// Podman's option (#471, measured on Podman 6.1.1).
func TestTheContainersCommandIsNotReadAsPodmansOptions(t *testing.T) {
	dir := t.TempDir()
	managed := filepath.Join(dir, "app.env")
	require.NoError(t, os.WriteFile(managed, []byte("PW=the-secret\n"), 0o600))
	stdout := "---demo-app.service---\n[Service]\n" +
		"ExecStart=/usr/bin/podman run --name systemd-%N -d --env-file " + managed +
		` docker.io/library/busybox:latest sh -c "echo\x20hi" --env PW=wrong` + "\n"
	text := []byte("[Container]\nImage=docker.io/library/busybox:latest\nExec=sh -c \"echo hi\" --env PW=wrong\n")
	entries, err := parseUnit("demo-app.container", text)
	require.NoError(t, err)
	units := []unitFile{{name: "demo-app.container", kind: kindContainer, service: "app", text: text, entries: entries}}

	got := environmentOf(stdout, units)["app"]
	require.Len(t, got, 1)
	assert.Equal(t, sha256.Sum256([]byte("the-secret")), got[0].Digest, "an app argument was read as --env")
}

// Podman's parser takes every spelling of --env, short and clustered ones
// included; each sets the variable over the env file (#471, measured on
// Podman 6.1.1).
func TestEverySpellingOfEnvIsRead(t *testing.T) {
	for spelling, want := range map[string]string{
		"-e PW=x":         "x",
		"-ePW=x":          "x",
		"-e=PW=x":         "x",
		"--env=PW=x":      "x",
		"-ie PW=x":        "x",
		"-iePW=x":         "x",
		"-ti -e PW":       "",
		"-u 1000 -e PW=x": "x",
		"-l a=b -i":       "the-secret",
	} {
		t.Run(spelling, func(t *testing.T) {
			dir := t.TempDir()
			managed := filepath.Join(dir, "app.env")
			require.NoError(t, os.WriteFile(managed, []byte("PW=the-secret\n"), 0o600))
			stdout := "---demo-app.service---\n" +
				"ExecStart=/usr/bin/podman run -d " + spelling + " --env-file " + managed + " busybox\n"
			got := environmentOf(stdout, []unitFile{{name: "demo-app.container", kind: kindContainer, service: "app"}})["app"]
			require.Len(t, got, 1)
			if want == "" {
				assert.True(t, got[0].Bare, "a bare -e name is Podman's own environment")
				return
			}
			assert.Equal(t, sha256.Sum256([]byte(want)), got[0].Digest)
		})
	}
}

// Podman strips leading spaces and tabs from an env file's line, and keeps
// the rest of the name as written (#471, measured on Podman 6.1.1).
func TestAnEnvFileLineIsReadAsPodmanReadsIt(t *testing.T) {
	path := filepath.Join(t.TempDir(), "e.env")
	require.NoError(t, os.WriteFile(path, []byte(" PW=lead\n\tTAB=tab\nTR =trail\n  # comment\n"), 0o600))
	values := map[string]*string{}
	readEnvFile(path, values)
	require.Contains(t, values, "PW")
	assert.Equal(t, "lead", *values["PW"])
	require.Contains(t, values, "TAB")
	assert.Contains(t, values, "TR ", "a space before the = is part of the name")
	assert.Len(t, values, 3)
}
