package clitest_test

import (
	"testing"

	"github.com/morzecrew/morzer/test/clitest"
)

// RFC 0084 P2 through `release verify`: data declared per runtime, so the
// Compose files of #656's release keep their named volume while launchd keeps
// no data.

// withDataPerRuntime is #656's release whole: Compose narrowed to Linux with a
// named volume in its files, and launchd declaring that it keeps no data,
// where the release-wide key said it for both.
func withDataPerRuntime(t *testing.T) *clitest.Runner {
	t.Helper()
	r := withComposeOnLinux(t)
	editBundle(t, r, "manifest.yaml", "backup:\n  data: none\n", "")
	editBundle(t, r, "manifest.yaml", "    files: [launchd/services.yaml]\n",
		"    files: [launchd/services.yaml]\n    backup:\n      data: none\n")
	editBundle(t, r, "compose/compose.yaml", "  db: {image: \"${DEMO_IMAGE_XRAY}\"}\n",
		"  db: {image: \"${DEMO_IMAGE_XRAY}\", volumes: [\"cache:/var/cache\"]}\nvolumes:\n  cache: {}\n")
	return r
}

func TestVerifyPassesAVolumeBesideARuntimeThatKeepsNoData(t *testing.T) {
	r := withDataPerRuntime(t)
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

func TestVerifyAsksEachRuntimeAboutItsOwnData(t *testing.T) {
	for _, tc := range []struct {
		name  string
		edits [][2]string
		want  string
	}{
		// The capability check is still the runtime's: launchd holds no
		// volume, whatever Compose keeps.
		{"launchd with no data: none at all",
			[][2]string{{"    backup:\n      data: none\n", ""}},
			"- launchd keeps no data a backup can capture, so the release must declare backup.data: none, " +
				"for itself or under runtimes.launchd"},
		// The named-volume refusal follows the runtime whose files define it.
		{"a named volume in the files of a runtime that keeps no data",
			[][2]string{
				{"    backup:\n      data: none\n", ""},
				{"    runs_on: [linux]\n", "    runs_on: [linux]\n    backup:\n      data: none\n"},
			},
			`- compose: the files define the named volume "cache", and backup.data: none says the product keeps no data`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := withDataPerRuntime(t)
			for _, e := range tc.edits {
				editBundle(t, r, "manifest.yaml", e[0], e[1])
			}
			r.Run("release", "verify", r.Bundle).Failed().OutputContains(tc.want)
		})
	}
}
