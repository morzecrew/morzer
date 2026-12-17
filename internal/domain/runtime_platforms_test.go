package domain

import (
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A runtime narrowed to the platforms it runs on, RFC 0084 §5.1 and §5.3.

// manifestRunningOn is a release made for release, whose one runtime is
// narrowed to runsOn, at the manager version that reads the key.
func manifestRunningOn(release, runsOn []Platform) Manifest {
	m := validManifest()
	m.Compatibility.MinManagerVersion = MustParseVersion(RuntimePlatformsMinManagerVersion)
	m.Requirements.Platforms = release
	decl := m.Runtimes[LegacyRuntimeName]
	decl.RunsOn = runsOn
	m.Runtimes[LegacyRuntimeName] = decl
	return m
}

// Decision 5's half that needs no adapter: an empty list, a value that is not
// a platform, and a platform the release is not made for.
func TestRunsOnIsValidated(t *testing.T) {
	both := []Platform{PlatformLinux, PlatformDarwin}
	valid := func(release, runsOn []Platform) error {
		m := manifestRunningOn(release, runsOn)
		return m.Validate()
	}
	require.NoError(t, valid(both, []Platform{PlatformLinux}))
	require.NoError(t, valid(nil, nil), "absent narrows nothing")

	for _, tc := range []struct {
		name    string
		release []Platform
		runsOn  []Platform
		want    string
	}{
		{"an empty list", both, []Platform{}, "runtimes.compose.runs_on: must list at least one platform"},
		{"a value it does not take", both, []Platform{"freebsd"},
			`runtimes.compose.runs_on: "freebsd" is not a platform: it takes linux, darwin, windows`},
		{"a value twice", both, []Platform{PlatformLinux, PlatformLinux}, "runtimes.compose.runs_on: lists linux twice"},
		{"a platform the release is not made for", nil, []Platform{PlatformDarwin},
			"runtimes.compose.runs_on: lists darwin, which requirements.platforms does not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := valid(tc.release, tc.runsOn)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// Decision 11: an older manager refuses the key as unknown, so the release
// names the manager that reads it, written empty included.
func TestRunsOnNeedsItsFloor(t *testing.T) {
	for name, runsOn := range map[string][]Platform{"a platform": {PlatformLinux}, "written empty": {}} {
		t.Run(name, func(t *testing.T) {
			m := manifestRunningOn([]Platform{PlatformLinux, PlatformDarwin}, runsOn)
			m.Compatibility.MinManagerVersion = MustParseVersion("0.24.0")
			err := m.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), "compatibility.min_manager_version: must be at least "+
				RuntimePlatformsMinManagerVersion+", because a runtime declares runs_on")
		})
	}

	var decl RuntimeDecl
	require.NoError(t, yaml.UnmarshalWithOptions([]byte("files: [compose.yaml]\nruns_on: []\n"), &decl,
		yaml.Strict(), yaml.DisallowUnknownField()))
	assert.NotNil(t, decl.RunsOn, "`runs_on: []` is written, not absent")
}

// A runtime's platforms by the release's word: requirements.platforms, in its
// order, narrowed by runs_on when the runtime writes one.
func TestARuntimeRunsWhereTheReleaseAndItsRunsOnAgree(t *testing.T) {
	both := []Platform{PlatformLinux, PlatformDarwin}
	assert.Equal(t, both, manifestRunningOn(both, nil).RuntimePlatforms(LegacyRuntimeName))
	assert.Equal(t, []Platform{PlatformLinux}, manifestRunningOn(nil, nil).RuntimePlatforms(LegacyRuntimeName),
		"a release declaring no platforms is Linux alone")
	assert.Equal(t, []Platform{PlatformDarwin},
		manifestRunningOn(both, []Platform{PlatformDarwin}).RuntimePlatforms(LegacyRuntimeName))
	assert.Equal(t, both, manifestRunningOn(both, []Platform{PlatformDarwin, PlatformLinux}).RuntimePlatforms(LegacyRuntimeName),
		"in the release's order")
}

// A runtime's files are judged on the platforms it runs on: a Linux-only
// runtime keeps no file on darwin in a release made for both, and a file it
// marks for darwin is refused against its runs_on.
func TestARuntimesFilesAreJudgedWhereItRuns(t *testing.T) {
	both := []Platform{PlatformLinux, PlatformDarwin}
	withFile := func(platforms []Platform) error {
		m := manifestRunningOn(both, []Platform{PlatformLinux})
		decl := m.Runtimes[LegacyRuntimeName]
		decl.Files = []RuntimeFile{{File: "compose.yaml", Platforms: platforms}}
		m.Runtimes[LegacyRuntimeName] = decl
		return m.Validate()
	}
	require.NoError(t, withFile([]Platform{PlatformLinux}))
	err := withFile([]Platform{PlatformDarwin})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtimes.compose.files[0].platforms: lists darwin, which runtimes.compose.runs_on does not")
}

// A profile narrowed partly outside its runtime's runs_on keeps its files
// within the runs_on as well as within the profile's platforms.
func TestAProfilesFilesStayWhereItsRuntimeRuns(t *testing.T) {
	both := []Platform{PlatformLinux, PlatformDarwin}
	withProfileFile := func(platforms []Platform) error {
		m := manifestRunningOn(both, []Platform{PlatformLinux})
		decl := m.Runtimes[LegacyRuntimeName]
		decl.Profiles = map[string][]RuntimeFile{"vpn": {{File: "vpn.yaml", Platforms: platforms}}}
		decl.Platforms = map[string][]Platform{"vpn": both}
		m.Runtimes[LegacyRuntimeName] = decl
		return m.Validate()
	}
	require.NoError(t, withProfileFile([]Platform{PlatformLinux}))
	err := withProfileFile([]Platform{PlatformDarwin})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "runtimes.compose.profiles.vpn[0].platforms: lists darwin, which runtimes.compose.runs_on does not")
}

// Decision 6: an installation's runtime narrowed away from its platform is
// refused, naming runs_on and that the runtime never moves; a runtime the
// release does not narrow, or narrows to this platform, is not.
func TestARuntimeNarrowedAwayIsRefusedForItsInstallation(t *testing.T) {
	both := []Platform{PlatformLinux, PlatformDarwin}
	assert.NoError(t, manifestRunningOn(both, nil).RuntimeRefusal(LegacyRuntimeName, "darwin"))
	assert.NoError(t, manifestRunningOn(both, []Platform{PlatformDarwin}).RuntimeRefusal(LegacyRuntimeName, "darwin"))
	assert.NoError(t, manifestRunningOn(both, []Platform{PlatformLinux}).RuntimeRefusal("quadlet", "darwin"),
		"a runtime the release does not declare is not this check's to refuse")

	err := manifestRunningOn(both, []Platform{PlatformLinux}).RuntimeRefusal(LegacyRuntimeName, "darwin")
	require.Error(t, err)
	assert.ErrorIs(t, err, ErrIncompatible)
	assert.Contains(t, err.Error(), "runs the compose runtime on linux only, not on darwin")
	assert.Contains(t, AsError(err).Hint, "runtimes.compose.runs_on")
	assert.Contains(t, AsError(err).Hint, "never moves")
}
