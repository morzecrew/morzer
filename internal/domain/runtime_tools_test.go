package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Tools per runtime (#697, .telltale/logs/issue-697.md): a release pins the tools its
// Compose installations were tested with, and its launchd installations are
// not asked for them.

// twoRuntimesWithTools is #697's release: docker and compose pinned for
// Compose, jq for every runtime, and launchd beside them.
func twoRuntimesWithTools(t *testing.T) Manifest {
	m := validManifest()
	m.Compatibility.MinManagerVersion = MustParseVersion(RuntimeToolsMinManagerVersion)
	m.Requirements.Tools = map[string]Constraint{"jq": constraint(t, ">=1.6"), "docker": constraint(t, ">=24.0.0")}
	decl := m.Runtimes[LegacyRuntimeName]
	decl.Requirements = &RuntimeRequirements{Tools: map[string]Constraint{
		"docker": constraint(t, ">=28.0.0"), "compose": constraint(t, ">=2.35.0"),
	}}
	m.Runtimes[LegacyRuntimeName] = decl
	m.Runtimes["launchd"] = RuntimeDecl{Files: []RuntimeFile{{File: "services.yaml"}}}
	return m
}

func TestEachRuntimeIsCheckedForTheToolsItNeeds(t *testing.T) {
	m := twoRuntimesWithTools(t)
	require.NoError(t, m.Validate())

	names := func(tools map[string]Constraint) map[string]string {
		out := map[string]string{}
		for name, c := range tools {
			out[name] = c.String()
		}
		return out
	}
	assert.Equal(t, map[string]string{"docker": ">=28.0.0", "compose": ">=2.35.0", "jq": ">=1.6"},
		names(m.ToolsFor(LegacyRuntimeName)), "the runtime's docker replaces the release's, and jq is kept")
	assert.Equal(t, map[string]string{"docker": ">=24.0.0", "jq": ">=1.6"}, names(m.ToolsFor("launchd")),
		"a runtime that names no tools of its own is held to the release's")

	// A release with no tools of its own still holds a runtime to its own.
	m.Requirements.Tools = nil
	assert.Equal(t, map[string]string{"docker": ">=28.0.0", "compose": ">=2.35.0"}, names(m.ToolsFor(LegacyRuntimeName)))
	m.Requirements.Tools = map[string]Constraint{"jq": constraint(t, ">=1.6")}

	// Read, not written: a caller cannot change the release by changing
	// what it was handed.
	m.ToolsFor(LegacyRuntimeName)["jq"] = constraint(t, ">=9")
	assert.Equal(t, ">=1.6", m.Requirements.Tools["jq"].String())
}

func TestARuntimesToolsNeedTheManagerThatReadsThem(t *testing.T) {
	problem := func(edit func(*Manifest)) string {
		m := twoRuntimesWithTools(t)
		edit(&m)
		err := m.Validate()
		require.Error(t, err)
		return err.Error()
	}

	assert.Contains(t, problem(func(m *Manifest) {
		m.Compatibility.MinManagerVersion = MustParseVersion(RuntimeDataMinManagerVersion)
	}), "compatibility.min_manager_version: must be at least "+RuntimeToolsMinManagerVersion+
		", because a runtime declares requirements")

	for name, empty := range map[string]*RuntimeRequirements{"no tools key": {}, "no tool": {Tools: map[string]Constraint{}}} {
		assert.Contains(t, problem(func(m *Manifest) {
			decl := m.Runtimes["launchd"]
			decl.Requirements = empty
			m.Runtimes["launchd"] = decl
		}), "runtimes.launchd.requirements.tools: must name at least one tool", name)
	}

	m := twoRuntimesWithTools(t)
	m.Compatibility.MinManagerVersion = MustParseVersion(RuntimeDataMinManagerVersion)
	m.Runtimes[LegacyRuntimeName] = RuntimeDecl{Files: m.Runtimes[LegacyRuntimeName].Files}
	require.NoError(t, m.Validate())
	err := m.CheckNullKeys([][]string{{"runtimes", "launchd", "requirements"}})
	require.Error(t, err, "a key written as null is still one an older manager refuses")
	assert.Contains(t, err.Error(), "must be at least "+RuntimeToolsMinManagerVersion)
}
