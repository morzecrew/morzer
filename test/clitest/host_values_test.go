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

// RFC 0080 P1 through `release verify`: what `--render-check` renders a
// template for, now that a template can tell where it runs.

// editBundle replaces old with new, once, in the bundle's file rel.
func editBundle(t *testing.T, r *clitest.Runner, rel, old, new string) {
	t.Helper()
	path := filepath.Join(r.Bundle, rel)
	original, err := os.ReadFile(path)
	require.NoError(t, err)
	require.Contains(t, string(original), old)
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
}

// onBothPlatforms makes the example bundle declare quadlet beside compose and
// both platforms, at the floor that reads the host.
func onBothPlatforms(t *testing.T) *clitest.Runner {
	t.Helper()
	r := clitest.New(t)
	dir := filepath.Join(r.Bundle, "quadlet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-app.container"), []byte("[Container]\nImage=${DEMO_IMAGE_APP}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-db.container"), []byte("[Container]\nImage=${DEMO_IMAGE_DB}\n"), 0o600))
	editBundle(t, r, "manifest.yaml", "runtimes:\n",
		"runtimes:\n  quadlet:\n    files: [quadlet/demo-app.container, quadlet/demo-db.container]\n")
	editBundle(t, r, "manifest.yaml", "requirements:\n", "requirements:\n  platforms: [linux, darwin]\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.0.0"`,
		`min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`)
	return r
}

func withTemplate(t *testing.T, r *clitest.Runner, body string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, "templates", "application.yaml.tmpl"), []byte(body), 0o600))
}

// Each template renders for every runtime, platform and architecture a manager
// runs the release on, and a failure names where it failed (decisions 6 and
// 19, .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md).
func TestRenderCheckRendersEachPairARealHostRuns(t *testing.T) {
	r := onBothPlatforms(t)
	r.Run("release", "verify", r.Bundle, "--render-check").ExitCode(0)

	withTemplate(t, r, `{{ if eq .Host.Platform "darwin" }}{{ required "not on a Mac" "" }}{{ end }}`+"\n")
	r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		OutputContains("configuration[0].template (compose darwin/arm64): ", "not on a Mac")

	// No manager runs Quadlet on a Mac, so nothing renders for it there.
	withTemplate(t, r, `{{ if and (eq .Installation.Runtime "quadlet") (eq .Host.Platform "darwin") }}`+
		`{{ required "quadlet on a Mac" "" }}{{ end }}`+"\n")
	r.Run("release", "verify", r.Bundle, "--render-check").ExitCode(0)

	// One failure on every pair is one line naming each.
	withTemplate(t, r, "{{ with .Host }}{{ .Hostname }}{{ end }}\n")
	failed := r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		OutputContains("(compose linux/amd64, compose linux/arm64, compose darwin/arm64, quadlet linux/amd64, quadlet linux/arm64)")
	assert.Equal(t, 1, strings.Count(failed.Stderr+failed.Stdout, "application.yaml.tmpl does not render"))
}

// A pair renders with the selection its runtime deploys on its platform, so a
// profile narrowed to Linux is not rendered on a Mac (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, the
// selection each pair renders with).
func TestEachPairRendersWithItsOwnSelection(t *testing.T) {
	r := onBothPlatforms(t)
	require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, "compose", "compose.tun.yaml"),
		[]byte("services:\n  app:\n    labels:\n      tun: \"on\"\n"), 0o600))
	editBundle(t, r, "manifest.yaml", "      external-db: [compose/compose.external-db.yaml]\n",
		"      external-db: [compose/compose.external-db.yaml]\n      tun: [compose/compose.tun.yaml]\n"+
			"    combinable: [tun]\n    platforms:\n      tun: [linux]\n")
	withTemplate(t, r, `{{ if and (eq .Host.Platform "darwin") (has "tun" .Profiles) }}`+
		`{{ required "tun never runs on a Mac" "" }}{{ end }}`+
		`{{ if and (eq .Installation.Runtime "quadlet") .Profiles }}{{ required "quadlet declares no profile" "" }}{{ end }}`+"\n")

	r.Run("release", "verify", r.Bundle, "--render-check").ExitCode(0)
}

// A manager before the floor sets neither variable, so a runtime file reading
// one falls back on every host it runs on. The commands that bless a bundle
// refuse one below the floor, on either runtime (decision 7;
// .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, Quadlet units read the same two variables).
func TestVerifyRefusesARuntimeFileReadingThePlatformBelowTheFloor(t *testing.T) {
	r := clitest.New(t)
	dir := filepath.Join(r.Bundle, "quadlet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-app.container"),
		[]byte("[Container]\nImage=${DEMO_IMAGE_APP}\nEnvironment=ARCH=${DEMO_ARCHITECTURE}\n"), 0o600))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-db.container"), []byte("[Container]\nImage=${DEMO_IMAGE_DB}\n"), 0o600))
	editBundle(t, r, "manifest.yaml", "runtimes:\n",
		"runtimes:\n  quadlet:\n    files: [quadlet/demo-app.container, quadlet/demo-db.container]\n")
	editBundle(t, r, "compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    labels: {platform: \"${DEMO_PLATFORM:-linux}\"}\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.23.0"`)

	for _, command := range [][]string{{"release", "verify", r.Bundle}, {"release", "build", r.Bundle}} {
		r.Run(command...).Failed().SaysAll(
			"compose: DEMO_PLATFORM is interpolated", "quadlet: DEMO_ARCHITECTURE is interpolated",
			domain.PlatformValuesMinManagerVersion, "declares 0.23.0")
	}

	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.23.0"`,
		`min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`)
	// build summed the tree before it refused, so it sums it again.
	r.Run("release", "build", r.Bundle).ExitCode(0)
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// A file verify cannot follow may read either variable unseen, and refusing
// would refuse a correct bundle; so it warns, and only while the floor is not
// declared (decision 15; .telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, when the unfollowed-file warning
// appears).
func TestVerifyWarnsAboutAFileItCouldNotFollowBelowTheFloor(t *testing.T) {
	r := clitest.New(t)
	editBundle(t, r, "compose/compose.yaml", "services:\n", "include: [\"${EXTRA_FILE:-child.yaml}\"]\nservices:\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.23.0"`)

	r.Run("release", "verify", r.Bundle).ExitCode(0).
		StderrContains("warning: ", "were not checked for DEMO_PLATFORM or DEMO_ARCHITECTURE")

	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.23.0"`,
		`min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`)
	r.Run("release", "verify", r.Bundle).ExitCode(0).NoOutputContains("were not checked for")
}

