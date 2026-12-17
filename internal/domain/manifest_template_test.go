package domain_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// portedManifest is a release whose port declaration, port requirement and
// health probe all derive from one parameter.
func portedManifest() *domain.Manifest {
	m := validManifestWithParameters(map[string]domain.ParameterSpec{
		"http_port": {Type: domain.ParamPort, Default: new("18080")},
	})
	m.Requirements.Ports = []domain.PortSpec{"{{ .Parameters.http_port }}"}
	m.Health.Checks = []domain.HealthCheck{
		{Name: "api", Type: domain.HealthHTTP,
			URL: "http://127.0.0.1:{{ .Parameters.http_port }}/health/ready"},
		{Name: "db", Type: domain.HealthCommand, Command: []string{"hooks/check-db"}},
	}
	return m
}

// TestAChangedPortMovesEverythingTogether is the defect this closes, as a
// regression test.
//
// Before parameters, a Compose file could publish 9000 while
// `requirements.ports` said 18080 and the health probe asked 18080 — so an
// operator who changed the port got a working deployment and an `apply` that
// failed at "wait for health checks". The three must move as one.
func TestAChangedPortMovesEverythingTogether(t *testing.T) {
	m := portedManifest()

	params, err := domain.ResolveParameters(m.Parameters, map[string]string{"http_port": "9000"})
	require.NoError(t, err)

	required, err := m.ResolvePorts(params, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"9000/tcp"}, entries(required), "preflight must check the port that will be published")

	checks, err := m.ResolveHealthChecks(params, nil, "linux")
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:9000/health/ready", checks[0].URL,
		"the probe must ask the port that will be published")

	// And unset, everything falls back to the vendor's default together.
	defaults, err := domain.ResolveParameters(m.Parameters, nil)
	require.NoError(t, err)

	required, err = m.ResolvePorts(defaults, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"18080/tcp"}, entries(required))

	checks, err = m.ResolveHealthChecks(defaults, nil, "linux")
	require.NoError(t, err)
	assert.Equal(t, "http://127.0.0.1:18080/health/ready", checks[0].URL)
}

// TestALiteralPortStillWorks keeps every manifest written before parameters
// existed valid. `ports: [18080]` is a number in YAML and must stay one.
func TestALiteralPortStillWorks(t *testing.T) {
	m := validManifestWithParameters(nil)
	m.Requirements.Ports = []domain.PortSpec{"18080", "5432"}

	got, err := m.ResolvePorts(domain.Parameters{}, nil)
	require.NoError(t, err)
	assert.Equal(t, []string{"18080/tcp", "5432/tcp"}, entries(got))
}

// entries is each requirement's canonical spelling.
func entries(reqs []domain.PortRequirement) []string {
	out := make([]string, len(reqs))
	for i, r := range reqs {
		out[i] = r.String()
	}
	return out
}

func TestNonHTTPChecksAreLeftAlone(t *testing.T) {
	m := portedManifest()
	params, err := domain.ResolveParameters(m.Parameters, nil)
	require.NoError(t, err)

	checks, err := m.ResolveHealthChecks(params, nil, "linux")
	require.NoError(t, err)
	assert.Equal(t, []string{"hooks/check-db"}, checks[1].Command,
		"a command check is the vendor's executable, not a template")
}

// TestATypoInAManifestTemplateIsRefused is the reason missingkey=error is set.
// Rendering `{{ .Parameters.htpp_port }}` as the empty string would produce
// `http://127.0.0.1:/health/ready` — a URL nothing serves, discovered two
// minutes later as a health-check timeout.
func TestATypoInAManifestTemplateIsRefused(t *testing.T) {
	m := portedManifest()
	m.Health.Checks[0].URL = "http://127.0.0.1:{{ .Parameters.htpp_port }}/health/ready"

	params, err := domain.ResolveParameters(m.Parameters, nil)
	require.NoError(t, err)

	_, err = m.ResolveHealthChecks(params, nil, "linux")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "http_port",
		"the hint must name what is available")
}

// TestAnUnparseableTemplateIsMatchedByItsSentinel.
//
// Manifest validation has to tell "this template does not parse" from "this
// template refers to something that has no value yet" -- it runs without an
// installation, so nothing has a value. It told them apart by searching the
// error's message for "not a valid template", which made rewording the message
// silently disable the check.
func TestAnUnparseableTemplateIsMatchedByItsSentinel(t *testing.T) {
	_, err := domain.Parameters{}.Resolve("requirements.ports[0]", "{{ .Parameters.http_port ", nil)
	require.Error(t, err)
	assert.ErrorIs(t, err, domain.ErrTemplateSyntax)
	// The cause survives the sentinel: an author needs to see what the
	// parser objected to.
	assert.Contains(t, err.Error(), "unclosed action")

	// A template that parses and cannot resolve is the other case, and
	// carries no syntax sentinel -- validation must not refuse a manifest
	// over a parameter it cannot know the value of yet.
	_, err = domain.Parameters{}.Resolve("requirements.ports[0]", "{{ .Parameters.http_port }}", nil)
	require.Error(t, err)
	assert.NotErrorIs(t, err, domain.ErrTemplateSyntax)
}

