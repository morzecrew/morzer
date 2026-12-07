package domain

import (
	"errors"
	"io/fs"
	"math"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/goccy/go-yaml"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// validManifest is the baseline every validation test mutates one field of, so
// each test asserts one rule rather than a whole document.
func validManifest() Manifest {
	m := Manifest{
		APIVersion: APIVersionV1Alpha1,
		Kind:       KindApplicationRelease,
		Metadata: Metadata{
			Name:    "demo",
			Version: MustParseVersion("1.2.0"),
		},
		Providers: Providers{Runtime: Provider{Name: "compose"}},
		Runtimes: Runtimes{LegacyRuntimeName: {
			Files:   []RuntimeFile{{File: "compose/compose.yaml"}},
			Options: map[string]string{"project": "demo"},
		}},
		Images: map[string]ImageSpec{
			"app": {Ref: "registry.example/demo/app@sha256:" + strings.Repeat("a", 64)},
		},
	}
	m.ApplyDefaults()
	return m
}

func TestValidManifestPasses(t *testing.T) {
	m := validManifest()
	require.NoError(t, m.Validate())
}

func TestImagesMustBePinnedByDigest(t *testing.T) {
	// An unpinned image makes a release mutable, and a mutable release
	// makes rollback meaningless.
	cases := map[string]string{
		"bare tag":        "registry.example/demo/app:1.2.0",
		"floating latest": "registry.example/demo/app:latest",
		"no tag at all":   "registry.example/demo/app",
		"short digest":    "registry.example/demo/app@sha256:abc",
		"wrong algorithm": "registry.example/demo/app@sha512:" + strings.Repeat("a", 64),

		// A reference reaches the terminal as the bundle wrote it -- the
		// update preview prints both sides of a change -- so a control
		// character in one is a command to the terminal, not a name.
		"escape sequence": "registry.example/demo/app\x1b]52;c;aGk=\x07@sha256:" + strings.Repeat("a", 64),
		"C1 control":      "registry.example/demo/app\u009b2J@sha256:" + strings.Repeat("a", 64),
		"bidi override":   "registry.example/demo/\u202eppa@sha256:" + strings.Repeat("a", 64),
	}

	for name, ref := range cases {
		t.Run(name, func(t *testing.T) {
			m := validManifest()
			m.Images["app"] = ImageSpec{Ref: ref}

			err := m.Validate()
			require.Error(t, err, "%s must be rejected", name)
			assert.Contains(t, err.Error(), "pinned by digest")
		})
	}
}

func TestUnknownAPIVersionIsRejectedActionably(t *testing.T) {
	m := validManifest()
	m.APIVersion = "selfhost/v99"

	err := m.Validate()
	require.Error(t, err)
	assert.Equal(t, ExitIncompatible, ExitCode(err),
		"an unreadable manifest is an incompatibility, not a usage error")

	// The message must say what this manager *can* read, or the operator
	// has to go looking.
	e := AsError(err)
	assert.Contains(t, e.Hint, string(APIVersionV1Alpha1))
}

// TestARemedySurvivesAWrapThatHasNoneOfItsOwn. The hint is written where the
// failure is diagnosed and the operator reads it several wraps later, so every
// wrap in between is a chance to lose the one sentence that says what to do.
func TestARemedySurvivesAWrapThatHasNoneOfItsOwn(t *testing.T) {
	// Three deep, with the remedy only at the bottom: errors.As -- what
	// AsError uses -- stops at the outermost *Error, which here is the
	// hint-less middle wrap.
	inner := RuntimeError(nil, "the volume helper image is not on this machine").
		WithHint("docker pull the helper image on a machine with a registry, then load it here")
	middle := BackupError(inner, "cannot capture volume uploads")
	outer := BackupError(middle, "backup failed").WithHintFrom(middle)

	assert.Equal(t, inner.Hint, outer.Hint,
		"the remedy was dropped behind a wrap that carried none, which leaves an "+
			"air-gapped operator with a diagnosis and nothing to do about it")

	// A wrap that has its own remedy keeps it: it is closer to what the
	// operator asked for than the cause's.
	own := BackupError(middle, "backup failed").WithHint("free disk space and run it again")
	assert.Equal(t, "free disk space and run it again", own.WithHintFrom(middle).Hint)

	// And a chain with nothing to carry stays empty, rather than gaining a
	// blank remedy line for the operator to read.
	assert.Empty(t, BackupError(nil, "backup failed").WithHintFrom(errors.New("plain")).Hint)
}

func TestPathsMayNotEscapeTheReleaseRoot(t *testing.T) {
	cases := []string{"../outside/compose.yaml", "/etc/passwd", "compose/../../escape.yaml"}

	for _, path := range cases {
		t.Run(path, func(t *testing.T) {
			m := validManifest()
			m.Runtimes[LegacyRuntimeName] = RuntimeDecl{Files: []RuntimeFile{{File: path}}}

			err := m.Validate()
			require.Error(t, err, "%q must be rejected", path)
			assert.Contains(t, err.Error(), "runtimes.compose.files",
				"rejected for the path rather than for carrying a block "+
					"Validate refuses before it looks at any path")
		})
	}
}

func TestConfigurationTargetsMustBeAbsolute(t *testing.T) {
	m := validManifest()
	m.Configuration = []ConfigurationFile{
		{Template: "templates/app.yaml", Target: "etc/demo/app.yaml"},
	}

	err := m.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "absolute path")
}