// An env file verify cannot read, by an interpolated path, may read either
// variable unseen just as an unfollowed include may, so it warns too (#620).
// The env file the manager writes for a secret is not one: its values are the
// secret's, and warning on it would warn every such bundle for good. Nor is a
// `format: raw` one, which interpolates nothing.
func TestVerifyWarnsAboutAnEnvFileItCouldNotReadBelowTheFloor(t *testing.T) {
	r := clitest.New(t)
	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.23.0"`)
	editBundle(t, r, "secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
	editBundle(t, r, "compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    env_file: [\"${DEMO_ENV_FILE_APP}\"]\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0).NoOutputContains("were not checked for")

	editBundle(t, r, "compose/compose.yaml", `env_file: ["${DEMO_ENV_FILE_APP}"]`,
		`env_file: [{path: "${EXTRA_ENV:-./extra.env}", format: raw}, "${DEMO_ENV_FILE_APP}"]`)
	r.Run("release", "verify", r.Bundle).ExitCode(0).NoOutputContains("were not checked for")

	editBundle(t, r, "compose/compose.yaml", `{path: "${EXTRA_ENV:-./extra.env}", format: raw}`,
		`"${EXTRA_ENV:-./extra.env}"`)
	r.Run("release", "verify", r.Bundle).ExitCode(0).
		StderrContains("warning: ", "were not checked for DEMO_PLATFORM or DEMO_ARCHITECTURE")

	editBundle(t, r, "manifest.yaml", `min_manager_version: "0.23.0"`,
		`min_manager_version: "`+domain.PlatformValuesMinManagerVersion+`"`)
	r.Run("release", "verify", r.Bundle).ExitCode(0).NoOutputContains("were not checked for")
}

// A release no manager runs anywhere it declares leaves nothing to render, and
// the check fails rather than passing on templates it never rendered
// (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, no pair left to render).
func TestRenderCheckFailsWithNothingToRender(t *testing.T) {
	r := clitest.New(t)
	editBundle(t, r, "manifest.yaml", "architectures: [amd64, arm64]", "architectures: [riscv64]")

	r.Run("release", "verify", r.Bundle).ExitCode(0)
	r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		SaysAll("no manager runs compose on linux with riscv64", "nothing to render templates for")
}
