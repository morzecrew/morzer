package ops

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/ports"
)

// The two kinds of deprecation an operator can be told about, and the one
// caller that publishes both. The field half is exercised end to end elsewhere;
// this is the half that cannot be, because `DeprecatedAPIVersions` is empty and
// will stay empty until an api_version is actually withdrawn.
//
// That emptiness is why the branch was never executed by any test, on this path
// or on the one it was moved from. A detection branch nothing runs is a branch
// nobody knows works, and this one only ever runs on the day it matters.

func warned(t *testing.T) (*Deps, *[]string) {
	t.Helper()
	bus := events.NewStrictBus()
	var seen []string
	bus.SubscribeFunc(func(e events.Event) {
		if e.Level == events.LevelWarn {
			seen = append(seen, e.Message)
		}
	})
	// Linux, which the example bundle is made for, whatever host runs this.
	return &Deps{Bus: bus, Platform: "linux"}, &seen
}

// mentions reports whether any warning carries want. Asserted on rather than
// counted, because a count cannot tell two different warnings from the same one
// published twice.
func mentions(seen []string, want string) bool {
	return slices.ContainsFunc(seen, func(s string) bool { return strings.Contains(s, want) })
}

// deprecateAPIVersion registers a stale api_version for one test and puts back
// whatever was there before.
//
// The map is empty today and this key is fabricated, so there is nothing to put
// back -- which is exactly why the restore is written this way. A test that
// deletes on the way out is correct only while the map stays empty, and "the
// map is empty" is a property of the production code that this test has no
// business depending on.
func deprecateAPIVersion(t *testing.T, v domain.APIVersion, warning string) {
	t.Helper()

	previous, had := domain.DeprecatedAPIVersions[v]
	domain.DeprecatedAPIVersions[v] = warning
	t.Cleanup(func() {
		if had {
			domain.DeprecatedAPIVersions[v] = previous
			return
		}
		delete(domain.DeprecatedAPIVersions, v)
	})
}

func TestADeprecatedAPIVersionReachesTheOperator(t *testing.T) {
	const stale = domain.APIVersion("morze.dev/v0alpha0")
	deprecateAPIVersion(t, stale, "upgrade the bundle to v1alpha1")

	d, seen := warned(t)
	d.warnDeprecations(domain.Manifest{APIVersion: stale})

	require.Len(t, *seen, 1, "a deprecated api_version must produce exactly one warning")
	assert.Contains(t, (*seen)[0], string(stale), "the warning must name the version that is deprecated")
	assert.Contains(t, (*seen)[0], "upgrade the bundle to v1alpha1",
		"and carry what the map says to do about it")
}