func TestValidationReportsEveryProblemAtOnce(t *testing.T) {
	// A bundle author fixing one problem should not discover the next one
	// on the retry.
	m := validManifest()
	m.Metadata.Name = ""
	m.Runtimes[LegacyRuntimeName] = RuntimeDecl{}
	m.Images["app"] = ImageSpec{Ref: "unpinned:latest"}

	err := m.Validate()
	require.Error(t, err)

	msg := err.Error()
	assert.Contains(t, msg, "metadata.name")
	assert.Contains(t, msg, "runtimes.compose.files")
	assert.Contains(t, msg, "images.app")
}

func TestOperationKindRules(t *testing.T) {
	t.Run("runtime-service needs a service", func(t *testing.T) {
		m := validManifest()
		m.Operations = map[string]OperationSteps{
			"migrate": {{Kind: OperationKindRuntimeService}},
		}
		require.Error(t, m.Validate())
	})

	t.Run("hook needs a command", func(t *testing.T) {
		m := validManifest()
		m.Operations = map[string]OperationSteps{"backup": {{Kind: OperationKindHook}}}
		require.Error(t, m.Validate())
	})

	t.Run("a hook may not also name a service", func(t *testing.T) {
		m := validManifest()
		m.Operations = map[string]OperationSteps{
			"backup": {{Kind: OperationKindHook, Command: []string{"hooks/backup"}, Service: "db"}},
		}
		require.Error(t, m.Validate(), "the two kinds have different semantics and must not be mixed")
	})

	t.Run("both kinds are valid on their own", func(t *testing.T) {
		m := validManifest()
		m.Operations = map[string]OperationSteps{
			"migrate": {{Kind: OperationKindRuntimeService, Service: "migrate"}},
			"backup":  {{Kind: OperationKindHook, Command: []string{"hooks/backup"}}},
		}
		require.NoError(t, m.Validate())
	})
}

func TestHealthCheckRules(t *testing.T) {
	m := validManifest()
	m.Health.Checks = []HealthCheck{
		{Name: "api", Type: HealthHTTP}, // missing url
	}
	require.Error(t, m.Validate())

	m.Health.Checks = []HealthCheck{
		{Name: "api", Type: HealthHTTP, URL: "http://127.0.0.1:8080/health"},
		{Name: "api", Type: HealthTCP, Address: "127.0.0.1:5432"},
	}
	err := m.Validate()
	require.Error(t, err, "duplicate check names make results ambiguous")
	assert.Contains(t, err.Error(), "duplicate")
}

