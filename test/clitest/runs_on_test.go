package clitest_test

import (
	"testing"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
)

// RFC 0084 P1 through `release verify`: a runtime narrowed by runs_on is
// judged only where it runs, and the three shapes of decision 5 are refused.

// withComposeOnLinux is the launchd bundle with Compose narrowed to Linux, at
// the floor that reads runs_on: #656's release, less the volume P2 allows.
func withComposeOnLinux(t *testing.T) *clitest.Runner {
	t.Helper()
	r, _ := withLaunchd(t, nativeIndex("darwin/arm64"))
	editBundle(t, r, "manifest.yaml", "    files: [compose/compose.yaml]\n",
		"    files: [compose/compose.yaml]\n    runs_on: [linux]\n")
	editBundle(t, r, "manifest.yaml", `min_manager_version: "`+domain.NativeRuntimesMinManagerVersion+`"`,
		`min_manager_version: "`+domain.RuntimePlatformsMinManagerVersion+`"`)
	return r
}

func TestVerifyPassesComposeOnLinuxAndLaunchdOnAMac(t *testing.T) {
	r := withComposeOnLinux(t)
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

func TestVerifyRefusesWhereRunsOnLeavesNothingToRun(t *testing.T) {
	for _, tc := range []struct {
		name, old, new, want string
	}{
		{"a runs_on its adapter does not run on",
			"    files: [launchd/services.yaml]\n", "    files: [launchd/services.yaml]\n    runs_on: [linux]\n",
			"- launchd is narrowed to linux, where it does not run; it runs on darwin"},
		{"a release platform no runtime runs on",
			"  launchd:\n    files: [launchd/services.yaml]\n", "",
			"- requirements.platforms lists darwin, where no runtime the release declares runs"},
		{"a profile narrowed only where its runtime does not run",
			"    runs_on: [linux]\n",
			"    runs_on: [linux]\n    profiles:\n      tun: [compose/compose.yaml]\n    platforms:\n      tun: [darwin]\n",
			`- compose: profile "tun" is narrowed to darwin, where compose does not run, so no installation can select it`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := withComposeOnLinux(t)
			editBundle(t, r, "manifest.yaml", tc.old, tc.new)
			r.Run("release", "verify", r.Bundle).Failed().OutputContains(tc.want)
		})
	}
}

// The release-wide refusals apply from the floor that counts runtimes by
// platform; a release declaring less is judged as before (.telltale/specs/0084-one-release-for-several-platforms-runtimes-narrowed-to-platforms-and-data-per-runtime/logs/rfc-0084.md).
func TestVerifyJudgesAReleaseBelowTheRunsOnFloorAsBefore(t *testing.T) {
	r, _ := withLaunchd(t, nativeIndex("darwin/arm64"))
	editBundle(t, r, "manifest.yaml", "  compose:\n    files: [compose/compose.yaml]\n", "")
	r.Run("release", "verify", r.Bundle).ExitCode(0)

	editBundle(t, r, "manifest.yaml", `min_manager_version: "`+domain.NativeRuntimesMinManagerVersion+`"`,
		`min_manager_version: "`+domain.RuntimePlatformsMinManagerVersion+`"`)
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("- requirements.platforms lists linux, where no runtime the release declares runs")
}
