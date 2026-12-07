package main

import (
	"slices"
	"strings"
	"testing"
)

// RFC 0023 decision 7a was OPEN because the draft assumed a mechanism that does
// not exist: it said the string `docker` was already forbidden above the
// adapters, and §2 measured that depguard is an import linter and cannot see a
// name. These tests are what makes the replacement real — decision 7a's
// "deliberately failing fixture", in both of the rule's halves.

// TestTheInventoryMatchesTheTree is the drift gate, and the reason the number
// in RFC 0023 P1 stays true after the wave that produced it.
//
// Both directions. A new leak fails because it is not listed; a *fixed* leak
// fails because its entry is stale — an allowlist checked one way only ever
// grows, and this list exists to shrink.
func TestTheInventoryMatchesTheTree(t *testing.T) {
	found, err := Check("../..")
	if err != nil {
		t.Fatal(err)
	}

	unexpected, stale := reconcile(found, allowed())

	for _, f := range unexpected {
		t.Errorf("not in the inventory: %s", f)
	}
	for _, s := range stale {
		t.Errorf("inventory entry describes something that no longer exists: %s\n"+
			"delete it — the number is meant to fall", s)
	}
}

// TestEveryEntryCarriesItsClassificationAndItsExit.
//
// The inventory's value is not the list of names, which a grep produces in a
// second. It is that each name was *decided about*: port-shaped means a rename,
// compose-shaped means it moves below the boundary, catalogue means it stays.
// An entry with no reason is a name somebody added to make the build pass.
func TestEveryEntryCarriesItsClassificationAndItsExit(t *testing.T) {
	for _, e := range inventory {
		switch e.Class {
		case PortShaped, ComposeShaped, Catalogue:
		default:
			t.Errorf("%s %s: unclassified (%q)", e.File, e.Symbol, e.Class)
		}
		if len(strings.TrimSpace(e.Why)) < 40 {
			t.Errorf("%s %s: no real reason given: %q", e.File, e.Symbol, e.Why)
		}
		// A catalogue entry is the one class with nothing to remove it:
		// a table of tool names grows when a runtime is added.
		if e.Class != Catalogue && strings.TrimSpace(e.Removes) == "" {
			t.Errorf("%s %s: classified %s with no exit — what takes it off the list?",
				e.File, e.Symbol, e.Class)
		}
	}
}

func TestAVocabularyLeakIsCaught(t *testing.T) {
	found, err := Check("testdata/leaky")
	if err != nil {
		t.Fatal(err)
	}

	want := []string{
		"type ComposeStack",
		"field QuadletUnits",
		"field DockerHost",
		"func PodmanSocket",
		"name composeFiles", // `:=` is a declaration too

		// A checker that read only declarations would pass a file called
		// podman.go whose every symbol was neutrally named -- and the
		// loudest leak in the real tree is a file name, not a symbol.
		"file quadlet_helpers.go",
		"package composeui",

		// The native runtimes' words, before either adapter runs a service
		// (RFC 0074 decision 38).
		"func launchdLabel",
		`literal "scm"`,
	}
	for _, w := range want {
		if !hasSymbol(found, w) {
			t.Errorf("the checker did not see %q", w)
		}
	}
}

// TestABranchOnRuntimeKindIsCaught is decision 7 itself.
//
// A conditional on runtime kind above the adapters is the abstraction failing in
// the one way that looks like progress, so it is the rule with no allowlist —
// asserted here by running the fixture through `reconcile`, which is what
// decides whether a finding can be silenced.
func TestABranchOnRuntimeKindIsCaught(t *testing.T) {
	found, err := Check("testdata/leaky")
	if err != nil {
		t.Fatal(err)
	}

	var branches []Finding
	for _, f := range found {
		if f.Rule == "branch" {
			branches = append(branches, f)
		}
	}
	// `kind == "compose"`, `"podman" == kind`, `kind != "quadlet"` and a case
	// clause. Reversed and negated are the same decision, and a rule that
	// only matched the textbook spelling would be a rule with three ways
	// around it.
	if len(branches) != 4 {
		t.Fatalf("want the three comparisons and the case, got %d: %v", len(branches), branches)
	}

	// Handed an allowlist that *does* list every branch, by position and
	// symbol, exactly as a vocabulary entry would be listed. They must be
	// reported anyway.
	//
	// Against the real inventory this proves nothing: there is no branch
	// entry, so a finding lands in `unexpected` whether the rule refusing to
	// allowlist branches exists or not. Deleting that rule survived the
	// mutation sweep until this test handed reconcile the allowlist.
	silenced := map[string]Entry{}
	for _, b := range branches {
		silenced[b.File+"\x00"+b.Symbol] = Entry{
			File: b.File, Symbol: b.Symbol, Class: PortShaped,
			Why: "an entry somebody added to make the build pass", Removes: "n/a",
		}
	}

	unexpected, _ := reconcile(found, silenced)
	for _, b := range branches {
		if !containsFinding(unexpected, b) {
			t.Errorf("%s was allowlisted; a runtime branch must not be", b)
		}
	}
}

