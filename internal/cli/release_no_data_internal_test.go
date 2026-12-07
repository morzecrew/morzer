package cli

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// A named volume the files define is data, so `release verify` refuses it
// beside `backup.data: none` on either runtime, with no Docker or Podman
// installed (RFC 0063 decision 6).
func TestVerifyRefusesANamedVolumeBesideNoData(t *testing.T) {
	root := t.TempDir()
	write := func(name, body string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), 0o600))
	}
	write("compose.yaml", "services:\n  app:\n    image: app\n    volumes: [uploads:/srv]\nvolumes:\n  uploads: {}\n")
	write("quadlet/demo-app.container", "[Container]\nImage=app\nVolume=cache:/var/cache\nVolume=%N:/data\nVolume=%h/conf:/etc/app\n")

	rel := domain.Release{Root: root, Manifest: domain.Manifest{
		Metadata: domain.Metadata{Name: "demo"},
		Runtimes: domain.Runtimes{
			"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}},
			"quadlet": {Files: []domain.RuntimeFile{{File: "quadlet/demo-app.container"}}},
		},
		Backup: domain.BackupSpec{Data: domain.BackupDataNone},
	}}
	runtimes := []ports.Runtime{compose.New(nil), quadlet.New(nil)}

	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, runtimes, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), `compose: the files define the named volume "uploads"`)
	assert.Contains(t, err.Error(), `quadlet: the files define the named volume "cache"`)
	assert.Contains(t, err.Error(), `quadlet: the files define the named volume "%N"`,
		"a specifier that expands to a unit name was taken for a path")
	assert.NotContains(t, err.Error(), "%h", "a specifier that expands to a path was taken for a volume")

	rel.Manifest.Backup.Data = ""
	_, err = checkRuntimeFiles(rel, domain.SecretSchema{}, runtimes, io.Discard)
	require.NoError(t, err, "a release that keeps data may define volumes")
}
