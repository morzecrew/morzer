package release_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/release"
)

// A bundle arrives from somewhere else. Every way it can be wrong is a way an
// operator's install can fail, so each one has to be refused with a message
// that names the problem rather than a decoder's complaint about line 47.
//
// The fixtures are built by mutating a copy of the real example bundle, so the
// starting point is a bundle that is known to load and the only difference is
// the fault under test.

// bundle copies the example bundle and applies one mutation.
func bundle(t *testing.T, mutate func(dir string)) string {
	t.Helper()

	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(wd, "..", "..", "testdata", "bundle")
	dst := filepath.Join(t.TempDir(), "bundle")

	if err := copyTree(src, dst); err != nil {
		t.Fatalf("cannot copy the example bundle: %v", err)
	}
	if mutate != nil {
		mutate(dst)
	}
	return dst
}

func copyTree(src, dst string) error {
	return filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		// The executable bit matters: a hook that arrives without it is
		// a validation error, which is one of the cases below.
		return os.WriteFile(target, data, info.Mode().Perm())
	})
}

func edit(t *testing.T, path string, replace func(string) string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(replace(string(data))), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestTheExampleBundleLoads(t *testing.T) {
	rel, err := release.Load(bundle(t, nil))
	if err != nil {
		t.Fatalf("the example bundle does not load: %v", err)
	}
	if rel.Name() != "demo" || rel.Version().String() != "1.2.0" {
		t.Errorf("loaded %s %s", rel.Name(), rel.Version())
	}
	// The digest is what makes a release identifiable independently of how
	// it arrived, so it must be computed, not absent.
	if !strings.HasPrefix(rel.Digest, "sha256:") {
		t.Errorf("digest = %q", rel.Digest)
	}
}

func TestABundleIsRefusedForEveryWayItCanBeWrong(t *testing.T) {
	cases := map[string]struct {
		mutate func(t *testing.T, dir string)
		names  string // what the error must mention
	}{
		"no manifest at all": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "manifest.yaml")); err != nil {
					t.Fatal(err)
				}
			}, "manifest",
		},
		"a manifest that is not YAML": {
			func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, "manifest.yaml"),
					func(string) string { return "\tnot: [valid" })
			}, "manifest",
		},
		"an unknown field, which is usually a typo": {
			func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, "manifest.yaml"), func(s string) string {
					return s + "\nunknown_field: surprise\n"
				})
			}, "unknown_field",
		},
		"an api_version this manager cannot read": {
			func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, "manifest.yaml"), func(s string) string {
					return strings.Replace(s, "selfhost/v1alpha1", "selfhost/v99", 1)
				})
			}, "v99",
		},
		"an image that is not pinned by digest": {
			func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, "manifest.yaml"), func(s string) string {
					return strings.Replace(s,
						"registry.example/demo/app@sha256:0000000000000000000000000000000000000000000000000000000000000001",
						"registry.example/demo/app:latest", 1)
				})
			}, "digest",
		},
		"a VERSION file disagreeing with the manifest": {
			func(t *testing.T, dir string) {
				edit(t, filepath.Join(dir, "VERSION"), func(string) string { return "9.9.9\n" })
			}, "VERSION",
		},
		"a compose file the manifest names but the bundle lacks": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "compose", "compose.yaml")); err != nil {
					t.Fatal(err)
				}
			}, "compose/compose.yaml",
		},
		"a template the manifest names but the bundle lacks": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "templates", "application.yaml.tmpl")); err != nil {
					t.Fatal(err)
				}
			}, "application.yaml.tmpl",
		},
		"a hook that is not executable": {
			func(t *testing.T, dir string) {
				if err := os.Chmod(filepath.Join(dir, "hooks", "migrate"), 0o644); err != nil {
					t.Fatal(err)
				}
			}, "migrate",
		},
		"a hook the manifest names but the bundle lacks": {
			func(t *testing.T, dir string) {
				if err := os.Remove(filepath.Join(dir, "hooks", "backup")); err != nil {
					t.Fatal(err)
				}
			}, "backup",
		},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			dir := bundle(t, func(d string) { tc.mutate(t, d) })

			_, err := release.Load(dir)
			if err == nil {
				t.Fatal("the bundle loaded despite the fault")
			}
			// Naming the offending thing is the difference between a
			// vendor fixing their bundle and filing a bug here.
			if !strings.Contains(err.Error(), tc.names) {
				t.Errorf("the error does not mention %q: %v", tc.names, err)
			}
		})
	}
}

