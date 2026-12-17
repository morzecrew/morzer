package domain

import (
	"encoding/json"
	"testing"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Files per platform, RFC 0080 P2: a runtime file or a configuration entry
// that names the platforms it is for.

// onBothPlatforms is the valid manifest made for Linux and macOS, at the floor
// that reads a file's platforms.
func onBothPlatforms() Manifest {
	m := validManifest()
	m.Compatibility.MinManagerVersion = MustParseVersion(PlatformFilesMinManagerVersion)
	m.Requirements.Platforms = []Platform{PlatformLinux, PlatformDarwin}
	return m
}

func restricted(path string, platforms ...Platform) RuntimeFile {
	return RuntimeFile{File: path, Platforms: platforms}
}

func problemsOf(t *testing.T, m Manifest) string {
	t.Helper()
	if err := m.Validate(); err != nil {
		return err.Error()
	}
	return ""
}

// A path and a mapping decode into one list in the order written, which is the
// order Compose layers them in (decision 4). Strict decoding reaches inside the
// mapping, so a typo there is refused rather than leaving the file on every
// platform.
func TestAFilesEntryDecodesFromAPathOrAMapping(t *testing.T) {
	decode := func(src string) (RuntimeDecl, error) {
		var decl RuntimeDecl
		err := yaml.UnmarshalWithOptions([]byte(src), &decl, yaml.Strict(), yaml.DisallowUnknownField())
		return decl, err
	}

	decl, err := decode("files: [compose.yaml, {file: killswitch.yaml, platforms: [linux]}, extra.yaml]\n" +
		"profiles: {tun: [{file: tun.yaml, platforms: [linux]}, tun-dns.yaml]}\n")
	require.NoError(t, err)
	assert.Equal(t, []RuntimeFile{{File: "compose.yaml"}, restricted("killswitch.yaml", PlatformLinux), {File: "extra.yaml"}},
		decl.Files)
	assert.Equal(t, []RuntimeFile{restricted("tun.yaml", PlatformLinux), {File: "tun-dns.yaml"}}, decl.Profiles["tun"])

	_, err = decode("files: [{file: killswitch.yaml, platform: [linux]}]\n")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `unknown field "platform"`)

	// A mapping with no platforms arrives as a list written empty, which
	// validation refuses, rather than as a second spelling of a plain path.
	decl, err = decode("files: [{file: killswitch.yaml}]\n")
	require.NoError(t, err)
	require.Len(t, decl.Files, 1)
	assert.NotNil(t, decl.Files[0].Platforms)
	assert.Empty(t, decl.Files[0].Platforms)
}

// `release show --json` is read by other people's scripts, so a plain path
// stays the string it always was, and only a restricted entry is an object
// (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, the JSON shape of a files entry).
func TestAFilesEntryIsPublishedAsItWasWritten(t *testing.T) {
	out, err := json.Marshal(RuntimeDecl{Files: []RuntimeFile{{File: "compose.yaml"}, restricted("killswitch.yaml", PlatformLinux)}})
	require.NoError(t, err)
	var doc struct {
		Files json.RawMessage `json:"files"`
	}
	require.NoError(t, json.Unmarshal(out, &doc))
	assert.JSONEq(t, `["compose.yaml",{"file":"killswitch.yaml","platforms":["linux"]}]`, string(doc.Files))

	out, err = json.Marshal(ConfigurationFile{Template: "t.tmpl", Target: "/etc/demo/t"})
	require.NoError(t, err)
	assert.NotContains(t, string(out), "platforms", "an entry naming no platforms publishes none")
}