// TestTheIndirectRuntimeBranchIsCaughtByItsValue.
//
// `const defaultRuntime = "compose"` then `if kind == defaultRuntime` defeats
// both of the other rules on purpose: the name is neutral, so the vocabulary
// rule is silent, and the comparison is against an identifier, so the branch
// rule is too. Resolving the constant would need type information and would
// still miss one imported from another package.
//
// So the value is what gets caught, and this test states the limit as much as
// the guarantee: **the comparison is not reported, the constant is.** A reader
// who expects a "branch" finding here and sees none should find this test
// rather than conclude the rule is broken.
func TestTheIndirectRuntimeBranchIsCaughtByItsValue(t *testing.T) {
	found, err := Check("testdata/leaky")
	if err != nil {
		t.Fatal(err)
	}

	if !hasSymbol(found, `literal "compose"`) {
		t.Error("the constant holding the runtime's name was not reported")
	}
	// And the escaped spelling, which `strings.Trim` could not unquote.
	if !hasSymbol(found, `literal "\x64ocker"`) {
		t.Error(`"\x64ocker" was not recognised as the string docker`)
	}

	for _, f := range found {
		if f.Rule == "branch" && strings.Contains(f.Symbol, "defaultRuntime") {
			t.Errorf("the branch rule reported %s; if it can now resolve constants, "+
				"this test and the comment on rule 3 are both out of date", f)
		}
		// `"quadlet" + "-unit"` is a literal, and concatenation is not
		// comparison. Without the operator guard the branch rule reads
		// every concatenated string as a decision.
		if f.Rule == "branch" && f.Word == "quadlet" && f.Line == 22 {
			t.Errorf("a concatenation was reported as a branch: %s", f)
		}
	}
}

// TestAValueInATestIsNotALeak.
//
// The one place the rules differ, and it needs a reason rather than an
// exemption. A test *name* saying "compose" establishes vocabulary, so rule 1
// covers tests. A test *value* saying "compose" is the fixture's subject: a
// manifest whose runtime is Compose has to say so, and flagging it would demand
// that tests describe something they are not testing.
func TestAValueInATestIsNotALeak(t *testing.T) {
	found, err := Check("testdata/clean")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("a value in a test file was reported: %s", f)
	}
}

// TestProseIsNotABranch pins the precision the branch rule needs to be usable.
//
// Go spells string concatenation with the same node as comparison, so the first
// version of this rule reported every help string that mentioned Docker — nine
// of them, none a decision about anything. A rule that cries wolf on the
// command's own `--help` text is a rule somebody switches off.
func TestProseIsNotABranch(t *testing.T) {
	found, err := Check("testdata/clean")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		t.Errorf("prose reported as a finding: %s", f)
	}
}

// TestAnAdapterMayNameItsRuntime.
//
// The boundary is the whole point: an adapter that could not say "quadlet"
// would be an adapter that could not do its job. If this fails, the rule has
// stopped being about the boundary and started being about the word.
func TestAnAdapterMayNameItsRuntime(t *testing.T) {
	found, err := Check("testdata/leaky")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if strings.Contains(f.File, "internal/adapters/") {
			t.Errorf("an adapter was reported: %s", f)
		}
	}
}

// TestAFixedLeakFailsUntilTheInventoryCatchesUp drives the stale direction,
// which the real tree cannot exercise: today every entry matches something.
func TestAFixedLeakFailsUntilTheInventoryCatchesUp(t *testing.T) {
	found, err := Check("testdata/clean") // nothing at all
	if err != nil {
		t.Fatal(err)
	}

	_, stale := reconcile(found, allowed())
	if len(stale) != len(inventory) {
		t.Fatalf("want every entry reported stale against an empty tree, got %d of %d",
			len(stale), len(inventory))
	}

	// And it says the entry is gone rather than under-counted. Detection
	// does not need this branch -- "found 0 of 1" is also less than one, so
	// the partial case catches a vanished entry too -- which is exactly why
	// the wording needs a test: a mutation deleting the branch changed only
	// the sentence an engineer reads, and passed.
	for _, s := range stale {
		if strings.Contains(s, "claims") {
			t.Errorf("a wholly absent entry was reported as a miscount: %q", s)
		}
		if !strings.Contains(s, ": ") {
			t.Errorf("the stale report does not name file and symbol: %q", s)
		}
	}
}