// withACheck is the example bundle declaring one preflight check, at the
// manager version that runs them, whose executable mutate may then break.
func withACheck(t *testing.T, mutate func(t *testing.T, dir string)) string {
	t.Helper()
	return bundle(t, func(d string) {
		edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
			out := strings.Replace(s, `min_manager_version: "0.0.0"`,
				`min_manager_version: "`+domain.PreflightMinManagerVersion+`"`, 1)
			if out == s {
				t.Fatal("the example bundle no longer declares the manager version this rewrites")
			}
			return out + "\npreflight:\n  kernel:\n    description: the kernel is ready\n" +
				"    command: [hooks/preflight, kernel]\n"
		})
		if err := os.WriteFile(filepath.Join(d, "hooks", "preflight"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(t, d)
		}
	})
}

// A check's executable is held to what a hook's is: present and executable,
// refused at load rather than when an operation runs it (RFC 0045 §5.1).
func TestLoadRefusesACheckThatCannotRun(t *testing.T) {
	rel, err := release.Load(withACheck(t, nil))
	if err != nil {
		t.Fatalf("a bundle with a well-formed check was refused: %v", err)
	}
	if got := rel.Manifest.PreflightNames(); len(got) != 1 || got[0] != "kernel" {
		t.Errorf("the check was not read: %v", got)
	}

	for name, mutate := range map[string]func(*testing.T, string){
		"missing": func(t *testing.T, d string) {
			if err := os.Remove(filepath.Join(d, "hooks", "preflight")); err != nil {
				t.Fatal(err)
			}
		},
		"a directory": func(t *testing.T, d string) {
			path := filepath.Join(d, "hooks", "preflight")
			if err := os.Remove(path); err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(path, 0o755); err != nil {
				t.Fatal(err)
			}
		},
		"not executable": func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, "hooks", "preflight"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := release.Load(withACheck(t, mutate))
			if err == nil {
				t.Fatal("the bundle loaded with a check that cannot run")
			}
			if !strings.Contains(err.Error(), "preflight.kernel") {
				t.Errorf("the error does not name the check: %v", err)
			}
		})
	}
}

func TestLoadRefusesSomethingThatIsNotADirectory(t *testing.T) {
	file := filepath.Join(t.TempDir(), "not-a-bundle")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := release.Load(file); err == nil {
		t.Error("a regular file was loaded as a bundle")
	}
	if _, err := release.Load(filepath.Join(t.TempDir(), "absent")); err == nil {
		t.Error("a directory that does not exist was loaded as a bundle")
	}
}

// TestAVersionFileIsOptionalButMustAgree pins the rule: the manifest is the
// authority, and a VERSION file exists to make the version greppable. Absent is
// fine; disagreeing is not.
func TestAVersionFileIsOptionalButMustAgree(t *testing.T) {
	dir := bundle(t, func(d string) {
		_ = os.Remove(filepath.Join(d, "VERSION"))
	})
	if _, err := release.Load(dir); err != nil {
		t.Errorf("a bundle with no VERSION file was refused: %v", err)
	}
}

func TestParseManifestNamesWhereTheProblemIs(t *testing.T) {
	_, err := release.ParseManifest([]byte("api_version: [oh dear\n"), "manifest.yaml")
	if err == nil {
		t.Fatal("malformed YAML parsed")
	}
	if !strings.Contains(err.Error(), "manifest.yaml") {
		t.Errorf("the error does not name the source: %v", err)
	}
}

