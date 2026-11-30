package release_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/release"
)

// derivingBundle is the example bundle with its configuration template
// calling call, under the floor the manifest is given.
func derivingBundle(t *testing.T, call, floor string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.CopyFS(dir, os.DirFS(filepath.Join("..", "..", "testdata", "bundle"))))
	tmpl := filepath.Join(dir, "templates", "application.yaml.tmpl")
	raw, err := os.ReadFile(tmpl)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(tmpl, append(raw, []byte("\nderived: "+call+"\n")...), 0o600))
	manifest := filepath.Join(dir, "manifest.yaml")
	m, err := os.ReadFile(manifest)
	require.NoError(t, err)
	m = []byte(strings.Replace(string(m), `min_manager_version: "0.0.0"`, `min_manager_version: "`+floor+`"`, 1))
	require.NoError(t, os.WriteFile(manifest, m, 0o600))
	return dir
}

// RFC 0065 decision 4: an older manager has none of the four functions and
// would fail at the render, partway through apply. The floor makes it refuse
// the bundle as too new instead, and loading checks it, so release verify and
// every manager that has the functions refuse a bundle that does not declare it.
func TestABundleCallingADerivedFunctionNeedsTheFloor(t *testing.T) {
	for _, tc := range []struct{ name, call string }{
		{"hash", `{{ hash "x" }}`},
		{"intRange", `{{ intRange "x" 0 9 }}`},
		{"pick", `{{ pick "x" (split "," "a,b") }}`},
		{"shuffle", `{{ join (shuffle "x" (split "," "a,b")) "," }}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := release.Load(derivingBundle(t, tc.call, "0.19.1"))
			require.Error(t, err)
			msg := domain.AsError(err).Message
			assert.Contains(t, msg, "configuration[0].template: templates/application.yaml.tmpl calls")
			assert.Contains(t, msg, domain.DerivedValuesMinManagerVersion)
			assert.Contains(t, msg, "0.19.1")

			_, err = release.Load(derivingBundle(t, tc.call, domain.DerivedValuesMinManagerVersion))
			require.NoError(t, err, "a bundle at the floor was refused")
		})
	}
}