// Both kinds at once, which is the manifest a vendor who has migrated neither
// would ship: each is reported on its own rather than one masking the other.
// Only api_version deprecations reach a warning now.
//
// This asserted that the two kinds were independent, using `runtime:` as the
// field-level example -- the only one there has ever been. Decision 23 removed
// it, so the field half has no member to demonstrate with, and a manifest
// carrying `runtime:` is refused by Validate long before anything warns about
// it. What survives is the claim worth keeping: the api_version warning does
// not depend on a field deprecation existing beside it.
func TestAnAPIVersionDeprecationIsReportedOnItsOwn(t *testing.T) {
	const stale = domain.APIVersion("morze.dev/v0alpha0")
	deprecateAPIVersion(t, stale, "upgrade the bundle to v1alpha1")

	d, seen := warned(t)
	d.warnDeprecations(domain.Manifest{
		APIVersion: stale,
		Runtimes:   domain.Runtimes{"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}}},
	})

	require.Len(t, *seen, 1, "one deprecation, one warning: %v", *seen)
	assert.True(t, mentions(*seen, string(stale)),
		"the api_version warning must name the version: %v", *seen)
}

// A provider this manager does not have is refused by `release verify` and only
// warned about here: the release is already the operator's choice, and one
// that names it has run on the implementation this manager has all along.
func TestAnUnknownProviderIsWarnedAboutRatherThanRefused(t *testing.T) {
	d, seen := warned(t)
	d.warnDeprecations(domain.Manifest{Providers: domain.Providers{
		Secrets: domain.Provider{Name: "vault"},
		Backup:  domain.Provider{Name: "hooks"},
	}})

	require.Len(t, *seen, 1, "one unknown provider, one warning: %v", *seen)
	assert.True(t, mentions(*seen, `"vault"`), "the warning must name what was asked for: %v", *seen)
	assert.True(t, mentions(*seen, "sops-age"), "and what runs instead: %v", *seen)
}

// A legacy block produces no warning, because it is not deprecated -- it is
// refused. Pinned so that a reintroduced fold would show up as a warning
// nobody meant to restore.
func TestALegacyBlockWarnsAboutNothingBecauseItIsRefused(t *testing.T) {
	d, seen := warned(t)
	d.warnDeprecations(domain.Manifest{
		APIVersion: domain.APIVersionV1Alpha1,
		Runtime:    domain.RuntimeSpec{Files: []string{"compose.yaml"}},
	})

	assert.Empty(t, *seen,
		"`runtime:` stopped being read in 0.3.0; warning about it would offer "+
			"a grace period the loader will not honour")
}

// A manifest with nothing deprecated says nothing. The silent case is the one
// every real bundle takes today, so it is worth pinning rather than assuming.
func TestACurrentManifestProducesNoWarning(t *testing.T) {
	d, seen := warned(t)
	d.warnDeprecations(domain.Manifest{
		APIVersion: domain.APIVersionV1Alpha1,
		Runtimes:   domain.Runtimes{"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}}},
	})

	assert.Empty(t, *seen)
}

// Deps without a bus is every unit test that builds one by hand, and a warning
// is not worth a nil dereference on a path an operator is mid-install on.
func TestWarningWithoutABusIsNotAPanic(t *testing.T) {
	d := &Deps{}
	assert.NotPanics(t, func() {
		d.warnDeprecations(domain.Manifest{
			Runtime: domain.RuntimeSpec{Files: []string{"compose.yaml"}},
		})
	})
}

// countingSource records whether the plan reached for the bundle at all.
//
// The clitest for a remote reference asserts that no warning appears, and that
// assertion passes for two different reasons: the scheme guard declining, or a
// Fetch that fails because nothing serves `oci://` in a test. Measured — with
// the guard removed, that test still passed. So the guard needs a test that can
// see the difference, and the only observable that separates them is whether
// the source was asked.
type countingSource struct {
	ports.ReleaseSource
	fetches int
}

func (s *countingSource) Fetch(context.Context, ports.Ref, string) (ports.BundlePath, error) {
	s.fetches++
	return "", errors.New("no source in this test")
}

// A remote reference is declined before the source is touched.
//
// Not merely "no warning appears": no *pull* is attempted. That is the whole
// content of the decision -- a plan does not go to a registry to phrase an
// advisory -- and it is invisible in the output either way.
//
// What it now does say is the other half. Silence read as a clean bill of
// health: the plan printed its steps whether it had checked the bundle or not,
// and nothing distinguished the two.
func TestAPlanDoesNotReachForARemoteBundle(t *testing.T) {
	d, seen := warned(t)
	src := &countingSource{}
	d.Source = src

	validated, err := d.checkPlannedRelease(
		context.Background(), "oci://registry.invalid/demo:1.2.0", nil, nil, "")

	require.NoError(t, err, "declining to look is not a refusal")
	assert.False(t, validated, "nothing was validated")
	assert.Zero(t, src.fetches,
		"a plan must not pull from a registry to decide whether to warn")
	require.Len(t, *seen, 1, "and it says so rather than staying silent")
	assert.Contains(t, (*seen)[0], "did not validate the bundle's manifest")
}

// The local half of the same guard: a directory *is* reached for, so the
// decision is a scheme test rather than a blanket refusal to look.
//
// And a source that cannot produce the bundle is now a refusal. The plan
// declines to look in exactly one case, the remote reference above; everywhere
// else, failing to look is the operation failing, which is what a plan is for
// saying in advance.
func TestAPlanDoesReachForALocalBundle(t *testing.T) {
	d, _ := warned(t)
	src := &countingSource{}
	d.Source = src

	validated, err := d.checkPlannedRelease(context.Background(), t.TempDir(), nil, nil, "")

	assert.Equal(t, 1, src.fetches,
		"a local reference is materialised through the source, whatever shape it is")
	require.Error(t, err, "a bundle that cannot be read is not a bundle that is fine")
	assert.False(t, validated)
}

// bundleSource hands back a real bundle directory whatever it is asked for, so
// the checks past Fetch can be exercised without a CLI subprocess.
//
// The end-to-end tests in test/clitest cover these paths too, but they run the
// binary as a child process: the behaviour is exercised and the coverage
// instrumentation cannot see it, so the branches below read as untested.
type bundleSource struct {
	ports.ReleaseSource
	dir     string
	fetches int
}

func (s *bundleSource) Fetch(context.Context, ports.Ref, string) (ports.BundlePath, error) {
	s.fetches++
	return ports.BundlePath(s.dir), nil
}

func exampleBundle(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "testdata", "bundle"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "manifest.yaml")); err != nil {
		t.Fatalf("the example bundle is not where this test expects it: %v", err)
	}
	return dir
}