// TestTheGateFailsAndSaysWhere is the end-to-end shape CI depends on.
//
// The rules were tested through `Check` and `reconcile`, which is the analysis.
// This is the part an engineer actually meets: a non-zero exit, and a message
// naming the file, the line and what to do. A checker that is right and
// illegible gets suppressed rather than obeyed.
func TestTheGateFailsAndSaysWhere(t *testing.T) {
	var out strings.Builder

	err := run("testdata/leaky", &out)
	if err == nil {
		t.Fatal("a tree full of leaks passed")
	}

	report := out.String() + err.Error()
	for _, want := range []string{
		"internal/ports/runtime.go", // the file
		"type ComposeStack",         // the symbol
		"quadlet",                   // the word that triggered it
		"inventory.go",              // where to record a decision
		"decision 7",                // and the one rule with no such option
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report does not mention %q:\n%s", want, report)
		}
	}
}

// TestTheGatePassesOnThisRepository is the same path over the real tree, which
// is what makes `just runtime-check` in CI a check rather than a hope.
func TestTheGatePassesOnThisRepository(t *testing.T) {
	var out strings.Builder
	if err := run("../..", &out); err != nil {
		t.Fatalf("%v\n%s", err, out.String())
	}
	if !strings.Contains(out.String(), "0 runtime branches") {
		t.Errorf("the summary does not report the branch count: %q", out.String())
	}
}

// TestTheInventoryPrintsAsATable.
//
// `just runtime-inventory` is P1's readable deliverable — the list, with each
// entry's class and its exit. It had no test at all, which coverage found and
// the mutation sweep could not: nothing I thought to break lived here.
func TestTheInventoryPrintsAsATable(t *testing.T) {
	var out strings.Builder
	printInventory(&out)
	printed := out.String()

	rows := strings.Count(printed, "\n| `")
	if rows != len(inventory) {
		t.Errorf("printed %d rows for %d entries", rows, len(inventory))
	}

	total := 0
	for _, c := range counts() {
		total += c.N
		if !strings.Contains(printed, string(c.Class)) {
			t.Errorf("the summary omits the %s class", c.Class)
		}
	}

	// Mentions, not rows: an entry may stand for a name that appears twice
	// in one file. The two numbers differing is the design; a class the
	// summary does not print would make them differ for the wrong reason,
	// which is what this compares against.
	mentions := 0
	for _, e := range inventory {
		mentions += e.Count()
	}
	if total != mentions {
		t.Errorf("the class counts total %d, the entries account for %d mentions — "+
			"an entry is classified as something the summary does not print",
			total, mentions)
	}
	if total < len(inventory) {
		t.Errorf("fewer mentions (%d) than entries (%d)", total, len(inventory))
	}
}

// TestAnEntryStopsCoveringWhatItNoLongerCovers.
//
// An entry may stand for a name that appears twice in one file, because the key
// is file and symbol rather than file and line — a line number churns whenever
// anything above it moves. The cost is that deleting *one* of the two leaves the
// entry matching, and the list quietly claims a mention that is gone. Declared
// counts close that, and this drives the case the real tree cannot.
func TestAnEntryStopsCoveringWhatItNoLongerCovers(t *testing.T) {
	twice := Entry{
		File: "internal/x/y.go", Symbol: `literal "docker"`, Class: Catalogue,
		Why:         "a name appearing twice in one file, which is what Count exists for",
		Occurrences: 2,
	}
	known := map[string]Entry{twice.File + "\x00" + twice.Symbol: twice}
	one := Finding{Rule: "literal", File: twice.File, Line: 10, Symbol: twice.Symbol, Word: "docker"}

	// Both present: nothing to report.
	if u, s := reconcile([]Finding{one, {Rule: "literal", File: twice.File, Line: 20,
		Symbol: twice.Symbol, Word: "docker"}}, known); len(u) != 0 || len(s) != 0 {
		t.Errorf("two of two reported something: %v %v", u, s)
	}

	// One removed: the entry over-claims and must say so.
	_, stale := reconcile([]Finding{one}, known)
	if len(stale) != 1 || !strings.Contains(stale[0], "claims 2, found 1") {
		t.Errorf("a half-fixed entry was not reported: %v", stale)
	}

	// A third appears: the surplus is a new mention, not a covered one.
	three := []Finding{one, one, one}
	unexpected, _ := reconcile(three, known)
	if len(unexpected) != 1 {
		t.Errorf("want the surplus reported once, got %d", len(unexpected))
	}
}

func hasSymbol(found []Finding, symbol string) bool {
	return slices.ContainsFunc(found, func(f Finding) bool { return f.Symbol == symbol })
}

func containsFinding(list []Finding, want Finding) bool { return slices.Contains(list, want) }
