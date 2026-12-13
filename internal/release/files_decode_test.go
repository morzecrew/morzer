package release_test

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/release"
)

// A runtime file or a configuration entry restricted to platforms (RFC 0080
// P2), through the YAML a vendor writes and the strict decode a manager runs.

func platformFilesManifest(floor, files, configuration string) string {
	return `api_version: selfhost/v1alpha1
kind: application-release
metadata: {name: demo, version: 1.0.0}
requirements: {platforms: [linux, darwin]}
compatibility: {min_manager_version: "` + floor + `"}
runtimes:
  compose:
    files:
` + files + `images:
  app: registry.example/demo/app@sha256:0000000000000000000000000000000000000000000000000000000000000001
` + configuration
}

func TestAFilesEntryIsAPathOrAMapping(t *testing.T) {
	m, err := release.ParseManifest([]byte(platformFilesManifest(domain.PlatformFilesMinManagerVersion,
		"      - compose/compose.yaml\n"+
			"      - {file: compose/killswitch.yaml, platforms: [linux]}\n",
		"configuration:\n  - {template: templates/resolv.conf.tmpl, target: /etc/demo/resolv.conf, platforms: [linux]}\n")),
		"manifest.yaml")
	require.NoError(t, err)
	assert.Equal(t, []domain.RuntimeFile{
		{File: "compose/compose.yaml"},
		{File: "compose/killswitch.yaml", Platforms: []domain.Platform{domain.PlatformLinux}},
	}, m.Runtimes["compose"].Files)
	assert.Equal(t, []domain.Platform{domain.PlatformLinux}, m.Configuration[0].Platforms)
}

// The decoder's own diagnostic, with its position, survives a typo inside the
// mapping: left unread, the file would be layered on every platform.
func TestATypoInAFilesMappingIsRefusedWhereItIs(t *testing.T) {
	_, err := release.ParseManifest([]byte(platformFilesManifest(domain.PlatformFilesMinManagerVersion,
		"      - compose/compose.yaml\n"+
			"      - {file: compose/killswitch.yaml, platform: [linux]}\n", "")),
		"manifest.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown field "platform"`)
	assert.Contains(t, err.Error(), "[10:")
}

// A mapping names its platforms; the plain path is the spelling for every
// platform (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, a mapping with no platforms).
func TestAFilesMappingWithoutPlatformsIsRefused(t *testing.T) {
	_, err := release.ParseManifest([]byte(platformFilesManifest(domain.PlatformFilesMinManagerVersion,
		"      - compose/compose.yaml\n"+
			"      - {file: compose/killswitch.yaml}\n", "")),
		"manifest.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtimes.compose.files[1].platforms: must list at least one platform")
}

// A `platforms` key written null is written: a manager before the floor
// refuses the key whatever its value, so null is refused as an empty list is,
// and never read as the key left out.
func TestPlatformsWrittenNullIsRefused(t *testing.T) {
	for _, floor := range []string{"0.23.0", domain.PlatformFilesMinManagerVersion} {
		_, err := release.ParseManifest([]byte(platformFilesManifest(floor, "      - compose/compose.yaml\n",
			"configuration:\n  - {template: templates/t.tmpl, target: /etc/demo/t, platforms: null}\n")),
			"manifest.yaml")
		require.Error(t, err, floor)
		assert.Contains(t, err.Error(), "configuration[0].platforms: must list at least one platform", floor)

		_, err = release.ParseManifest([]byte(platformFilesManifest(floor,
			"      - compose/compose.yaml\n      - {file: compose/killswitch.yaml, platforms: null}\n", "")),
			"manifest.yaml")
		require.Error(t, err, floor)
		assert.Contains(t, err.Error(), "runtimes.compose.files[1].platforms: must list at least one platform", floor)
	}
}

func TestPlatformFilesBelowTheFloorAreRefused(t *testing.T) {
	_, err := release.ParseManifest([]byte(platformFilesManifest("0.23.0",
		"      - compose/compose.yaml\n"+
			"      - {file: compose/killswitch.yaml, platforms: [linux]}\n", "")),
		"manifest.yaml")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compatibility.min_manager_version: must be at least "+
		domain.PlatformFilesMinManagerVersion)

	// A manager before the floor reads the floor in the lenient preamble and
	// says it is too old, before the strict decode meets a mapping it cannot
	// read.
	release.SetManagerVersion(domain.MustParseVersion("0.23.0"))
	t.Cleanup(func() { release.SetManagerVersion(domain.Version{}) })
	_, err = release.ParseManifest([]byte(platformFilesManifest(domain.PlatformFilesMinManagerVersion,
		"      - {file: compose/killswitch.yaml, platforms: [linux]}\n      - compose/compose.yaml\n", "")),
		"manifest.yaml")
	require.Error(t, err)
	assert.False(t, strings.Contains(err.Error(), "unknown field"), "the refusal is the floor's: %v", err)
	assert.Contains(t, err.Error(), domain.PlatformFilesMinManagerVersion)
}