// A local bundle that validates is reported as validated.
//
// The positive case matters as much as the refusals: a check that returned
// false for everything would pass every test that only asserts a refusal.
func TestAPlanReportsAValidatedManifest(t *testing.T) {
	d, _ := warned(t)
	src := &bundleSource{dir: exampleBundle(t)}
	d.Source = src

	validated, err := d.checkPlannedRelease(context.Background(), t.TempDir(), nil, nil, "")

	require.NoError(t, err)
	assert.True(t, validated, "a manifest that validates is reported as validated")
	assert.Equal(t, 1, src.fetches)
}

// An assignment the manifest does not declare is refused by the plan.
func TestAPlanRefusesAnUndeclaredAssignment(t *testing.T) {
	d, _ := warned(t)
	d.Source = &bundleSource{dir: exampleBundle(t)}

	validated, err := d.checkPlannedRelease(context.Background(), t.TempDir(),
		map[string]string{"nosuchparameter": "1"}, nil, "")

	require.Error(t, err, "stage-release refuses this, so the plan describing it must too")
	assert.False(t, validated)
}

// A reference that cannot be parsed is refused before the source is asked.
//
// `file://` with a host is the reachable case: an empty reference is refused by
// the CLI before it reaches here.
func TestAPlanRefusesAReferenceItCannotParse(t *testing.T) {
	d, _ := warned(t)
	src := &countingSource{}
	d.Source = src

	validated, err := d.checkPlannedRelease(
		context.Background(), "file://elsewhere/bundle", nil, nil, "")

	require.Error(t, err)
	assert.False(t, validated)
	assert.Zero(t, src.fetches, "nothing is fetched for a reference that did not parse")
}

// A bundle whose manifest cannot be read is refused, not reported as fine.
//
// The plan declines to look in exactly one case, the remote reference, and says
// so. Everywhere else a read that fails is the operation failing, which is what
// the plan exists to say in advance.
func TestAPlanRefusesABundleWithNoManifest(t *testing.T) {
	d, _ := warned(t)
	d.Source = &bundleSource{dir: t.TempDir()} // an empty directory

	validated, err := d.checkPlannedRelease(context.Background(), t.TempDir(), nil, nil, "")

	require.Error(t, err, "a bundle with no manifest is not a bundle that is fine")
	assert.False(t, validated)
}

// A declaration with no default and no value is refused by the plan.
//
// Only the manifest is read here, so the fixture is one file rather than a
// bundle: LoadManifest never looks at the rest.
func TestAPlanRefusesAMissingValueForADeclaredParameter(t *testing.T) {
	d, _ := warned(t)

	source, err := os.ReadFile(filepath.Join(exampleBundle(t), "manifest.yaml"))
	require.NoError(t, err)
	const added = `parameters:
  admin_email:
    type: string
    description: Where the application sends operational mail
    services: [app]
`
	rewritten := strings.Replace(string(source), "parameters:\n", added, 1)
	require.NotEqual(t, string(source), rewritten,
		"the example bundle no longer declares parameters; update this fixture")

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "manifest.yaml"), []byte(rewritten), 0o644))
	d.Source = &bundleSource{dir: dir}

	validated, err := d.checkPlannedRelease(context.Background(), t.TempDir(), nil, nil, "")

	require.Error(t, err)
	assert.Contains(t, err.Error(), "admin_email")
	assert.False(t, validated)
}

// A Deps with no bus does not panic on the path that publishes to one.
func TestANotValidatedNoteWithNoBusIsSilentRatherThanFatal(t *testing.T) {
	d := &Deps{Source: &countingSource{}}

	validated, err := d.checkPlannedRelease(
		context.Background(), "oci://registry.invalid/demo:1.2.0", nil, nil, "")

	require.NoError(t, err)
	assert.False(t, validated)
}