func TestExtensionsMustBeNamespaced(t *testing.T) {
	m := validManifest()
	m.Extensions = map[string]map[string]any{"telemetry": {"endpoint": "https://x"}}

	err := m.Validate()
	require.Error(t, err,
		"an un-namespaced extension key could shadow a future core field")
	assert.Contains(t, err.Error(), "namespaced")

	m.Extensions = map[string]map[string]any{"example.com/telemetry": {"endpoint": "https://x"}}
	require.NoError(t, m.Validate())
}

func TestComposeFilesForProfile(t *testing.T) {
	spec := RuntimeSpec{
		Files: []string{"compose/base.yaml"},
		Profiles: map[string][]string{
			"embedded":    {"compose/embedded.yaml"},
			"external-db": {"compose/external.yaml"},
		},
	}

	t.Run("no profile yields the base files", func(t *testing.T) {
		files, err := spec.ComposeFiles("")
		require.NoError(t, err)
		assert.Equal(t, []string{"compose/base.yaml"}, files)
	})

	t.Run("a profile appends its files", func(t *testing.T) {
		files, err := spec.ComposeFiles("embedded")
		require.NoError(t, err)
		assert.Equal(t, []string{"compose/base.yaml", "compose/embedded.yaml"}, files)
	})

	t.Run("an unknown profile is an error naming the valid ones", func(t *testing.T) {
		_, err := spec.ComposeFiles("nonexistent")
		require.Error(t, err, "deploying the wrong topology silently is worse than refusing")

		e := AsError(err)
		assert.Contains(t, e.Hint, "embedded")
		assert.Contains(t, e.Hint, "external-db")
	})

	t.Run("a file listed twice is passed once", func(t *testing.T) {
		dup := RuntimeSpec{
			Files:    []string{"compose/base.yaml"},
			Profiles: map[string][]string{"p": {"compose/base.yaml", "compose/extra.yaml"}},
		}
		files, err := dup.ComposeFiles("p")
		require.NoError(t, err)
		assert.Equal(t, []string{"compose/base.yaml", "compose/extra.yaml"}, files,
			"passing a file twice makes Compose merge it with itself")
	})
}

func TestApplyDefaults(t *testing.T) {
	m := Manifest{
		APIVersion: APIVersionV1Alpha1,
		Kind:       KindApplicationRelease,
		Metadata:   Metadata{Name: "demo", Version: MustParseVersion("1.0.0")},
		Runtimes:   Runtimes{LegacyRuntimeName: {Files: []RuntimeFile{{File: "compose/compose.yaml"}}}},
		Images:     map[string]ImageSpec{"app": {Ref: "r/a@sha256:" + strings.Repeat("a", 64)}},
		Configuration: []ConfigurationFile{
			{Template: "templates/a.yaml", Target: "/etc/demo/a.yaml"},
		},
		Operations: map[string]OperationSteps{
			"backup": {{Kind: OperationKindHook, Command: []string{"hooks/backup"}}},
		},
		Health: HealthSpec{Checks: []HealthCheck{
			{Name: "api", Type: HealthHTTP, URL: "http://127.0.0.1/health"},
		}},
	}

	m.ApplyDefaults()

	assert.Equal(t, DefaultRetentionReleases, m.Retention.Releases)
	assert.Equal(t, DefaultRetentionBackups, m.Retention.Backups)
	assert.Equal(t, "compose", m.Providers.Runtime.Name)
	// The project is no longer defaulted here, and that is the point: it
	// used to be filled in for every manifest, including ones that never
	// wrote a `runtime:` block, so a release on the `runtimes:` spelling
	// silently carried a grouping name from the deprecated one. What a
	// runtime falls back to is the adapter's answer now.
	assert.Empty(t, m.Runtime.Project, "the project is the runtime's to default, not the manifest's")
	assert.Equal(t, DefaultConfigMode, m.Configuration[0].Mode)
	assert.Equal(t, Duration(DefaultOperationTimeout), m.Operations["backup"][0].Timeout)
	assert.Equal(t, Duration(DefaultHealthTimeout), m.Health.Checks[0].Timeout)

	require.NoError(t, m.Validate())
}

