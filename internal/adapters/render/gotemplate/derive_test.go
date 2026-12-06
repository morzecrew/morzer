package gotemplate_test

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/render/gotemplate"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0065: values a template derives from the installation. The expected
// values are written as literals, computed apart from this package, so a
// change to the derivation fails here before it moves every installation's
// schedule at once.

const derivedID = "inst_01M72B61SSWFT54B6KTJC26YD0"

// The values §5.2 gives for derivedID, computed with Python's hmac and
// hashlib from the RFC's text rather than with this package.
const (
	expectedMinute  = "34"
	expectedPick    = "b"
	expectedShuffle = "a,c,b,d,e"
)

func renderAs(t *testing.T, id, body string) (string, error) {
	t.Helper()
	out, err := render(t, body, ports.TemplateData{Installation: domain.Installation{ID: id}})
	return string(out), err
}

func TestDerivedValuesAreFixedForAnIdAndKey(t *testing.T) {
	got, err := renderAs(t, derivedID,
		`{{ hash "abc" }}|{{ intRange "minute" 0 59 }}|{{ pick "upstream" (split "," "a,b,c,d") }}|`+
			`{{ join (shuffle "order" (split "," "a,b,c,d,e")) "," }}`)
	require.NoError(t, err)
	assert.Equal(t,
		"ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad|"+expectedMinute+"|"+
			expectedPick+"|"+expectedShuffle, got)
}

func TestTheSameKeyAgreesAcrossTemplates(t *testing.T) {
	a, err := renderAs(t, derivedID, `poll: {{ intRange "poll" 30 90 }}`)
	require.NoError(t, err)
	b, err := renderAs(t, derivedID, `# another file
interval={{ intRange "poll" 30 90 }}`)
	require.NoError(t, err)
	assert.Equal(t, strings.TrimPrefix(a, "poll: "), strings.TrimPrefix(b, "# another file\ninterval="))
}

// Two installations share a value only by chance, so what is checked is the
// spread: a thousand ids over sixty minutes, none taking more than a few
// percent of them.
func TestDerivedValuesSpreadAcrossInstallations(t *testing.T) {
	counts := map[string]int{}
	for i := range 1000 {
		got, err := renderAs(t, fmt.Sprintf("inst_%04d", i), `{{ intRange "minute" 0 59 }}`)
		require.NoError(t, err)
		counts[got]++
	}
	assert.Len(t, counts, 60, "a minute was never drawn")
	for minute, n := range counts {
		assert.LessOrEqual(t, n, 35, "minute %s took %d of 1000 installations", minute, n)
	}
}

func TestIntRangeIncludesBothEndsAndTakesNumbersAsParametersGiveThem(t *testing.T) {
	seen := map[string]bool{}
	for i := range 64 {
		got, err := renderAs(t, derivedID, fmt.Sprintf(`{{ intRange "k%d" 0 1 }}`, i))
		require.NoError(t, err)
		seen[got] = true
	}
	assert.Equal(t, map[string]bool{"0": true, "1": true}, seen)

	for _, body := range []string{
		`{{ intRange "k" 5 5 }}`, `{{ intRange "k" "5" "5" }}`, `{{ intRange "k" 5.0 5.0 }}`,
	} {
		got, err := renderAs(t, derivedID, body)
		require.NoError(t, err, body)
		assert.Equal(t, "5", got, body)
	}
}

func TestDerivedFunctionsRefuseWhatTheyCannotDeriveFrom(t *testing.T) {
	for body, want := range map[string]string{
		`{{ intRange "poll" 70 50 }}`:   `intRange "poll"`,
		`{{ intRange "poll" "1.5" 9 }}`: `intRange "poll"`,
		`{{ intRange "poll" 1.5 9 }}`:   `intRange "poll"`,
		// 2^63 is not an int, and float64(math.MaxInt) rounds up to it.
		`{{ intRange "poll" 9223372036854775808.0 9223372036854775808.0 }}`: `takes an integer for min`,
		`{{ intRange "" 0 9 }}`:                `intRange`,
		`{{ pick "up" (split "," "") }}`:       `pick "up"`,
		`{{ pick "" (split "," "a") }}`:        `pick`,
		`{{ shuffle "order" (split "," "") }}`: `shuffle "order"`,
		`{{ shuffle "" (split "," "a") }}`:     `shuffle`,
	} {
		_, err := renderAs(t, derivedID, body)
		require.Error(t, err, body)
		assert.Contains(t, domain.AsError(err).Message, want, body)
	}
}

func TestShuffleReturnsEveryElementOnce(t *testing.T) {
	list := "a,b,c,d,e,f,g,h,i,j"
	got, err := renderAs(t, derivedID, `{{ join (shuffle "order" (split "," "`+list+`")) "," }}`)
	require.NoError(t, err)
	parts := strings.Split(got, ",")
	slices.Sort(parts)
	assert.Equal(t, strings.Split(list, ","), parts)
}

// A seeded function has nothing to seed from without an id. A template that
// calls none still renders, as it does today.
func TestADerivedValueNeedsAnInstallationID(t *testing.T) {
	_, err := renderAs(t, "", `{{ intRange "poll" 30 90 }}`)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "installation id")

	got, err := renderAs(t, "", `{{ hash "abc" }}`)
	require.NoError(t, err, "hash is not seeded")
	assert.NotEmpty(t, got)
}

// release verify parses, walks and renders a template against the synthetic
// context, whose id is fixed, so a template calling the functions passes each
// check and renders the same output every time.
func TestTheChecksAcceptDerivedValues(t *testing.T) {
	raw := []byte(`minute: {{ intRange "minute" 0 59 }}` + "\n")
	require.NoError(t, gotemplate.CheckSyntax("t.tmpl", raw))
	rel := domain.Release{Manifest: domain.Manifest{}}
	require.NoError(t, gotemplate.CheckReferences(rel, domain.SecretSchema{}, "t.tmpl", raw))
	pair := ports.RenderPair{Runtime: "compose", Host: ports.HostInfo{Platform: "linux", Architecture: "amd64"}}
	require.NoError(t, gotemplate.CheckRender(rel, domain.SecretSchema{}, pair, "t.tmpl", raw))

	data := gotemplate.SyntheticData(rel, domain.SecretSchema{}, pair)
	first, err := render(t, string(raw), data)
	require.NoError(t, err)
	second, err := render(t, string(raw), gotemplate.SyntheticData(rel, domain.SecretSchema{}, pair))
	require.NoError(t, err)
	assert.Equal(t, string(first), string(second))
	_, err = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(string(first), "minute:")))
	assert.NoError(t, err)
}
