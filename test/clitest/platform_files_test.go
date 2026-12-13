package clitest_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
)

// RFC 0080 P2 through `release verify`: a runtime file or a configuration
// entry restricted to the platforms it is for.

// madeForBothWithLinuxFile is the example bundle made for both platforms, at the
// floor that reads a file's platforms, with a Compose file for Linux alone that
// interpolates a parameter nothing declares.
func madeForBothWithLinuxFile(t *testing.T) *clitest.Runner {
	t.Helper()
	r := clitest.New(t)
	editBundle(t, r, "manifest.yaml", "requirements:\n", "requirements:\n  platforms: [linux, darwin]\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.PlatformFilesMinManagerVersion+`"`)
	editBundle(t, r, "manifest.yaml", "      - compose/compose.yaml\n",
		"      - compose/compose.yaml\n      - {file: compose/compose.linux.yaml, platforms: [linux]}\n")
	require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, "compose", "compose.linux.yaml"),
		[]byte("services:\n  app:\n    labels:\n      tun: \"${DEMO_PARAM_TUN}\"\n"), 0o600))
	return r
}

// Each platform's files are judged apart, a problem names the platforms it was
// found on, one found on both is one line, and files every platform keeps are
// read once and labelled as before (decision 18; .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
func TestVerifyJudgesTheFilesOfEachPlatform(t *testing.T) {
	r := madeForBothWithLinuxFile(t)
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- linux: DEMO_PARAM_TUN is interpolated, and no image or parameter in the manifest sets it").
		NoOutputContains("darwin: DEMO_PARAM_TUN")

	editBundle(t, r, "compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    labels: {both: \"${DEMO_PARAM_BOTH}\"}\n")
	failed := r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- linux, darwin: DEMO_PARAM_BOTH is interpolated")
	assert.Equal(t, 1, strings.Count(failed.Stdout+failed.Stderr, "DEMO_PARAM_BOTH is interpolated"))

	editBundle(t, r, "manifest.yaml", "{file: compose/compose.linux.yaml, platforms: [linux]}", "compose/compose.linux.yaml")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- DEMO_PARAM_TUN is interpolated", "- DEMO_PARAM_BOTH is interpolated")

	// A profile's file restricted to a platform is left out of the others'
	// sets as a runtime's is, and each selection is read within each, so a
	// problem only the profile's selections have names them (RFC 0074
	// decision 84).
	editBundle(t, r, "manifest.yaml", "      - compose/compose.linux.yaml\n", "")
	editBundle(t, r, "manifest.yaml", "embedded: [compose/compose.embedded.yaml]",
		"embedded: [compose/compose.embedded.yaml, {file: compose/compose.linux.yaml, platforms: [linux]}]")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- linux with profile embedded: DEMO_PARAM_TUN is interpolated").
		NoOutputContains("darwin: DEMO_PARAM_TUN")
}

// A secret may restart a service that only one platform's files define, as it
// may one behind a profile: elsewhere `secret set` restarts what is there and
// leaves that service out. A service no platform's files define is still
// refused, once and with no platform named.
func TestVerifyFindsASecretsServiceOnAnyPlatform(t *testing.T) {
	r := madeForBothWithLinuxFile(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, "compose", "compose.linux.yaml"),
		[]byte("services:\n  tun:\n    image: ${DEMO_IMAGE_APP}\n"), 0o600))
	editBundle(t, r, "secrets.schema.yaml", "services: [app, db]", "services: [app, db, tun]")
	r.Run("release", "verify", r.Bundle).ExitCode(0)

	editBundle(t, r, "secrets.schema.yaml", "services: [app, db, tun]", "services: [app, db, tunn]")
	failed := r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`- secret "db_password" restarts service "tunn", which no runtime file defines`)
	assert.Equal(t, 1, strings.Count(failed.Stdout+failed.Stderr, `restarts service "tunn"`))
}

// A runtime that runs nowhere the release does is judged there, as it was
// before a file could name its platforms, while the release declares less than
// the manager that knows where each runtime runs (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, a runtime
// ruled out everywhere). Declaring that manager, the release is refused it
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, a runtime the release cannot run).
func TestVerifyStillJudgesARuntimeRuledOutEverywhere(t *testing.T) {
	r := onBothPlatforms(t)
	editBundle(t, r, "manifest.yaml", "  platforms: [linux, darwin]\n", "  platforms: [darwin]\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`,
		`min_manager_version: "0.23.0"`)
	editBundle(t, r, "quadlet/demo-app.container", "Image=${DEMO_IMAGE_APP}\n",
		"Image=${DEMO_IMAGE_APP}\nEnvironment=X=${DEMO_PARAM_NOPE}\n")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- quadlet: DEMO_PARAM_NOPE is interpolated").
		NoOutputContains("requirements.platforms does not list")

	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.23.0"`,
		`min_manager_version: "`+domain.NativeRuntimesMinManagerVersion+`"`)
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- quadlet runs on linux, which requirements.platforms does not list").
		NoOutputContains("DEMO_PARAM_NOPE")
}

// Quadlet runs on Linux alone, so a Quadlet file restricted to Linux leaves no
// set on a Mac to judge, and its absence there refuses nothing
// (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, the platforms runtime files are judged on).
func TestVerifyJudgesARuntimeOnlyWhereItRuns(t *testing.T) {
	r := onBothPlatforms(t)
	editBundle(t, r, "manifest.yaml", "quadlet/demo-db.container]",
		"{file: quadlet/demo-db.container, platforms: [linux]}]")
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// An entry's template renders for the platforms it names alone, and one no
// manager runs anywhere it names fails rather than passing unrendered
// (decision 14; .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, an entry with no pair).
func TestRenderCheckRendersAnEntryForItsPlatforms(t *testing.T) {
	r := onBothPlatforms(t)
	editBundle(t, r, "manifest.yaml", "    mode: \"0640\"\n", "    mode: \"0640\"\n"+
		"  - {template: templates/mac.conf.tmpl, target: /etc/demo/mac.conf, platforms: [darwin]}\n")
	mac := filepath.Join(r.Bundle, "templates", "mac.conf.tmpl")
	require.NoError(t, os.WriteFile(mac,
		[]byte(`{{ if ne .Host.Platform "darwin" }}{{ required "only a Mac renders this" "" }}{{ end }}`+"\n"), 0o600))
	r.Run("release", "verify", r.Bundle, "--render-check").ExitCode(0)

	require.NoError(t, os.WriteFile(mac, []byte(`{{ required "broken" "" }}`+"\n"), 0o600))
	r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		OutputContains("configuration[1].template (compose darwin/arm64): ", "broken").
		NoOutputContains("linux/amd64): ")

	require.NoError(t, os.WriteFile(mac, []byte("mac\n"), 0o600))
	editBundle(t, r, "manifest.yaml", "architectures: [amd64, arm64]", "architectures: [amd64]")
	r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		OutputContains("configuration[1].template: renders on darwin alone, where no manager runs the release")
}