func TestImageRefsAreStablyOrdered(t *testing.T) {
	m := validManifest()
	m.Images = map[string]ImageSpec{
		"zebra": {Ref: "r/z@sha256:" + strings.Repeat("1", 64)},
		"alpha": {Ref: "r/a@sha256:" + strings.Repeat("2", 64)},
		"mid":   {Ref: "r/m@sha256:" + strings.Repeat("3", 64)},
	}

	// Map iteration is random; plans and dry-run output must not be.
	first := m.ImageRefs()
	for i := 0; i < 10; i++ {
		assert.Equal(t, first, m.ImageRefs(), "image order must be stable across calls")
	}
	assert.Equal(t, "r/a@sha256:"+strings.Repeat("2", 64), first[0])
}

func TestProductNameIsValidatedAsAPathComponent(t *testing.T) {
	// The name reaches /etc, /var/lib and /run, so it is validated as a
	// path component rather than merely as a string.
	invalid := []string{
		"", "../escape", "with/slash", "Upper", "with space",
		".hidden", "-leading-dash", strings.Repeat("x", 64),
		// A digit-leading name is a valid path component and an invalid
		// environment-variable prefix, and the name is used as both.
		"3cx", "2fa-portal", "9",
	}
	for _, name := range invalid {
		assert.Error(t, ValidateProductName(name), "%q must be rejected", name)
	}

	for _, name := range []string{"demo", "my-product", "product2", "a"} {
		assert.NoError(t, ValidateProductName(name), "%q must be accepted", name)
	}
}

func TestSecretSchemaValidation(t *testing.T) {
	t.Run("valid schema passes", func(t *testing.T) {
		s := SecretSchema{Secrets: []SecretDeclaration{
			{Name: "db_password", Required: true,
				Generator: Generator{Kind: GeneratorPassword, Length: 32}},
		}}
		require.NoError(t, s.Validate())
	})

	t.Run("names must be usable as filenames", func(t *testing.T) {
		s := SecretSchema{Secrets: []SecretDeclaration{{Name: "../escape"}}}
		require.Error(t, s.Validate())
	})

	t.Run("duplicate names are rejected", func(t *testing.T) {
		s := SecretSchema{Secrets: []SecretDeclaration{{Name: "a"}, {Name: "a"}}}
		require.Error(t, s.Validate())
	})

	t.Run("generated passwords have a floor", func(t *testing.T) {
		s := SecretSchema{Secrets: []SecretDeclaration{
			{Name: "weak", Generator: Generator{Kind: GeneratorPassword, Length: 4}},
		}}
		require.Error(t, s.Validate(), "a four-character generated password is not a password")
	})
}

func TestSecretSchemaServicesFor(t *testing.T) {
	s := SecretSchema{Secrets: []SecretDeclaration{
		{Name: "db_password", Services: []string{"app", "db"}},
		{Name: "session_key", Services: []string{"app"}},
		{Name: "unrelated", Services: []string{"worker"}},
	}}

	// Restarting only the dependents is the difference between a blip and
	// a full outage.
	assert.Equal(t, []string{"app", "db"}, s.ServicesFor([]string{"db_password"}))
	assert.Equal(t, []string{"app"}, s.ServicesFor([]string{"session_key"}))
	assert.Equal(t, []string{"app", "db"}, s.ServicesFor([]string{"db_password", "session_key"}),
		"services must be deduplicated across secrets")
	assert.Empty(t, s.ServicesFor([]string{"nonexistent"}))
}

func TestSecretSchemaMissing(t *testing.T) {
	s := SecretSchema{Secrets: []SecretDeclaration{
		{Name: "required_a", Required: true},
		{Name: "required_b", Required: true},
		{Name: "optional", Required: false},
	}}

	set := NewSecretSet(map[string]Secret{"required_a": NewSecret("value")})

	assert.Equal(t, []string{"required_b"}, s.Missing(set))
	assert.Equal(t, []string{"required_a", "required_b"}, s.RequiredNames())
}