func TestAPortThatResolvesToNonsenseIsRefused(t *testing.T) {
	m := validManifestWithParameters(map[string]domain.ParameterSpec{
		"listen": {Type: domain.ParamString, Default: new("http")},
	})
	m.Requirements.Ports = []domain.PortSpec{"{{ .Parameters.listen }}"}

	params, err := domain.ResolveParameters(m.Parameters, nil)
	require.NoError(t, err)

	_, err = m.ResolvePorts(params, nil)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, `resolved to "http": the port must be a number from 1 to 65535`)
}

// TestTheTemplateContextIsParametersAndProfiles pins RFC 0007 decision 6 as
// RFC 0059 decision 5 leaves it. A health URL able to interpolate a secret path
// is a health URL able to put one in a log line.
func TestTheTemplateContextIsParametersAndProfiles(t *testing.T) {
	params := domain.Parameters{"http_port": "9000"}

	for _, expr := range []string{
		"{{ .Secrets.db_password }}",
		"{{ .Paths.Secrets }}",
		"{{ .Installation.ID }}",
	} {
		_, err := params.Resolve("health.checks[0].url", "http://x/"+expr, []string{"embedded"})
		assert.Error(t, err, "%s must not resolve: the context is .Parameters and .Profiles", expr)
	}
}

// TestAManifestWithNoTemplatesIsUntouched keeps the overwhelmingly common case
// free of the templating path entirely, so a bug in it cannot reach a manifest
// that does not use the feature.
func TestAManifestWithNoTemplatesIsUntouched(t *testing.T) {
	params := domain.Parameters{}
	const url = "http://127.0.0.1:18080/health/ready"

	got, err := params.Resolve("health.checks[0].url", url, nil)
	require.NoError(t, err)
	assert.Equal(t, url, got)
}

// RFC 0065: every tree a template file defines is read, and a name in text or
// a comment is not a call.
func TestDerivedValueCallsReadsEveryTreeAndOnlyCalls(t *testing.T) {
	raw := []byte(`{{/* intRange is in a comment */}}pick in text
{{ define "minute" }}{{ intRange "m" 0 59 }}{{ end }}
{{ template "minute" }} {{ if true }}{{ hash .Parameters.x }}{{ end }}`)
	assert.Equal(t, []string{"hash", "intRange"}, domain.DerivedValueCalls("t.tmpl", raw))
	assert.Empty(t, domain.DerivedValueCalls("t.tmpl", []byte(`{{ join .Domains "," }}`)))
}

// RFC 0080 decision 20: the floor finds `.Host` and `.Installation.Runtime`
// by the field's name at any dot, so one read after `with`, through a
// variable or inside a define is found as surely as a plain chain.
func TestPlatformValueFieldsFindsAFieldAtAnyDot(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		want       []string
	}{
		{"a plain chain", `{{ .Host.Platform }}`, []string{".Host"}},
		{"the runtime", `{{ .Installation.Runtime }}`, []string{".Installation.Runtime"}},
		{"after with", `{{ with .Installation }}{{ .Runtime }}{{ end }}`, []string{".Installation.Runtime"}},
		{"through a variable", `{{ $i := .Installation }}{{ $i.Runtime }}`, []string{".Installation.Runtime"}},
		{
			"inside a define", `{{ define "x" }}{{ .Runtime }}{{ end }}{{ template "x" .Installation }}`,
			[]string{".Installation.Runtime"},
		},
		{"inside a block", `{{ block "x" .Installation }}{{ .Runtime }}{{ end }}`, []string{".Installation.Runtime"}},
		{"in parentheses", `{{ (.Installation).Runtime }}`, []string{".Installation.Runtime"}},
		{"from the root in a range", `{{ range .Domains }}{{ $.Host.Architecture }}{{ end }}`, []string{".Host"}},
		{
			"both in one template", `{{ if eq .Host.Platform "darwin" }}{{ .Installation.Runtime }}{{ end }}`,
			[]string{".Host", ".Installation.Runtime"},
		},
		{"a variable named Host is not the field, nor is text", `{{ $Host := 1 }}{{ $Host }} Host .Runtime`, nil},
		{"another field", `{{ .Paths.Data }}`, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, domain.PlatformValueFields("t.tmpl", []byte(tc.body)))
		})
	}
}