// TestRetentionDistinguishesAbsentFromZero.
//
// ApplyDefaults runs before Validate, and it filled any zero -- so an explicit
// `releases: 0`, which Validate exists to refuse, was quietly rewritten to 3.
// The vendor meant something by the zero, and keeping three releases is not it.
func TestRetentionDistinguishesAbsentFromZero(t *testing.T) {
	t.Run("absent takes the default", func(t *testing.T) {
		dir := bundle(t, func(d string) {
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "retention:\n  releases: 3\n  backups: 7\n", "", 1)
			})
		})

		rel, err := release.Load(dir)
		if err != nil {
			t.Fatalf("a manifest with no retention block was refused: %v", err)
		}
		if rel.Manifest.Retention.Releases != domain.DefaultRetentionReleases {
			t.Errorf("releases = %d, want the default %d",
				rel.Manifest.Retention.Releases, domain.DefaultRetentionReleases)
		}
		if rel.Manifest.Retention.Backups != domain.DefaultRetentionBackups {
			t.Errorf("backups = %d, want the default %d",
				rel.Manifest.Retention.Backups, domain.DefaultRetentionBackups)
		}
	})

	for field, want := range map[string]string{
		"releases": "retention.releases",
		"backups":  "retention.backups",
	} {
		t.Run("an explicit zero for "+field+" is refused", func(t *testing.T) {
			dir := bundle(t, func(d string) {
				edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
					return strings.Replace(s, "  "+field+": ", "  "+field+": 0 #", 1)
				})
			})

			_, err := release.Load(dir)
			if err == nil {
				t.Fatal("a manifest keeping zero of something was accepted")
			}
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal does not name the field: %v", err)
			}
		})
	}
}

// TestDeclaredReleaseNotesMustExist.
//
// Every other path a bundle ships is declared and existence-checked; release
// notes must not be the one exception, or a bundle can promise notes and ship
// none -- showing an operator nothing at the moment they were told to read
// something.
func TestDeclaredReleaseNotesMustExist(t *testing.T) {
	dir := bundle(t, func(dir string) {
		if err := os.Remove(filepath.Join(dir, "RELEASE.md")); err != nil {
			t.Fatal(err)
		}
	})

	_, err := release.Load(dir)
	if err == nil {
		t.Fatal("a declared-but-missing release_notes must fail verification")
	}
	if !strings.Contains(err.Error(), "metadata.release_notes") {
		t.Errorf("the refusal should name the field: %v", err)
	}
}

func TestLoadSecretSchemaRefusesWhatItCannotRead(t *testing.T) {
	dir := bundle(t, func(d string) {
		edit(t, filepath.Join(d, "secrets.schema.yaml"),
			func(string) string { return "\tnot: [valid" })
	})

	// The bundle itself still loads: the schema is read separately, when a
	// secret operation needs it.
	rel, err := release.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := release.LoadSecretSchema(rel); err == nil {
		t.Error("an unparseable secret schema was accepted")
	}
}

// TestASecretSchemaSymlinkOutOfTheBundleIsRefused pins why LoadSecretSchema
// may read with os.ReadFile: the bundle never loads with a symlink in it, so no
// schema is read through one, and none can be quoted back in a parse error.
func TestASecretSchemaSymlinkOutOfTheBundleIsRefused(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "host.yaml")
	dir := bundle(t, func(d string) {
		schema := filepath.Join(d, "secrets.schema.yaml")
		raw, err := os.ReadFile(schema)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(outside, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(schema); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, schema); err != nil {
			t.Fatal(err)
		}
	})

	_, err := release.Load(dir)
	if err == nil || !strings.Contains(err.Error(), "non-regular file") {
		t.Fatalf("a bundle whose secret schema is a symlink out of it loaded: %v", err)
	}
}

func TestLoadSecretSchemaOnABundleThatDeclaresNone(t *testing.T) {
	dir := bundle(t, func(d string) {
		edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
			return strings.Replace(s, "  schema: secrets.schema.yaml\n", "", 1)
		})
	})

	rel, err := release.Load(dir)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		t.Fatalf("a release declaring no secret schema must not be an error: %v", err)
	}
	if len(schema.Secrets) != 0 {
		t.Errorf("schema = %+v, want empty", schema)
	}
}

func TestASchemaDeclaringAnOwnerNeedsTheFloor(t *testing.T) {
	withOwner := func(floor string) string {
		return bundle(t, func(d string) {
			edit(t, filepath.Join(d, "secrets.schema.yaml"), func(s string) string {
				return strings.Replace(s, "    services: [app]\n", "    owner: \"65532:65532\"\n    services: [app]\n", 1)
			})
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				line := ""
				if floor != "" {
					line = "  min_manager_version: \"" + floor + "\"\n"
				}
				return strings.Replace(s, "  min_manager_version: \"0.0.0\"\n", line, 1)
			})
		})
	}

	for _, floor := range []string{"", "0.5.0"} {
		rel, err := release.Load(withOwner(floor))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		_, err = release.LoadSecretSchema(rel)
		if err == nil {
			t.Fatalf("an owner under a floor of %q was accepted; an older manager would call it an unknown field", floor)
		}
		for _, want := range []string{"owner", domain.SecretOwnerMinManagerVersion} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("the refusal should name %q: %v", want, err)
			}
		}
	}

	rel, err := release.Load(withOwner(domain.SecretOwnerMinManagerVersion))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		t.Fatalf("a schema at the floor must load: %v", err)
	}
	decl, _ := schema.Declaration("session_key")
	if decl.Owner.String() != "65532:65532" {
		t.Errorf("owner = %q, want 65532:65532", decl.Owner)
	}
}