func TestScalarRoundTrips(t *testing.T) {
	t.Run("duration", func(t *testing.T) {
		var d Duration
		require.NoError(t, d.UnmarshalText([]byte("10m")))
		assert.Equal(t, 10*time.Minute, d.Duration())
		assert.Equal(t, "10m0s", d.String())

		require.Error(t, d.UnmarshalText([]byte("-5m")), "a negative timeout is meaningless")
		require.Error(t, d.UnmarshalText([]byte("soon")))
	})

	t.Run("file mode rejects non-permission bits", func(t *testing.T) {
		var m FileMode
		require.NoError(t, m.UnmarshalText([]byte("0640")))
		assert.Equal(t, uint32(0o640), m.Perm())
		assert.Equal(t, "0640", m.String())

		require.Error(t, m.UnmarshalText([]byte("99999")))
		require.Error(t, m.UnmarshalText([]byte("0999")), "9 is not an octal digit")
	})

	// Every scalar below is reachable from YAML in more than one node shape,
	// and until this test existed the suite only ever drove UnmarshalText --
	// eleven assertions, none of them through a decode. That is how an
	// unquoted mode went on decoding to the wrong permission through a whole
	// remediation cycle while the scalar test above passed: the defect is in
	// the layer this reaches and that one does not.
	t.Run("scalars decode from the node shape a manifest actually carries", func(t *testing.T) {
		decode := func(t *testing.T, src string, into any) error {
			t.Helper()
			return yaml.UnmarshalWithOptions([]byte(src+"\n"), into,
				yaml.Strict(), yaml.DisallowUnknownField())
		}

		t.Run("a quoted mode is the permission it spells", func(t *testing.T) {
			var c ConfigurationFile
			require.NoError(t, decode(t, "template: t.tmpl\ntarget: /etc/app.conf\nmode: \"0640\"", &c))
			assert.Equal(t, uint32(0o640), c.Mode.Perm())
		})

		// The whole point. Unquoted, YAML reads 0640 as decimal 416, which
		// re-parses as 0416: owner read-only, group execute-only, other
		// read/write. Refused now rather than applied silently.
		t.Run("an unquoted mode is refused, not reinterpreted", func(t *testing.T) {
			for _, mode := range []string{
				// The silent side: decimal digits that are all octal digits.
				"0400", "0640", "0644", "0660", "0664", "0770", "0777",
				// The loud side: an 8 or 9 in the decimal form. Refused
				// before too, but for the wrong reason -- assert it stays
				// refused for the right one.
				"0600", "0755",
			} {
				var c ConfigurationFile
				err := decode(t, "template: t.tmpl\ntarget: /etc/app.conf\nmode: "+mode, &c)
				require.Error(t, err, "unquoted mode %s was accepted", mode)
				assert.Contains(t, err.Error(), "quoted octal string",
					"the refusal for %s should say how to spell it", mode)
			}
		})

		// A control: the type that already refuses a bare integer, and the
		// reason the class is avoidable rather than inherent to YAML.
		//
		// Driven through the decode rather than through UnmarshalText, which
		// is the whole point of this block -- a control that tested the layer
		// below the defect would have been the same mistake in miniature, and
		// would stay green if a future Duration.UnmarshalYAML started taking
		// bare integers.
		t.Run("a duration still refuses a bare number", func(t *testing.T) {
			var d struct {
				V Duration `yaml:"v"`
			}
			require.Error(t, decode(t, "v: 30", &d), "30 what?")
			require.NoError(t, decode(t, `v: "30s"`, &d))
			assert.Equal(t, 30*time.Second, d.V.Duration())
		})

		// The two types that accept a bare integer on purpose inherit YAML's
		// bases along with it. Pinned rather than fixed: refusing integers
		// would undo the documented reason both types exist, and a zero-padded
		// size or port is not a spelling anyone writes. Recorded here so it is
		// a known property, and so the decision has somewhere to be revisited.
		t.Run("bare integers carry YAML's bases, by inheritance", func(t *testing.T) {
			var size struct {
				V ByteSize `yaml:"v"`
			}
			require.NoError(t, decode(t, "v: 1024", &size))
			assert.Equal(t, int64(1024), size.V.Bytes(), "a plain count is itself")

			require.NoError(t, decode(t, "v: 010", &size))
			assert.Equal(t, int64(8), size.V.Bytes(), "YAML read 010 as octal before we saw it")

			require.NoError(t, decode(t, `v: "4GiB"`, &size))
			assert.Equal(t, int64(4*GiB), size.V.Bytes(), "the quoted form is unaffected")

			var port struct {
				V PortSpec `yaml:"v"`
			}
			require.NoError(t, decode(t, "v: 18080", &port))
			assert.Equal(t, PortSpec("18080"), port.V, "the unquoted port this type exists for")

			require.NoError(t, decode(t, "v: 010", &port))
			assert.Equal(t, PortSpec("8"), port.V, "same inheritance, same reason")

			// The comment on both types names hex alongside octal. A claim
			// with no test under it is what this whole block exists to stop.
			require.NoError(t, decode(t, "v: 0x10", &size))
			assert.Equal(t, int64(16), size.V.Bytes(), "0x10 is YAML hex")

			require.NoError(t, decode(t, "v: 0x10", &port))
			assert.Equal(t, PortSpec("16"), port.V, "0x10 is YAML hex here too")
		})
	})

	t.Run("byte size accepts what operators type", func(t *testing.T) {
		cases := map[string]int64{
			"4GiB": 4 * GiB, "512MiB": 512 * MiB, "40G": 40 * GiB,
			"1KB": 1000, "2MB": 2000000, "1024": 1024, "1B": 1,
		}
		for input, want := range cases {
			var b ByteSize
			require.NoError(t, b.UnmarshalText([]byte(input)), "input %q", input)
			assert.Equal(t, want, b.Bytes(), "input %q", input)
		}

		var b ByteSize
		require.Error(t, b.UnmarshalText([]byte("-1GiB")))
		require.Error(t, b.UnmarshalText([]byte("plenty")))
	})
}

