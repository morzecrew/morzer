package suite

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// RFC 0080 P1: a release can tell the platform and architecture it landed on,
// and the runtime it runs under. The harness runs on Linux and says it is
// darwin, so a value that came from runtime.GOOS rather than the platform the
// manager compares a release with would show here as linux.

// readingTheHost is an installation on a Mac of a release made for both
// platforms whose configuration template and smoke test write the three
// values, at the floor that reads them.
func readingTheHost(t *testing.T) *harness {
	t.Helper()
	h := newHarness(t)
	madeForDarwin(t, h.Release.Root)
	patchManifest(t, h.Release.Root, `min_manager_version: "`+domain.PlatformsMinManagerVersion+`"`,
		`min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`)
	tmpl := filepath.Join(h.Release.Root, "templates", "application.yaml.tmpl")
	raw, err := os.ReadFile(tmpl)
	require.NoError(t, err)
	raw = append(raw, []byte("\nhost: {{ .Host.Platform }}/{{ .Host.Architecture }}/{{ .Installation.Runtime }}\n")...)
	require.NoError(t, os.WriteFile(tmpl, raw, 0o644))
	script := `#!/bin/sh
printf '%s/%s/%s\n' "${DEMO_PLATFORM:-unset}" "${DEMO_ARCHITECTURE:-unset}" "${DEMO_RUNTIME:-unset}" > "$DEMO_DATA_DIR/smoke-env"
printf '{"message":"smoke test passed"}' >&"${DEMO_RESULT_FD:-3}"
`
	require.NoError(t, os.WriteFile(filepath.Join(h.Release.Root, "hooks", "smoke-test"), []byte(script), 0o755))
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	h.setHookEnv()
	h.Deps.Platform = "darwin"
	return h
}

func TestATemplateReadsTheHostAndTheRuntime(t *testing.T) {
	h := readingTheHost(t)

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	assert.Contains(t, renderedApplication(t, h), "host: darwin/"+runtime.GOARCH+"/compose")
}

// A hook runs under every runtime, so it is told which, beside the host
// (decision 3).
func TestAHookIsToldTheHostAndTheRuntime(t *testing.T) {
	h := readingTheHost(t)

	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)

	assert.Equal(t, "darwin/"+runtime.GOARCH+"/compose\n", probed(t, h, "smoke-env"))
}