// TestASchemaDeclaringEnvNeedsTheFloor. An older manager decodes the schema
// strictly and would call `env` an unknown field (RFC 0064 decision 7).
func TestASchemaDeclaringEnvNeedsTheFloor(t *testing.T) {
	withEnv := func(floor string) string {
		return bundle(t, func(d string) {
			edit(t, filepath.Join(d, "secrets.schema.yaml"), func(s string) string {
				return strings.Replace(s, "    services: [app]\n", "    env: SESSION_KEY\n    services: [app]\n", 1)
			})
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "  min_manager_version: \"0.0.0\"\n",
					"  min_manager_version: \""+floor+"\"\n", 1)
			})
		})
	}

	rel, err := release.Load(withEnv("0.19.0"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err = release.LoadSecretSchema(rel); err == nil {
		t.Fatal("env under a 0.19.0 floor was accepted; an older manager would call it an unknown field")
	}
	for _, want := range []string{"env", "0.20.0"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal should name %q: %v", want, err)
		}
	}

	rel, err = release.Load(withEnv("0.20.0"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		t.Fatalf("a schema at the floor must load: %v", err)
	}
	if decl, _ := schema.Declaration("session_key"); decl.Env != "SESSION_KEY" {
		t.Errorf("env = %q, want SESSION_KEY", decl.Env)
	}
}

// TestASchemaGeneratingAHybridKeyNeedsTheFloor. An older manager refuses
// age-hybrid-key as an unknown generator; the floor makes it say it is too old
// (RFC 0077 decision 9).
func TestASchemaGeneratingAHybridKeyNeedsTheFloor(t *testing.T) {
	withHybrid := func(floor string) string {
		return bundle(t, func(d string) {
			edit(t, filepath.Join(d, "secrets.schema.yaml"), func(s string) string {
				return strings.Replace(s, "      kind: hex\n      length: 64\n", "      kind: age-hybrid-key\n", 1)
			})
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "  min_manager_version: \"0.0.0\"\n",
					"  min_manager_version: \""+floor+"\"\n", 1)
			})
		})
	}

	rel, err := release.Load(withHybrid("0.23.0"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err = release.LoadSecretSchema(rel); err == nil {
		t.Fatal("age-hybrid-key under a 0.23.0 floor was accepted; an older manager would call it unknown")
	}
	for _, want := range []string{"age-hybrid-key", domain.AgeHybridKeyMinManagerVersion} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal should name %q: %v", want, err)
		}
	}

	rel, err = release.Load(withHybrid(domain.AgeHybridKeyMinManagerVersion))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	schema, err := release.LoadSecretSchema(rel)
	if err != nil {
		t.Fatalf("a schema at the floor must load: %v", err)
	}
	if decl, _ := schema.Declaration("session_key"); decl.Generator.Kind != domain.GeneratorAgeHybridKey {
		t.Errorf("generator = %q, want age-hybrid-key", decl.Generator.Kind)
	}
}