func TestByteSizeIsReadable(t *testing.T) {
	// Manifest values divide evenly and must round-trip unchanged.
	for _, exact := range []string{"4GiB", "512MiB", "2TiB", "40GiB"} {
		var b ByteSize
		require.NoError(t, b.UnmarshalText([]byte(exact)))
		assert.Equal(t, exact, b.String(), "a manifest value must round-trip exactly")
	}

	// Measured values -- free disk, backup sizes -- get one decimal in the
	// largest sensible unit. "1066834032KiB free" is unreadable.
	assert.Equal(t, "1017.4GiB", ByteSize(1066834032*KiB).String())
	assert.Equal(t, "1.5MiB", ByteSize(1536*KiB+512).String())
	assert.Equal(t, "0", ByteSize(0).String())
	assert.Equal(t, "512", ByteSize(512).String(), "sub-KiB values stay a byte count")

	// A figure read from somebody else's manifest can be anything, and
	// `backup inspect` shows it as found. The most negative int64 has no
	// positive to recurse on: negating it gives itself back.
	assert.Equal(t, "-1.5MiB", ByteSize(-(1536*KiB + 512)).String())
	assert.Equal(t, "-8388608TiB", ByteSize(math.MinInt64).String())

	// Whatever String produces must parse back.
	for _, n := range []ByteSize{0, 512, 1536*KiB + 512, 1066834032 * KiB, 4 * GiB} {
		var round ByteSize
		require.NoError(t, round.UnmarshalText([]byte(n.String())), "cannot re-parse %q", n)
	}
}

// The deprecation map is consulted through this method by every consumer that
// faces an operator; the day an entry lands in DeprecatedAPIVersions, this is
// the contract that carries it.
func TestDeprecationWarningReadsTheMap(t *testing.T) {
	const stale = APIVersion("morze.dev/v0alpha0")
	DeprecatedAPIVersions[stale] = "upgrade the bundle to v1alpha1"
	defer delete(DeprecatedAPIVersions, stale)

	warning, deprecated := Manifest{APIVersion: stale}.DeprecationWarning()
	if !deprecated || warning == "" {
		t.Fatalf("a deprecated api_version reported (%q, %v)", warning, deprecated)
	}

	if _, deprecated := (Manifest{APIVersion: APIVersionV1Alpha1}).DeprecationWarning(); deprecated {
		t.Error("the supported api_version reported itself deprecated")
	}
}

