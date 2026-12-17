package domain

import (
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// manifestWithSteps is a release with a tun profile beside the base files,
// declaring steps (RFC 0075 §5.1).
func manifestWithSteps(steps ...BootStepSpec) Manifest {
	m := validManifest()
	decl := m.Runtimes[LegacyRuntimeName]
	decl.Profiles = map[string][]RuntimeFile{"tun": {{File: "compose/tun.yaml"}}, "plain": {{File: "compose/plain.yaml"}}}
	m.Runtimes[LegacyRuntimeName] = decl
	m.Boot = steps
	m.Compatibility.MinManagerVersion = MustParseVersion(BootMinManagerVersion)
	return m
}

func killswitch() BootStepSpec {
	return BootStepSpec{Name: "killswitch", Stage: BootBeforeNetwork, Command: []string{"hooks/boot-killswitch"}}
}

func TestAWellFormedStepValidatesAndTakesTheDefaults(t *testing.T) {
	m := manifestWithSteps(killswitch(), BootStepSpec{
		Name: "modules", Stage: BootBeforeServices, Command: []string{"hooks/load-modules", "--wait"},
		Profiles: []string{"tun"}, Platforms: []Platform{PlatformLinux}, Timeout: Duration(10 * time.Second),
		OnFailure: BootHoldServices,
	})
	require.NoError(t, m.Validate())
	assert.Equal(t, DefaultBootTimeout, m.Boot[0].EffectiveTimeout())
	assert.Equal(t, BootContinue, m.Boot[0].EffectiveOnFailure())
	assert.Equal(t, 10*time.Second, m.Boot[1].EffectiveTimeout())
	assert.Equal(t, BootHoldServices, m.Boot[1].EffectiveOnFailure())
	assert.Equal(t, "hooks/load-modules --wait", m.Boot[1].CommandLine())
}

func TestAMalformedStepIsRefusedByField(t *testing.T) {
	with := func(edit func(*BootStepSpec)) BootStepSpec {
		s := killswitch()
		edit(&s)
		return s
	}
	cases := map[string]struct {
		step BootStepSpec
		want string
	}{
		"no name":               {with(func(s *BootStepSpec) { s.Name = "" }), `boot[0].name: "" is not a valid step name`},
		"upper-case name":       {with(func(s *BootStepSpec) { s.Name = "Kill" }), "boot[0].name: \"Kill\" is not a valid step name"},
		"dotted name":           {with(func(s *BootStepSpec) { s.Name = "kill.switch" }), "is not a valid step name"},
		"no stage":              {with(func(s *BootStepSpec) { s.Stage = "" }), "boot[0].stage: is required (before-network or before-services)"},
		"unknown stage":         {with(func(s *BootStepSpec) { s.Stage = "after-services" }), `boot[0].stage: must be before-network or before-services, got "after-services"`},
		"no command":            {with(func(s *BootStepSpec) { s.Command = nil }), "boot[0].command: is required"},
		"absolute command":      {with(func(s *BootStepSpec) { s.Command = []string{"/usr/sbin/nft"} }), "boot[0].command[0]: must be relative"},
		"escaping command":      {with(func(s *BootStepSpec) { s.Command = []string{"../nft"} }), "boot[0].command[0]: must not escape"},
		"quote in command":      {with(func(s *BootStepSpec) { s.Command = []string{`hooks/it's`} }), "boot[0].command[0]: must not hold a quote"},
		"backslash in command":  {with(func(s *BootStepSpec) { s.Command = []string{`hooks/a\b`} }), "boot[0].command[0]: must not hold a quote"},
		"control in command":    {with(func(s *BootStepSpec) { s.Command = []string{"hooks/a\tb"} }), "boot[0].command[0]: must not hold a quote"},
		"NUL in an argument":    {with(func(s *BootStepSpec) { s.Command = []string{"hooks/x", "ok", "a\x00b"} }), "boot[0].command[2]: holds a NUL"},
		"empty profiles":        {with(func(s *BootStepSpec) { s.Profiles = []string{} }), "boot[0].profiles: must list at least one profile"},
		"undeclared profile":    {with(func(s *BootStepSpec) { s.Profiles = []string{"wg"} }), `boot[0].profiles: names "wg", which no runtime's profiles declare`},
		"profile twice":         {with(func(s *BootStepSpec) { s.Profiles = []string{"tun", "tun"} }), `boot[0].profiles: lists "tun" twice`},
		"empty platforms":       {with(func(s *BootStepSpec) { s.Platforms = []Platform{} }), "boot[0].platforms: must list at least one platform"},
		"unknown platform":      {with(func(s *BootStepSpec) { s.Platforms = []Platform{"freebsd"} }), `boot[0].platforms: "freebsd" is not a platform`},
		"platform not released": {with(func(s *BootStepSpec) { s.Platforms = []Platform{PlatformDarwin} }), "boot[0].platforms: lists darwin, which requirements.platforms does not"},
		"darwin even if made":   {with(func(s *BootStepSpec) { s.Platforms = []Platform{PlatformDarwin} }), "boot[0].platforms: may name linux alone"},
		"negative timeout":      {with(func(s *BootStepSpec) { s.Timeout = -1 }), "boot[0].timeout: must be positive"},
		"timeout past the cap":  {with(func(s *BootStepSpec) { s.Timeout = Duration(MaxBootTimeout + time.Second) }), "boot[0].timeout: must be at most 2m0s"},
		"unknown on_failure":    {with(func(s *BootStepSpec) { s.OnFailure = "halt" }), `boot[0].on_failure: must be continue or hold-services, got "halt"`},
		"hold before network":   {with(func(s *BootStepSpec) { s.OnFailure = BootHoldServices }), "boot[0].on_failure: may be hold-services only at before-services"},
		"empty undo":            {with(func(s *BootStepSpec) { s.Undo = []string{} }), "boot[0].undo: must name a command; omit it for a step with no undo"},
		"absolute undo":         {with(func(s *BootStepSpec) { s.Undo = []string{"/usr/sbin/nft"} }), "boot[0].undo[0]: must be relative"},
		"escaping undo":         {with(func(s *BootStepSpec) { s.Undo = []string{"../nft"} }), "boot[0].undo[0]: must not escape"},
		"quote in undo":         {with(func(s *BootStepSpec) { s.Undo = []string{`hooks/it's`} }), "boot[0].undo[0]: must not hold a quote"},
		"NUL in an undo's arg":  {with(func(s *BootStepSpec) { s.Undo = []string{"hooks/x", "a\x00b"} }), "boot[0].undo[1]: holds a NUL"},
	}
	for label, tc := range cases {
		t.Run(label, func(t *testing.T) {
			m := manifestWithSteps(tc.step)
			err := m.Validate()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestTwoStepsOfOneNameAreRefused(t *testing.T) {
	second := killswitch()
	second.Stage = BootBeforeServices
	m := manifestWithSteps(killswitch(), second)
	err := m.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), `boot[1].name: repeats the step "killswitch"`)
}

// The release is made for linux and darwin, and a step runs on linux alone, so
// a step that names no platforms inherits darwin and is refused: it narrows to
// [linux] (§5.1).
func TestAStepOfAReleaseMadeForAMacNarrowsToLinux(t *testing.T) {
	m := manifestWithSteps(killswitch())
	m.Requirements.Platforms = []Platform{PlatformLinux, PlatformDarwin}
	err := m.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boot[0].platforms: may name linux alone, since a boot step runs under "+
		"systemd's system manager; the step is for linux, darwin, so narrow it with `platforms: [linux]`")

	m.Boot[0].Platforms = []Platform{PlatformLinux}
	require.NoError(t, m.Validate())
}

// Each step's timeout counts twice, its start and its stop, and a stage's
// steps may declare 5m between them (decision 7). The other stage's do not
// count against it.
func TestAStageMayDeclareFiveMinutesCountingEachStepTwice(t *testing.T) {
	step := func(name string, stage BootStage, timeout time.Duration) BootStepSpec {
		return BootStepSpec{Name: name, Stage: stage, Command: []string{"hooks/x"}, Timeout: Duration(timeout)}
	}
	at := manifestWithSteps(
		step("a", BootBeforeNetwork, 2*time.Minute), step("b", BootBeforeNetwork, 30*time.Second),
		step("c", BootBeforeServices, 2*time.Minute), step("d", BootBeforeServices, 30*time.Second),
	)
	require.NoError(t, at.Validate(), "4m+1m at each stage is at the bound")

	over := manifestWithSteps(
		step("a", BootBeforeNetwork, 2*time.Minute), step("b", BootBeforeNetwork, 31*time.Second),
		step("c", BootBeforeServices, 2*time.Minute),
	)
	err := over.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boot: may take at most 5m0s at before-network, each step's timeout "+
		"counted twice for its start and its stop, and twice more for an undo, and its steps there add up to 5m2s")
	assert.NotContains(t, err.Error(), "at before-services")

	// The default counts too: six steps at 30s each are 6m.
	var defaults []BootStepSpec
	for _, name := range strings.Split("a b c d e f", " ") {
		defaults = append(defaults, step(name, BootBeforeServices, 0))
	}
	six := manifestWithSteps(defaults...)
	err = six.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at before-services")
}

func TestStepsAreChosenBySelectionAndPlatformInListOrder(t *testing.T) {
	m := manifestWithSteps(
		BootStepSpec{Name: "always", Stage: BootBeforeServices, Command: []string{"hooks/x"}},
		BootStepSpec{Name: "tun", Stage: BootBeforeNetwork, Command: []string{"hooks/x"}, Profiles: []string{"tun"}},
		BootStepSpec{Name: "either", Stage: BootBeforeNetwork, Command: []string{"hooks/x"}, Profiles: []string{"plain", "tun"}},
	)
	names := func(steps []BootStepSpec) []string {
		var out []string
		for _, s := range steps {
			out = append(out, s.Name)
		}
		return out
	}
	assert.Equal(t, []string{"always", "tun", "either"}, names(m.BootStepsFor([]string{"tun"}, "linux")))
	assert.Equal(t, []string{"always", "either"}, names(m.BootStepsFor([]string{"plain"}, "linux")))
	assert.Equal(t, []string{"always"}, names(m.BootStepsFor(nil, "linux")))
	assert.Empty(t, m.BootStepsFor([]string{"tun"}, "darwin"), "the release is made for linux alone")

	// A release made for both, its steps narrowed to linux, installs none on
	// a Mac.
	m.Requirements.Platforms = []Platform{PlatformLinux, PlatformDarwin}
	for i := range m.Boot {
		m.Boot[i].Platforms = []Platform{PlatformLinux}
	}
	assert.Empty(t, m.BootStepsFor([]string{"tun"}, "darwin"))
	assert.Len(t, m.BootStepsFor([]string{"tun"}, "linux"), 3)
}

// A step with an undo counts four times: its start, the SIGTERM a hung start
// ignores, its undo, and the undo's (.telltale/specs/0075-boot-steps-a-release-declares-run-at-a-named-stage-of-host-boot/logs/rfc-0075.md, 18:35:30Z).
func TestAStepWithAnUndoCountsFourTimesAgainstItsStage(t *testing.T) {
	undone := BootStepSpec{Name: "a", Stage: BootBeforeNetwork, Command: []string{"hooks/x"},
		Undo: []string{"hooks/x", "--undo"}, Timeout: Duration(time.Minute)}
	plain := BootStepSpec{Name: "b", Stage: BootBeforeNetwork, Command: []string{"hooks/x"}, Timeout: Duration(30 * time.Second)}
	at := manifestWithSteps(undone, plain)
	require.NoError(t, at.Validate(), "4m+1m is at the bound")
	assert.Equal(t, "hooks/x --undo", at.Boot[0].UndoLine())

	plain.Timeout = Duration(31 * time.Second)
	over := manifestWithSteps(undone, plain)
	err := over.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "its steps there add up to 5m2s")
}

// A step needs the manager that installs it: an older one would install the
// release and never write its steps (decision 14).
func TestAStepNeedsTheManagerThatInstallsIt(t *testing.T) {
	m := manifestWithSteps(killswitch())
	m.Compatibility.MinManagerVersion = MustParseVersion("0.22.0")
	err := m.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "compatibility.min_manager_version: must be at least 0.23.0, because the "+
		"release declares boot steps and an older manager does not install them")

	none := validManifest()
	none.Compatibility.MinManagerVersion = MustParseVersion("0.22.0")
	require.NoError(t, none.Validate(), "a release with no step needs no floor")
}
