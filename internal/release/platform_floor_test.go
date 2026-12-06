package release_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/release"
)

// RFC 0080 decision 7: an older manager has no `.Host` and no
// `.Installation.Runtime`, and would fail at the render, partway through apply.
// The floor makes it refuse the bundle as too new instead, and loading checks
// it, wherever in the template the field is read (decision 20).
func TestATemplateReadingTheHostOrTheRuntimeNeedsTheFloor(t *testing.T) {
	for _, tc := range []struct{ name, read, field string }{
		{"the host", `{{ .Host.Platform }}`, ".Host"},
		{"the runtime", `{{ .Installation.Runtime }}`, ".Installation.Runtime"},
		{"after with", `{{ with .Installation }}{{ .Runtime }}{{ end }}`, ".Installation.Runtime"},
		{"inside a define", `{{ define "h" }}{{ .Architecture }}{{ end }}{{ template "h" .Host }}`, ".Host"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := release.Load(derivingBundle(t, tc.read, "0.23.0"))
			require.Error(t, err)
			msg := domain.AsError(err).Message
			assert.Contains(t, msg, "configuration[0].template: templates/application.yaml.tmpl reads "+tc.field)
			assert.Contains(t, msg, domain.PlatformValuesMinManagerVersion)
			assert.Contains(t, msg, "0.23.0")

			_, err = release.Load(derivingBundle(t, tc.read, domain.PlatformValuesMinManagerVersion))
			require.NoError(t, err, "a bundle at the floor was refused")
		})
	}

	_, err := release.Load(derivingBundle(t, `{{ .Paths.Data }}`, "0.0.0"))
	require.NoError(t, err, "a bundle reading none of them was refused")
}