func TestSecretOwnerIsNumeric(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want SecretOwner
	}{
		{"65532", SecretOwner{UID: 65532, Set: true}},
		{"65532:65532", SecretOwner{UID: 65532, GID: 65532, HasGID: true, Set: true}},
		{"0", SecretOwner{Set: true}},
		{"4294967294:0", SecretOwner{UID: 4294967294, HasGID: true, Set: true}},
	} {
		var o SecretOwner
		require.NoError(t, o.UnmarshalText([]byte(tc.in)), tc.in)
		assert.Equal(t, tc.want, o, tc.in)
		assert.Equal(t, tc.in, o.String(), "an owner prints as it was written")
	}

	for _, in := range []string{"nonroot", "-1", "4294967295", "1:2:3", " 65532", "", "65532:", ":65532", "+1", "1_000"} {
		var o SecretOwner
		err := o.UnmarshalText([]byte(in))
		require.Error(t, err, "%q is not an owner", in)
		assert.Equal(t, ExitUsage, ExitCode(err), in)
	}

	t.Run("a name is refused with the reason", func(t *testing.T) {
		var o SecretOwner
		e := AsError(o.UnmarshalText([]byte("nonroot")))
		assert.Contains(t, e.Hint, "the image's", "the hint says why a name cannot work")
	})

	t.Run("only a quoted owner decodes", func(t *testing.T) {
		var d SecretDeclaration
		require.NoError(t, yaml.UnmarshalWithOptions([]byte("name: a\nowner: \"65532:65532\"\n"), &d, yaml.Strict()))
		assert.Equal(t, uint32(65532), d.Owner.GID)

		err := yaml.UnmarshalWithOptions([]byte("name: a\nowner: 65532\n"), &d, yaml.Strict())
		require.Error(t, err, "the published schema types owner as a string")
		assert.Contains(t, err.Error(), "quoted")
	})

	t.Run("the ids os.Chown takes", func(t *testing.T) {
		uid, gid := SecretOwner{}.IDs()
		assert.Equal(t, [2]int{-1, -1}, [2]int{uid, gid}, "undeclared leaves the file alone")
		uid, gid = SecretOwner{UID: 65532, Set: true}.IDs()
		assert.Equal(t, [2]int{65532, -1}, [2]int{uid, gid}, "without a gid the group is left")
	})
}

// A store rendering for an engine that reads the host as one user gives that
// user every secret, whatever each declares (RFC 0055 decision 17).
func TestOwnedBySetsEveryDeclaredOwnerAside(t *testing.T) {
	schema := SecretSchema{Secrets: []SecretDeclaration{
		{Name: "plain"},
		{Name: "backend_key", Owner: SecretOwner{UID: 65532, Set: true}},
	}}
	owned := schema.OwnedBy(501, 20)
	for _, d := range owned.Secrets {
		uid, gid := d.Owner.IDs()
		assert.Equal(t, [2]int{501, 20}, [2]int{uid, gid}, d.Name)
	}
	assert.False(t, schema.Secrets[0].Owner.Set, "the schema it was given changed")
}

func TestAnUnprivilegedChownIsNamedForWhatItIs(t *testing.T) {
	owned := SecretDeclaration{Name: "backend_key", Owner: SecretOwner{UID: 65532, Set: true}}
	eperm := &fs.PathError{Op: "fchown", Path: "backend_key.tmp", Err: syscall.EPERM}

	e := AsError(owned.RenderError(eperm))
	assert.Equal(t, ExitSecrets, ExitCode(e))
	assert.Contains(t, e.Message, `"backend_key"`)
	assert.Contains(t, e.Message, "65532")
	assert.Contains(t, e.Hint, "root")

	plain := AsError(SecretDeclaration{Name: "db"}.RenderError(eperm))
	assert.Empty(t, plain.Hint, "without an owner, EPERM is not about giving the file away")
}