// TestAnEnvVariableTheManagerSetsInAOneShotIsRefused. A migrate or a task
// gets the manager's own variables over the env file, so an env secret by one
// of those names would be replaced in that run silently (#464).
func TestAnEnvVariableTheManagerSetsInAOneShotIsRefused(t *testing.T) {
	withEnv := func(variable string) string {
		return bundle(t, func(d string) {
			edit(t, filepath.Join(d, "secrets.schema.yaml"), func(s string) string {
				return strings.Replace(s, "    services: [app]\n", "    env: "+variable+"\n    services: [app]\n", 1)
			})
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "  min_manager_version: \"0.0.0\"\n", "  min_manager_version: \"0.20.0\"\n", 1)
			})
		})
	}
	for _, variable := range []string{"DEMO_PHASE", "DEMO_RELEASE_VERSION", "DEMO_DRY_RUN", "MORZER_INPUT_TOKEN"} {
		rel, err := release.Load(withEnv(variable))
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if _, err := release.LoadSecretSchema(rel); err == nil || !strings.Contains(err.Error(), variable) {
			t.Errorf("env %s was accepted, or refused without naming it: %v", variable, err)
		}
	}
	rel, err := release.Load(withEnv("DEMO_PASSWORD"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if _, err := release.LoadSecretSchema(rel); err != nil {
		t.Errorf("a name under the release's prefix that the manager never sets was refused: %v", err)
	}
}

// TestAManifestForANewerManagerSaysSo.
//
// Strict decoding rejects an unknown field before anything reads
// `min_manager_version`, which is checked by CheckUpgrade on an *already
// decoded* manifest. So the mechanism built to say "you need a newer manager"
// could never speak, and a release using a field this build predates reported a
// typo in a file the operator did not write.
//
// The two rows are a pair and neither is sufficient alone. Without the first,
// the lenient pass is not running. Without the second, it is running and
// swallowing every genuine typo into a confusing version error.
func TestAManifestForANewerManagerSaysSo(t *testing.T) {
	t.Cleanup(func() { release.SetManagerVersion(domain.Version{}) })
	release.SetManagerVersion(domain.MustParseVersion("1.2.0"))

	cases := []struct {
		name       string
		floor      string
		wantErrIs  error
		wantPhrase string
		why        string
	}{
		{
			name:       "a raised floor explains the unknown field",
			floor:      "2.0.0",
			wantErrIs:  domain.ErrIncompatible,
			wantPhrase: "requires morzer 2.0.0 or newer",
			why:        "the release says what it needs, instead of the decoder blaming a typo",
		},
		{
			name:       "no floor leaves the unknown field as a typo",
			floor:      "",
			wantErrIs:  nil,
			wantPhrase: `unknown field "future_field"`,
			why:        "a genuine typo must not be reported as a version problem",
		},
		{
			name:       "a floor this build meets decides nothing",
			floor:      "1.0.0",
			wantErrIs:  nil,
			wantPhrase: `unknown field "future_field"`,
			why:        "the check refuses only what it must, so it cannot mask ordinary faults",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := "manifest.yaml"
			doc := "api_version: selfhost/v1alpha1\nkind: application-release\n"
			if tc.floor != "" {
				doc += "compatibility:\n  min_manager_version: " + tc.floor + "\n"
			}
			doc += "runtime:\n  future_field: hello\n"

			_, err := release.ParseManifest([]byte(doc), src)
			if err == nil {
				t.Fatalf("expected a refusal: %s", tc.why)
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Errorf("error is not %v: %v (%s)", tc.wantErrIs, err, tc.why)
			}
			if !strings.Contains(err.Error(), tc.wantPhrase) {
				t.Errorf("want %q in the message, got: %v (%s)", tc.wantPhrase, err, tc.why)
			}
		})
	}
}

// The refusal names the release's version as versions are written, so a manifest that
// says v1.3.0 is the release a document calls 1.3.0. One that is no version is kept as
// it is.
func TestTheNewerManagerRefusalNamesTheReleasesVersion(t *testing.T) {
	t.Cleanup(func() { release.SetManagerVersion(domain.Version{}) })
	release.SetManagerVersion(domain.MustParseVersion("1.2.0"))
	for written, want := range map[string]string{"1.3.0": "1.3.0", "v1.3.0": "1.3.0", "soon": "soon"} {
		_, err := release.ParseManifest([]byte("metadata:\n  version: "+written+"\n"+
			"compatibility:\n  min_manager_version: 2.0.0\n"), "manifest.yaml")
		needs, ok := errors.AsType[*release.NeedsManagerError](err)
		if !ok || needs.Version != want {
			t.Errorf("version %s: got %v from %v, want %s", written, needs, err, want)
		}
	}
}

// TestTheManagerVersionCheckIsSkippedWhenUnknown.
//
// A build with no stamped version -- `go run`, a test binary -- must behave
// exactly as before rather than refusing everything or accepting everything.
func TestTheManagerVersionCheckIsSkippedWhenUnknown(t *testing.T) {
	t.Cleanup(func() { release.SetManagerVersion(domain.Version{}) })
	release.SetManagerVersion(domain.Version{})

	doc := "api_version: selfhost/v1alpha1\nkind: application-release\n" +
		"compatibility:\n  min_manager_version: 99.0.0\n" +
		"runtime:\n  future_field: hello\n"

	_, err := release.ParseManifest([]byte(doc), "manifest.yaml")
	if err == nil {
		t.Fatal("the strict decode must still run")
	}
	if !strings.Contains(err.Error(), `unknown field "future_field"`) {
		t.Errorf("an unknown manager version must not change what is reported: %v", err)
	}
}

