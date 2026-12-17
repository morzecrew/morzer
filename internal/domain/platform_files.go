package domain

import (
	"encoding/json"
	"fmt"
	"maps"
	"path"
	"slices"
)

// RuntimeFile is one entry of a runtime's `files` list, or of a profile's: a
// path into the release, and the platforms it is layered on (RFC 0080 decision
// 4). Platforms nil is every platform the release runs on, which is what a
// plain path says.
//
// An entry of the one list rather than a sibling `platform_files` map, because
// Compose layers files in list order: a second list would need a rule for
// where a platform's files go, and some release would need the other rule.
type RuntimeFile struct {
	File      string     `yaml:"file" json:"file"`
	Platforms []Platform `yaml:"platforms" json:"platforms,omitempty"`
}

// UnmarshalYAML accepts a path, or a mapping of `file` and `platforms`.
//
// A mapping that leaves `platforms` out decodes it as a list written empty,
// which validation refuses: the plain path is the spelling for every platform,
// and a second one would be a mapping a manager before the floor cannot decode
// with nothing to say why (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, a mapping with no platforms).
func (f *RuntimeFile) UnmarshalYAML(unmarshal func(any) error) error {
	var file string
	if err := unmarshal(&file); err == nil {
		*f = RuntimeFile{File: file}
		return nil
	}
	// A distinct type for the mapping arm, or unmarshal would recurse
	// through this method; and the decoder's own error, which keeps the
	// position of a typo, as ImageSpec keeps it.
	var mapping struct {
		File      string     `yaml:"file"`
		Platforms []Platform `yaml:"platforms"`
	}
	if err := unmarshal(&mapping); err != nil {
		return err
	}
	if mapping.Platforms == nil {
		mapping.Platforms = []Platform{}
	}
	*f = RuntimeFile{File: mapping.File, Platforms: mapping.Platforms}
	return nil
}

// MarshalJSON writes a plain path as the string it was, and only an entry
// restricted to platforms as an object. `release show --json` is read by other
// people's scripts, and a release using none of this publishes what it always
// did (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md, the JSON shape of a files entry).
func (f RuntimeFile) MarshalJSON() ([]byte, error) {
	if f.Platforms == nil {
		return json.Marshal(f.File)
	}
	type alias RuntimeFile
	return json.Marshal(alias(f))
}

// UnmarshalYAML decodes a `platforms` key written null as a list written
// empty, which validation refuses, as RuntimeFile's mapping does: a manager
// before the floor refuses the key whatever its value, so null must not read
// as the key left out.
func (c *ConfigurationFile) UnmarshalYAML(unmarshal func(any) error) error {
	type plain ConfigurationFile
	if err := unmarshal((*plain)(c)); err != nil {
		return err
	}
	var keys map[string]any
	if err := unmarshal(&keys); err != nil {
		return err
	}
	if _, written := keys["platforms"]; written && c.Platforms == nil {
		c.Platforms = []Platform{}
	}
	return nil
}

// MarshalYAML writes a file as MarshalJSON does. The support bundle writes the
// manifest as YAML, and a plain path written as a mapping with an empty list
// would read as a file on no platform.
func (f RuntimeFile) MarshalYAML() (any, error) {
	if f.Platforms == nil {
		return f.File, nil
	}
	type alias RuntimeFile
	return alias(f), nil
}

// On reports whether the file is layered on platform.
func (f RuntimeFile) On(platform string) bool { return onPlatform(f.Platforms, platform) }

// On reports whether the entry is rendered on platform.
func (c ConfigurationFile) On(platform string) bool { return onPlatform(c.Platforms, platform) }

func onPlatform(only []Platform, platform string) bool {
	return only == nil || slices.Contains(only, Platform(platform))
}

// ConfigurationOn is the configuration entries a host on platform renders, in
// the manifest's order: every loop that renders, compares, claims or attests
// them reads this, and load and `release verify` read every entry (RFC 0080
// decision 11).
func (m Manifest) ConfigurationOn(platform string) []ConfigurationFile {
	var out []ConfigurationFile
	for _, c := range m.Configuration {
		if c.On(platform) {
			out = append(out, c)
		}
	}
	return out
}

// declaresPlatformFiles reports whether a runtime file or a configuration
// entry writes `platforms`, empty included: an older manager refuses the key,
// not its contents.
func (m Manifest) declaresPlatformFiles() bool {
	written := func(files []RuntimeFile) bool {
		return slices.ContainsFunc(files, func(f RuntimeFile) bool { return f.Platforms != nil })
	}
	for _, c := range m.Configuration {
		if c.Platforms != nil {
			return true
		}
	}
	for _, decl := range m.DeclaredRuntimes() {
		if written(decl.Files) {
			return true
		}
		for _, files := range decl.Profiles {
			if written(files) {
				return true
			}
		}
	}
	return false
}

// checkFilePlatforms checks one file's or entry's platforms: the shape
// checkPlatforms checks, and each one within what the list it belongs to runs
// on (RFC 0080 decision 12).
func (v *validationErrors) checkFilePlatforms(field string, platforms, within []Platform, withinField string) {
	if platforms == nil {
		return
	}
	v.checkPlatforms(field, platforms)
	for _, p := range platforms {
		if slices.Contains(KnownPlatforms, p) && !slices.Contains(within, p) {
			v.add(field, "lists %s, which %s does not", p, withinField)
		}
	}
}

