package main

import (
	"strings"
	"testing"
)

// abiPages is two pages, each naming the variables given as code spans.
func abiPages(hooks, variables []string) []page {
	spans := func(names []string) map[string]bool {
		out := map[string]bool{}
		for _, n := range names {
			out["<PRODUCT>_"+n] = true
		}
		return out
	}
	return []page{
		{Rel: "reference/hooks.md", Code: spans(hooks)},
		{Rel: "reference/variables.md", Code: spans(variables)},
	}
}

func undocumented(rep report, group, name string) bool {
	for _, p := range rep.problems[group] {
		if strings.Contains(p, "`"+name+"`") {
			return true
		}
	}
	return false
}

// A hook variable documented on the variables page alone is not documented
// where an author of a hook looks, and the check says so (.telltale/specs/0080-values-a-release-reads-about-its-host-and-runtime-and-files-per-platform/logs/rfc-0080.md,
// the docs-check that §6 asks for). The populated environment the check builds
// sets the host and the runtime, or it could not see them at all.
func TestTheHookABIIsHeldToTheHooksPage(t *testing.T) {
	var rep report
	checkHookEnv(&rep, abiPages(nil, []string{"PLATFORM", "ARCHITECTURE", "RUNTIME"}))
	for _, name := range []string{"PLATFORM", "ARCHITECTURE", "RUNTIME"} {
		if !undocumented(rep, "hook ABI", name) {
			t.Errorf("%s on the variables page alone passed the hook check", name)
		}
	}
}

// And the other way round: an interpolation variable on the hooks page alone is not
// in the interpolation reference.
func TestTheInterpolationVariablesAreHeldToTheVariablesPage(t *testing.T) {
	var rep report
	checkComposeVars(&rep, abiPages([]string{"PLATFORM", "ARCHITECTURE"}, nil))
	for _, name := range []string{"PLATFORM", "ARCHITECTURE"} {
		if !undocumented(rep, "compose ABI", name) {
			t.Errorf("%s on the hooks page alone passed the interpolation check", name)
		}
	}
}

// A variable a runtime adds to the hook environment belongs to the hook ABI
// too, so it is held to the hooks page as the core set is (#620).
func TestARuntimesHookVariablesAreHeldToTheHooksPage(t *testing.T) {
	var rep report
	checkRuntimeHookVars(&rep, abiPages(nil, []string{"COMPOSE_PROJECT"}))
	if !undocumented(rep, "hook ABI", "COMPOSE_PROJECT") {
		t.Error("a runtime's hook variable on the variables page alone passed the hook check")
	}
}