// A release declaring `runtimes:` gets its files checked at load, like one
// using the deprecated block.
//
// checkReferencedFiles walked only `runtime:`, so a manifest using the new
// spelling had none of its paths checked at all -- a missing compose file
// loaded clean and surfaced three steps into a deployment, which is the
// failure this check exists to move earlier. The vendor's own spelling is
// asserted in the message for the same reason validation uses it: a field name
// pointing at a block they do not have sends them looking for the wrong thing.
func TestAMissingFileIsCaughtUnderTheRuntimesSpelling(t *testing.T) {
	dir := bundle(t, func(dir string) {
		edit(t, filepath.Join(dir, "manifest.yaml"), func(s string) string {
			// One file added to the block the fixture already has.
			// This used to replace a whole legacy block with the new
			// spelling; the fixture is written in the new spelling
			// now, which is what decision 23 leaves.
			return strings.Replace(s,
				"      - compose/compose.yaml",
				"      - compose/compose.yaml\n      - compose/missing.yaml", 1)
		})
	})

	_, err := release.Load(dir)

	if err == nil {
		t.Fatal("a release naming a file it does not ship must not load")
	}
	if !strings.Contains(err.Error(), "compose/missing.yaml") {
		t.Errorf("the missing file is not named: %v", err)
	}
	if !strings.Contains(err.Error(), "runtimes.compose.files") {
		t.Errorf("the field named must be the one the vendor wrote: %v", err)
	}
}

// TestManifestAtReadsBothShapesOfBundle is the fix for a join written three
// times: `releasePath + "/manifest.yaml"`, which for a `.tar.zst` names a path
// that cannot exist.
//
// Both shapes asserted in one test, because the defect was never that either
// branch was wrong -- it was that only one of them existed, and the surface
// that accepts both is what made that invisible.
func TestManifestAtReadsBothShapesOfBundle(t *testing.T) {
	dir := bundle(t, nil)

	fromDir, err := release.ManifestAt(dir)
	if err != nil {
		t.Fatalf("a bundle directory must be readable: %v", err)
	}
	if fromDir.Metadata.Name != "demo" {
		t.Fatalf("product from a directory = %q, want demo", fromDir.Metadata.Name)
	}

	archive := filepath.Join(t.TempDir(), "demo-1.2.0.tar.zst")
	if err := release.WriteSums(dir); err != nil {
		t.Fatal(err)
	}
	if err := release.WriteArchive(dir, archive, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}

	fromArchive, err := release.ManifestAt(archive)
	if err != nil {
		t.Fatalf("an archive must be readable without extracting it: %v", err)
	}
	if fromArchive.Metadata.Name != "demo" {
		t.Fatalf("product from an archive = %q, want demo", fromArchive.Metadata.Name)
	}
}

// An archive whose first entry is not the manifest is refused rather than
// searched. The ordering is a guarantee RFC 0014 decision 2 makes, and a reader
// that falls back to scanning is what turns a guarantee into a convention.
func TestManifestAtRefusesAnArchiveThatDoesNotLeadWithTheManifest(t *testing.T) {
	dir := t.TempDir()
	writeFixture(t, dir, "aaa-first.txt", "not the manifest")
	writeFixture(t, dir, "manifest.yaml", "api_version: selfhost/v1alpha1\n")

	archive := filepath.Join(t.TempDir(), "wrong-order.tar.zst")
	if err := atomicfs.WriteTarZst(archive, dir,
		[]string{"aaa-first.txt", "manifest.yaml"}, time.Unix(0, 0)); err != nil {
		t.Fatal(err)
	}

	_, err := release.ManifestAt(archive)
	if err == nil {
		t.Fatal("an archive not leading with the manifest must be refused")
	}
	if !strings.Contains(err.Error(), "does not begin with manifest.yaml") {
		t.Errorf("the refusal must name what it expected: %v", err)
	}
}