// checkRuntimeFiles checks a runtime's files and their platforms, and that no
// platform empties a list (RFC 0080 decisions 12 and 17). Compose given no file
// looks for one of its own, and could find the very file left out; a profile
// adding nothing on a platform it runs on would deploy the base topology
// quietly there.
func (v *validationErrors) checkRuntimeFiles(base string, decl RuntimeDecl, runsOn []Platform, runsOnField string) {
	known := slices.DeleteFunc(slices.Clone(runsOn), func(p Platform) bool { return !slices.Contains(KnownPlatforms, p) })
	for i, f := range decl.Files {
		field := fmt.Sprintf("%s.files[%d]", base, i)
		v.checkRelPath(field, f.File)
		v.checkFilePlatforms(field+".platforms", f.Platforms, runsOn, runsOnField)
	}
	for _, p := range known {
		if len(decl.Files) > 0 && !slices.ContainsFunc(decl.Files, func(f RuntimeFile) bool { return f.On(string(p)) }) {
			v.add(base+".files", "keeps no file on %s, which the release runs on; a runtime that never runs "+
				"on %s needs no platforms on its files", p, p)
		}
	}
	for _, profile := range slices.Sorted(maps.Keys(decl.Profiles)) {
		files := decl.Profiles[profile]
		field := base + ".profiles." + profile
		if len(files) == 0 {
			v.add(field, "must list at least one file")
		}
		within, withinField := runsOn, runsOnField
		narrowed, isNarrowed := decl.Platforms[profile]
		if isNarrowed {
			within, withinField = narrowed, base+".platforms."+profile
		}
		for i, f := range files {
			at := fmt.Sprintf("%s[%d]", field, i)
			v.checkRelPath(at, f.File)
			v.checkFilePlatforms(at+".platforms", f.Platforms, within, withinField)
			if !isNarrowed {
				continue
			}
			// A profile may be narrowed partly outside its runtime's
			// runs_on (RFC 0084 decision 5); its files stay within both.
			for _, p := range f.Platforms {
				if slices.Contains(narrowed, p) && !slices.Contains(runsOn, p) {
					v.add(at+".platforms", "lists %s, which %s does not", p, runsOnField)
				}
			}
		}
		for _, p := range known {
			if runs, _ := decl.ProfileRunsOn(profile, string(p)); runs && len(files) > 0 &&
				!slices.ContainsFunc(files, func(f RuntimeFile) bool { return f.On(string(p)) }) {
				v.add(field, "keeps no file on %s, where the profile runs; narrow it to the platforms it "+
					"has files for in %s.platforms", p, base)
			}
		}
	}
}

// checkTargetOverlap refuses two configuration entries for one file that one
// platform would both render, when either names its platforms. Two naming none
// are left to the render, so a release using none of this loads as before
// (RFC 0080 decision 11). One file is one path once cleaned, as the render
// judges it.
func (m Manifest) checkTargetOverlap(v *validationErrors) {
	runsOn := m.Requirements.RunsOn()
	renders := func(c ConfigurationFile) []Platform {
		if c.Platforms == nil {
			return runsOn
		}
		return c.Platforms
	}
	for j, b := range m.Configuration {
		for i, a := range m.Configuration[:j] {
			if a.Platforms == nil && b.Platforms == nil || a.Target == "" || path.Clean(a.Target) != path.Clean(b.Target) {
				continue
			}
			var both []Platform
			for _, p := range renders(a) {
				if slices.Contains(renders(b), p) && !slices.Contains(both, p) {
					both = append(both, p)
				}
			}
			if len(both) > 0 {
				v.add(fmt.Sprintf("configuration[%d].target", j), "names the file configuration[%d] does, and both "+
					"render on %s", i, JoinPlatforms(both))
			}
		}
	}
}

// declaresHookPlatforms reports whether an operation's step, a health check or
// a preflight check writes `platforms`: an older manager refuses the key.
func (m Manifest) declaresHookPlatforms() bool {
	for _, steps := range m.Operations {
		if slices.ContainsFunc(steps, func(s OperationSpec) bool { return s.Platforms != nil }) {
			return true
		}
	}
	for _, c := range m.Preflight {
		if c.Platforms != nil {
			return true
		}
	}
	return slices.ContainsFunc(m.Health.Checks, func(c HealthCheck) bool { return c.Platforms != nil })
}

// checkHookPlatforms checks an entry's platforms as a file entry's are
// checked, and refuses an entry run under the hook ABI where it would run on
// windows: no Windows host runs a hook yet, so a release that runs there
// narrows its hooks off it (RFC 0079 decision 6). Refused wherever the release
// is read, since it could never be installed where it names.
func (v *validationErrors) checkHookPlatforms(field string, platforms []Platform, hook bool, m *Manifest) {
	v.checkFilePlatforms(field+".platforms", platforms, m.Requirements.RunsOn(), "requirements.platforms")
	if !hook {
		return
	}
	switch {
	case platforms != nil && slices.Contains(platforms, PlatformWindows):
		v.add(field+".platforms", "lists windows, where no hook runs yet")
	case platforms == nil && slices.Contains(m.Requirements.RunsOn(), PlatformWindows):
		v.add(field, "runs on windows, which requirements.platforms lists and where no hook runs yet; "+
			"its platforms narrow it to the others")
	}
}