// The support bundle writes the manifest as YAML, and an entry naming no
// platforms is written as one, not as a list written empty, which would read
// as an entry on none and be refused if loaded again.
func TestAFilesEntryIsWrittenAsYAMLAsItWasWritten(t *testing.T) {
	decl := RuntimeDecl{Files: []RuntimeFile{{File: "compose.yaml"}, restricted("killswitch.yaml", PlatformLinux)}}
	out, err := yaml.Marshal(decl)
	require.NoError(t, err)
	assert.Contains(t, string(out), "- compose.yaml\n")
	var back RuntimeDecl
	require.NoError(t, yaml.Unmarshal(out, &back))
	assert.Equal(t, decl.Files, back.Files)

	out, err = yaml.Marshal(ConfigurationFile{Template: "t.tmpl", Target: "/etc/demo/t"})
	require.NoError(t, err)
	assert.NotContains(t, string(out), "platforms", "an entry naming no platforms writes none")
}

// The files a host layers leave out an entry that does not name its platform,
// keep the order of the rest, and still check the selection against no
// platform (decision 10).
func TestFilesForLeavesOutAFileTheHostIsNotNamedBy(t *testing.T) {
	decl := RuntimeDecl{
		Files: []RuntimeFile{{File: "compose.yaml"}, restricted("killswitch.yaml", PlatformLinux), {File: "extra.yaml"}},
		Profiles: map[string][]RuntimeFile{
			"tun":   {restricted("tun.yaml", PlatformLinux), {File: "tun-dns.yaml"}},
			"plain": {{File: "killswitch.yaml"}},
		},
		Platforms: map[string][]Platform{"tun": {PlatformLinux}},
	}

	files, err := decl.FilesFor(nil, "darwin")
	require.NoError(t, err)
	assert.Equal(t, []string{"compose.yaml", "extra.yaml"}, files)

	files, err = decl.FilesFor(nil, "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"compose.yaml", "killswitch.yaml", "extra.yaml"}, files)

	// A profile listing a file plainly layers it where the base list left
	// it out, and not twice where the base list kept it.
	files, err = decl.FilesFor([]string{"plain"}, "darwin")
	require.NoError(t, err)
	assert.Equal(t, []string{"compose.yaml", "extra.yaml", "killswitch.yaml"}, files)
	files, err = decl.FilesFor([]string{"plain"}, "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"compose.yaml", "killswitch.yaml", "extra.yaml"}, files)

	// Reading what runs works whatever the selection: a profile narrowed to
	// Linux is not refused here on darwin, and its files are darwin's.
	files, err = decl.FilesFor([]string{"tun"}, "darwin")
	require.NoError(t, err)
	assert.Equal(t, []string{"compose.yaml", "extra.yaml", "tun-dns.yaml"}, files)
}

// The checks on either platforms key (decision 12).
func TestFilePlatformsAreValidated(t *testing.T) {
	ok := onBothPlatforms()
	decl := ok.Runtimes[LegacyRuntimeName]
	decl.Files = append(decl.Files, restricted("compose/killswitch.yaml", PlatformLinux))
	ok.Runtimes[LegacyRuntimeName] = decl
	ok.Configuration = []ConfigurationFile{{Template: "t.tmpl", Target: "/etc/demo/resolv.conf", Platforms: []Platform{PlatformLinux}}}
	assert.Empty(t, problemsOf(t, ok))

	withFile := func(m Manifest, f RuntimeFile) Manifest {
		d := m.Runtimes[LegacyRuntimeName]
		d.Files = append(d.Files, f)
		m.Runtimes[LegacyRuntimeName] = d
		return m
	}
	withProfile := func(m Manifest, narrowed []Platform, f RuntimeFile) Manifest {
		d := m.Runtimes[LegacyRuntimeName]
		d.Profiles = map[string][]RuntimeFile{"tun": {{File: "compose/tun.yaml"}, f}}
		if narrowed != nil {
			d.Platforms = map[string][]Platform{"tun": narrowed}
		}
		m.Runtimes[LegacyRuntimeName] = d
		return m
	}
	withEntry := func(m Manifest, platforms []Platform) Manifest {
		m.Configuration = []ConfigurationFile{{Template: "t.tmpl", Target: "/etc/demo/t", Platforms: platforms}}
		return m
	}
	linuxOnly := func() Manifest {
		m := onBothPlatforms()
		m.Requirements.Platforms = nil
		return m
	}

	for _, tc := range []struct {
		name string
		m    Manifest
		want string
	}{
		{"an empty list", withFile(onBothPlatforms(), RuntimeFile{File: "compose/k.yaml", Platforms: []Platform{}}),
			"runtimes.compose.files[1].platforms: must list at least one platform"},
		{"a value it does not take", withFile(onBothPlatforms(), restricted("compose/k.yaml", "freebsd")),
			`runtimes.compose.files[1].platforms: "freebsd" is not a platform: it takes linux, darwin, windows`},
		{"a value twice", withFile(onBothPlatforms(), restricted("compose/k.yaml", PlatformLinux, PlatformLinux)),
			"runtimes.compose.files[1].platforms: lists linux twice"},
		{"a platform the release is not made for", withFile(linuxOnly(), restricted("compose/k.yaml", PlatformDarwin)),
			"runtimes.compose.files[1].platforms: lists darwin, which requirements.platforms does not"},
		{"a profile's file on a platform the release is not made for",
			withProfile(linuxOnly(), nil, restricted("compose/k.yaml", PlatformDarwin)),
			"runtimes.compose.profiles.tun[1].platforms: lists darwin, which requirements.platforms does not"},
		{"a profile's file outside the profile's platforms",
			withProfile(onBothPlatforms(), []Platform{PlatformLinux}, restricted("compose/k.yaml", PlatformDarwin)),
			"runtimes.compose.profiles.tun[1].platforms: lists darwin, which runtimes.compose.platforms.tun does not"},
		{"an entry's empty list", withEntry(onBothPlatforms(), []Platform{}),
			"configuration[0].platforms: must list at least one platform"},
		{"an entry on a platform the release is not made for", withEntry(linuxOnly(), []Platform{PlatformDarwin}),
			"configuration[0].platforms: lists darwin, which requirements.platforms does not"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Contains(t, problemsOf(t, tc.m), tc.want)
		})
	}
}

// A platform never empties a file set: Compose given no file would find one of
// its own, perhaps the very file left out (decision 17).
func TestAPlatformNeverEmptiesAFileSet(t *testing.T) {
	m := onBothPlatforms()
	decl := m.Runtimes[LegacyRuntimeName]
	decl.Files = []RuntimeFile{restricted("compose/compose.yaml", PlatformLinux)}
	m.Runtimes[LegacyRuntimeName] = decl
	got := problemsOf(t, m)
	assert.Contains(t, got, "runtimes.compose.files: keeps no file on darwin")
	assert.NotContains(t, got, "keeps no file on linux")

	// One file for each platform is a set on both.
	decl.Files = []RuntimeFile{restricted("compose/linux.yaml", PlatformLinux), restricted("compose/darwin.yaml", PlatformDarwin)}
	m.Runtimes[LegacyRuntimeName] = decl
	assert.Empty(t, problemsOf(t, m))

	// A profile that adds nothing on a platform it runs on would deploy the
	// base topology quietly there; narrowed away from that platform, it never
	// runs there.
	decl.Profiles = map[string][]RuntimeFile{"tun": {restricted("compose/tun.yaml", PlatformLinux)}}
	m.Runtimes[LegacyRuntimeName] = decl
	assert.Contains(t, problemsOf(t, m), "runtimes.compose.profiles.tun: keeps no file on darwin")
	decl.Platforms = map[string][]Platform{"tun": {PlatformLinux}}
	m.Runtimes[LegacyRuntimeName] = decl
	assert.Empty(t, problemsOf(t, m))
}

// The entries a host renders, in the manifest's order (decision 11).
func TestConfigurationOnAPlatform(t *testing.T) {
	m := Manifest{Configuration: []ConfigurationFile{
		{Template: "a.tmpl", Target: "/etc/demo/a"},
		{Template: "linux.tmpl", Target: "/etc/demo/resolv.conf", Platforms: []Platform{PlatformLinux}},
		{Template: "darwin.tmpl", Target: "/etc/demo/resolv.conf", Platforms: []Platform{PlatformDarwin}},
		{Template: "b.tmpl", Target: "/etc/demo/b"},
	}}
	templates := func(entries []ConfigurationFile) []string {
		var out []string
		for _, c := range entries {
			out = append(out, c.Template)
		}
		return out
	}
	assert.Equal(t, []string{"a.tmpl", "darwin.tmpl", "b.tmpl"}, templates(m.ConfigurationOn("darwin")))
	assert.Equal(t, []string{"a.tmpl", "linux.tmpl", "b.tmpl"}, templates(m.ConfigurationOn("linux")))
}

// Two entries may name one target when no platform renders both. Load refuses
// an overlap only when either names its platforms, so a release using none of
// this loads as before (decision 11).
func TestTwoEntriesShareATargetOnlyOnDisjointPlatforms(t *testing.T) {
	with := func(entries ...ConfigurationFile) Manifest {
		m := onBothPlatforms()
		m.Configuration = entries
		return m
	}
	entry := func(target string, platforms ...Platform) ConfigurationFile {
		return ConfigurationFile{Template: "t.tmpl", Target: target, Platforms: platforms}
	}

	assert.Empty(t, problemsOf(t, with(entry("/etc/demo/resolv.conf", PlatformLinux), entry("/etc/demo/resolv.conf", PlatformDarwin))))
	assert.Contains(t, problemsOf(t, with(entry("/etc/demo/resolv.conf", PlatformLinux), entry("/etc/demo/resolv.conf"))),
		"configuration[1].target: names the file configuration[0] does, and both render on linux")
	assert.Contains(t, problemsOf(t, with(entry("/etc/demo/resolv.conf", PlatformLinux), entry("/etc/demo/./resolv.conf", PlatformLinux))),
		"configuration[1].target: names the file configuration[0] does, and both render on linux")
	assert.Empty(t, problemsOf(t, with(entry("/etc/demo/resolv.conf"), entry("/etc/demo/resolv.conf"))),
		"two entries naming no platforms are left to the render, as before")
}

// A manager before the floor cannot decode a mapping in `files` or a
// configuration entry's platforms, so a release writing either declares the
// floor, and it refuses the release as too new instead (decision 16).
func TestPlatformFilesNeedTheFloor(t *testing.T) {
	floor := "compatibility.min_manager_version: must be at least " + PlatformFilesMinManagerVersion

	m := onBothPlatforms()
	decl := m.Runtimes[LegacyRuntimeName]
	decl.Profiles = map[string][]RuntimeFile{"tun": {restricted("compose/tun.yaml", PlatformLinux), {File: "compose/dns.yaml"}}}
	m.Runtimes[LegacyRuntimeName] = decl
	assert.Empty(t, problemsOf(t, m))
	m.Compatibility.MinManagerVersion = MustParseVersion("0.23.0")
	assert.Contains(t, problemsOf(t, m), floor)

	// Written empty is still written.
	m = onBothPlatforms()
	m.Configuration = []ConfigurationFile{{Template: "t.tmpl", Target: "/etc/demo/t", Platforms: []Platform{}}}
	m.Compatibility.MinManagerVersion = MustParseVersion("0.23.0")
	assert.Contains(t, problemsOf(t, m), floor)

	m = onBothPlatforms()
	m.Configuration = []ConfigurationFile{{Template: "t.tmpl", Target: "/etc/demo/t"}}
	m.Compatibility.MinManagerVersion = MustParseVersion("0.23.0")
	assert.NotContains(t, problemsOf(t, m), floor, "a release naming no platforms needs no floor")
}