// A bundle directory is read as a directory whatever it is called.
//
// ManifestAt chose by suffix, and `--release` takes an arbitrary path — so a
// directory a vendor happened to name `demo-1.2.0.tar.zst` was opened as a
// compressed archive and failed before anything was staged. Found in review.
func TestManifestAtReadsADirectoryNamedLikeAnArchive(t *testing.T) {
	src := bundle(t, nil)
	misleading := filepath.Join(t.TempDir(), "demo-1.2.0.tar.zst")
	if err := os.Rename(src, misleading); err != nil {
		t.Fatal(err)
	}

	m, err := release.ManifestAt(misleading)
	if err != nil {
		t.Fatalf("a directory is a directory whatever it is named: %v", err)
	}
	if m.Metadata.Name != "demo" {
		t.Errorf("product = %q, want demo", m.Metadata.Name)
	}
}

// withAStep is the example bundle declaring two boot steps, from the YAML a
// vendor writes, whose executable mutate may then break (RFC 0075 §5.1).
func withAStep(t *testing.T, mutate func(t *testing.T, dir string)) string {
	t.Helper()
	return bundle(t, func(d string) {
		edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
			s = strings.Replace(s, `min_manager_version: "0.0.0"`, `min_manager_version: "`+domain.BootMinManagerVersion+`"`, 1)
			return s + "\nboot:\n  - name: killswitch\n    stage: before-network\n" +
				"    command: [hooks/boot-killswitch, --strict]\n    timeout: 10s\n" +
				"  - name: modules\n    stage: before-services\n    command: [hooks/boot-killswitch]\n" +
				"    profiles: [embedded]\n    platforms: [linux]\n    on_failure: continue\n"
		})
		if err := os.WriteFile(filepath.Join(d, "hooks", "boot-killswitch"), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		if mutate != nil {
			mutate(t, d)
		}
	})
}

// A step's command is held to what a hook's is, at load, which `release
// verify` runs (decision 22): root runs it at every boot with nobody watching.
func TestLoadRefusesAStepThatCannotRun(t *testing.T) {
	rel, err := release.Load(withAStep(t, nil))
	if err != nil {
		t.Fatalf("a bundle with well-formed steps was refused: %v", err)
	}
	if len(rel.Manifest.Boot) != 2 || rel.Manifest.Boot[0].Name != "killswitch" ||
		rel.Manifest.Boot[0].EffectiveTimeout() != 10*time.Second ||
		rel.Manifest.Boot[1].Profiles[0] != "embedded" {
		t.Errorf("the steps were not read as written: %+v", rel.Manifest.Boot)
	}

	for name, mutate := range map[string]func(*testing.T, string){
		"missing": func(t *testing.T, d string) {
			if err := os.Remove(filepath.Join(d, "hooks", "boot-killswitch")); err != nil {
				t.Fatal(err)
			}
		},
		"not executable": func(t *testing.T, d string) {
			if err := os.Chmod(filepath.Join(d, "hooks", "boot-killswitch"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		"undo missing": func(t *testing.T, d string) {
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "timeout: 10s\n", "timeout: 10s\n    undo: [hooks/boot-undo]\n", 1)
			})
		},
		"undo not executable": func(t *testing.T, d string) {
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "timeout: 10s\n", "timeout: 10s\n    undo: [hooks/boot-undo]\n", 1)
			})
			if err := os.WriteFile(filepath.Join(d, "hooks", "boot-undo"), []byte("#!/bin/sh\n"), 0o644); err != nil {
				t.Fatal(err)
			}
		},
		// "." is local, and would render the release's directory as the
		// unit's ExecStart=.
		"the release directory": func(t *testing.T, d string) {
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "command: [hooks/boot-killswitch, --strict]", "command: [.]", 1)
			})
		},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := release.Load(withAStep(t, mutate))
			if err == nil {
				t.Fatal("the bundle loaded with a step that cannot run")
			}
			if !strings.Contains(err.Error(), "boot[0]") {
				t.Errorf("the error does not name the step: %v", err)
			}
		})
	}

	// A key the vocabulary does not have is refused by strict decoding, so a
	// directive cannot ride in under a misspelling (decision 15).
	_, err = release.Load(bundle(t, func(d string) {
		edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
			return s + "\nboot:\n  - name: x\n    stage: before-network\n    command: [hooks/x]\n    after: [network.target]\n"
		})
	}))
	if err == nil || !strings.Contains(err.Error(), "after") {
		t.Errorf("an unknown key in a step was not refused by name: %v", err)
	}
}
