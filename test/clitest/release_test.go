package clitest_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/test/clitest"
)

// The release store is what `update --to` installs from and what `rollback`
// returns to, so what these assert is mostly about refusals: a bundle that
// does not verify must not land in it, and a prune must not remove the thing
// rollback needs.

func TestReleaseFetchPutsABundleInTheStoreWithoutActivatingIt(t *testing.T) {
	r := clitest.NewInstalled(t)

	out := r.Run("release", "fetch", r.BundleAt("1.3.0"))
	out.ExitCode(0).OutputContains("1.3.0")

	// In the store...
	stored := filepath.Join(r.Root, "opt", "demo", "releases", "1.3.0", "manifest.yaml")
	if _, err := os.Stat(stored); err != nil {
		t.Fatalf("the fetched release is not in the store: %v", err)
	}

	// ...and not current. `fetch` stages, `apply` activates; a fetch that
	// activated would make `release fetch` a deployment.
	current := r.Run("release", "show").ExitCode(0)
	current.OutputContains("1.2.0")
}

func TestReleaseFetchIsIdempotentForTheSameBundle(t *testing.T) {
	r := clitest.NewInstalled(t)
	bundle := r.BundleAt("1.3.0")

	r.Run("release", "fetch", bundle).ExitCode(0)
	again := r.Run("release", "fetch", bundle)

	again.ExitCode(0).OutputContains("already present")
}

// TestReleaseFetchRefusesTwoBundlesClaimingOneVersion is what content-addressed
// identity exists to catch.
func TestReleaseFetchRefusesTwoBundlesClaimingOneVersion(t *testing.T) {
	r := clitest.NewInstalled(t)

	first := r.BundleAt("1.3.0")
	r.Run("release", "fetch", first).ExitCode(0)

	// The same version, one byte different.
	second := r.BundleAt("1.3.0")
	extra := filepath.Join(second, "compose", "extra.yaml")
	if err := os.WriteFile(extra, []byte("# a different bundle\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	out := r.Run("release", "fetch", second)
	out.Failed()
	out.OutputContains("different digest")
	out.OutputContains("same version")
}

func TestReleaseFetchOfSomethingThatIsNotThere(t *testing.T) {
	r := clitest.NewInstalled(t)

	out := r.Run("release", "fetch", filepath.Join(t.TempDir(), "not-a-bundle"))
	out.Failed().OutputContains("not-a-bundle")
}

func TestReleaseList(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0")

	plain := r.Run("release", "list")
	plain.ExitCode(0)
	for _, want := range []string{"1.2.0", "1.3.0", "1.4.0"} {
		plain.OutputContains(want)
	}

	r.Run("release", "list", "--json").ExitCode(0).FieldLen("data", 3)
}

func TestReleaseShow(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0")

	// No argument: the installed one.
	r.Run("release", "show").ExitCode(0).OutputContains("1.2.0")

	// A version in the store.
	r.Run("release", "show", "1.3.0").ExitCode(0).OutputContains("1.3.0")

	// A directory, which works on a machine with no installation at all.
	r.Run("release", "show", r.Bundle).ExitCode(0).OutputContains("demo")

	// A version nobody fetched.
	notThere := r.Run("release", "show", "9.9.9")
	notThere.Failed().OutputContains("not installed")
	notThere.OutputContains("release list")

	// Neither a path nor a version.
	r.Run("release", "show", "wednesday").Failed().
		OutputContains("neither a directory nor a version")
}

func TestReleaseVerify(t *testing.T) {
	r := clitest.New(t)

	good := r.Run("release", "verify", r.Bundle)
	good.ExitCode(0).OutputContains("sha256:")

	// A digest that does not match is the whole point of the command.
	bad := r.Run("release", "verify", r.Bundle,
		"--digest", "sha256:"+strings.Repeat("0", 64))
	bad.Failed().OutputContains("digest")
}

// The vendor asked for the signature check, so the refusal is about their key
// and their unsigned bundle. A build machine has no installation, and pointing
// it at `require_signature` sends the vendor looking for a setting that does
// not exist there.
func TestReleaseVerifyWithAKeyRefusesAnUnsignedBundleInTheVendorsTerms(t *testing.T) {
	r := clitest.New(t)
	_, key := minisignKeypair(t)

	// The example bundle carries no SHA256SUMS, which is optional, and
	// minisign cannot sign a file that is not there: the hint sends the
	// vendor to `release build` first.
	r.Run("release", "verify", r.Bundle, "--signing-key", key).Failed().
		OutputContains("--signing-key", "not signed", "release build", "minisign -Sm").
		NoOutputContains("installation policy", "require_signature")
}

func TestReleaseVerifyOfSomethingThatIsNotABundle(t *testing.T) {
	r := clitest.New(t)

	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "readme.txt"), []byte("hi"), 0o644); err != nil {
		t.Fatal(err)
	}

	r.Run("release", "verify", dir).Failed().
		OutputContains("manifest.yaml")
}

// TestReleasePruneNeverRemovesWhatRollbackNeeds is the guard that makes the
// command safe to put in a timer.
func TestReleasePruneNeverRemovesWhatRollbackNeeds(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")

	// Keep nothing beyond the active ones. The current release must
	// survive regardless.
	out := r.Run("release", "prune", "--keep", "1")
	out.ExitCode(0)

	list := r.Run("release", "list")
	list.ExitCode(0).OutputContains("1.2.0")
}

func TestReleasePruneDryRunRemovesNothing(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")

	before := storeEntries(t, r)

	out := r.Run("release", "prune", "--keep", "1", "--dry-run")
	out.ExitCode(0).OutputContains("would remove")

	if got := storeEntries(t, r); got != before {
		t.Errorf("a dry run removed releases: %d entries became %d", before, got)
	}
}

func TestReleasePruneWithNothingToDo(t *testing.T) {
	r := clitest.NewInstalled(t)

	r.Run("release", "prune").ExitCode(0).
		OutputContains("nothing to prune")
}

func TestReleasePruneJSON(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")

	out := r.Run("release", "prune", "--keep", "1", "--json").ExitCode(0)
	out.Field("data.removed")
	out.Field("data.retained")

	// Every release here names the current release's images, so none goes:
	// the lists are empty rather than absent, and the act says it was one.
	if dry, _ := out.Field("data.dry_run").(bool); dry {
		t.Error("an act reported itself as a dry run")
	}
	out.FieldLen("data.images.removed", 0)
	out.FieldLen("data.images.kept", 0)

	plan := r.Run("release", "prune", "--keep", "0", "--dry-run", "--json").ExitCode(0)
	if dry, _ := plan.Field("data.dry_run").(bool); !dry {
		t.Error("a plan read the same as an act")
	}
}

func storeEntries(t *testing.T, r *clitest.Runner) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(r.Root, "opt", "demo", "releases"))
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

// TestReleaseVerifyRefusesATemplateThatCannotParse.
//
// The command's own help calls it "the command a bundle vendor runs in their
// own CI", and before RFC 0013 P1 it printed `bundle is valid` for a bundle
// whose template could not render: it validated the manifest, checked that
// every referenced file *existed*, computed the digest, and never parsed one.
// The failure then arrived during an operator's `apply`, part-way through a
// journaled operation, on a machine belonging to someone who did not write it.
//
// Both halves are asserted. Without the second, the gate could refuse every
// bundle and still look correct here.
func TestReleaseVerifyRefusesATemplateThatCannotParse(t *testing.T) {
	r := clitest.New(t)

	tmpl := filepath.Join(r.Bundle, "templates", "application.yaml.tmpl")
	original, err := os.ReadFile(tmpl)
	if err != nil {
		t.Fatalf("cannot read the example template: %v", err)
	}

	// An unterminated action. A parse failure needs no installation, no
	// parameters and no network, which is what makes checking it safe in
	// the path a vendor runs on every commit.
	broken := "server:\n  url: {{ .Installation.URL\n"
	if err := os.WriteFile(tmpl, []byte(broken), 0o600); err != nil {
		t.Fatalf("cannot write the broken template: %v", err)
	}

	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("does not parse")

	if err := os.WriteFile(tmpl, original, 0o600); err != nil {
		t.Fatalf("cannot restore the template: %v", err)
	}
	r.Run("release", "verify", r.Bundle).ExitCode(0).
		OutputContains("bundle is valid")
}

// TestReleaseVerifyRefusesAProviderThisManagerDoesNotHave: the provider names
// were never read, so a manifest asking for `vault` verified, installed and ran
// on sops-age without a word. Refused where the vendor can still change it; the
// commands that install a release only warn, and the half that the operator
// sees is pinned in ops.
func TestReleaseVerifyRefusesAProviderThisManagerDoesNotHave(t *testing.T) {
	r := clitest.New(t)

	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	original, err := os.ReadFile(manifest)
	require.NoError(t, err)
	vault := strings.Replace(string(original), "secrets: {name: sops-age}", "secrets: {name: vault}", 1)
	require.NotEqual(t, string(original), vault, "the fixture no longer names its secrets provider")
	require.NoError(t, os.WriteFile(manifest, []byte(vault), 0o600))

	r.Run("release", "verify", r.Bundle).ExitCode(2).
		StderrContains("providers.secrets.name", `"vault"`, "sops-age")

	require.NoError(t, os.WriteFile(manifest, original, 0o600))
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestPruneNeverRemovesAStagedCandidate.
//
// Staging ahead of the operator's decision is most of what makes channel
// following worth having, and a retention pass that pruned the candidate it had
// just fetched would make it pointless -- the decision would still be waiting,
// with the bundle gone.
//
// The candidate is written through the real state store rather than by hand, so
// a change to how it is stored breaks this test rather than leaving it passing
// against a shape nothing produces.
func TestPruneNeverRemovesAStagedCandidate(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")
	ctx := context.Background()

	store := state.New(domain.PathsUnder(r.Root, "demo"))
	require.NoError(t, store.SetUpdateCandidate(ctx, domain.UpdateCandidate{
		SchemaVersion:  domain.UpdateCandidateSchemaVersion,
		SourceRef:      "oci://registry.example/demo/bundle:stable",
		UpstreamDigest: "sha256:" + strings.Repeat("a", 64),
		Name:           "demo",
		Version:        domain.MustParseVersion("1.3.0"),
		Root:           filepath.Join(r.Root, "opt", "demo", "releases", "1.3.0"),
	}))

	// 1.3.0 is the oldest inactive release, so it is the first thing a
	// prune with no room reaches -- which is what makes it the one worth
	// asserting. A candidate that retention would have kept anyway proves
	// nothing about the exemption.
	r.Run("release", "prune", "--keep", "1").ExitCode(0).OutputContains("1.4.0")

	r.Run("release", "list").ExitCode(0).OutputContains("1.3.0")
}

// TestRetentionCountsOnlyTheReleasesItMayRemove.
//
// `--keep` is documented in three places -- the flag's own help, the manifest
// reference and the retention policy -- as the number of *non-active* releases
// to retain. The pass counted the exempt ones toward it, so every role a release
// held ate one of the slots the operator asked for: on a machine with a current
// and a previous release, `--keep 1` retained nothing at all.
//
// The staged candidate is what makes this assertable without an update: it is an
// exempt release sorting *above* the inactive ones, which is the arrangement the
// miscount needs. On a real machine that arrangement is just "current is the
// newest release", which is every machine.
func TestRetentionCountsOnlyTheReleasesItMayRemove(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")
	ctx := context.Background()

	store := state.New(domain.PathsUnder(r.Root, "demo"))
	require.NoError(t, store.SetUpdateCandidate(ctx, domain.UpdateCandidate{
		SchemaVersion:  domain.UpdateCandidateSchemaVersion,
		SourceRef:      "oci://registry.example/demo/bundle:stable",
		UpstreamDigest: "sha256:" + strings.Repeat("b", 64),
		Name:           "demo",
		Version:        domain.MustParseVersion("1.5.0"),
		Root:           filepath.Join(r.Root, "opt", "demo", "releases", "1.5.0"),
	}))

	// Exempt: 1.2.0 current and 1.5.0 staged. Inactive: 1.4.0 and 1.3.0, of
	// which `--keep 1` retains the newer.
	out := r.Run("release", "prune", "--keep", "1").ExitCode(0)
	out.OutputContains("1.3.0")

	list := r.Run("release", "list").ExitCode(0)
	list.OutputContains("1.4.0")
	// And the reason 1.5.0 survived is visible, rather than leaving an
	// operator arguing with the retention policy about a release they can
	// see and cannot remove. The marker and the word, because the marker
	// alone is a character an operator has to look up.
	list.SaysAll("+ 1.5.0", "staged")
}

// TestEachCheckCatchesWhatTheOneBeforeCannot keeps verify's three template
// passes from collapsing into one another.
//
// A template naming a secret the schema does not declare parses perfectly: it is
// a function call with a string argument. Reading the template finds it, so
// plain `verify` refuses it. A field read through a dot `with` has moved is out
// of reach of reading -- only the value says what the dot is -- and rendering
// finds it. Without each half asserted here, `--render-check` could become an
// alias for the plain pass, or the plain pass could quietly stop reading, and
// nothing would notice.
func TestEachCheckCatchesWhatTheOneBeforeCannot(t *testing.T) {
	r := clitest.New(t)

	tmpl := filepath.Join(r.Bundle, "templates", "application.yaml.tmpl")
	original, err := os.ReadFile(tmpl)
	if err != nil {
		t.Fatalf("cannot read the example template: %v", err)
	}

	// Valid syntax, undeclared secret. This is the shape of a real typo:
	// the schema calls it db_password.
	broken := "secrets:\n  db: {{ secretFile .Secrets \"db_passwrod\" }}\n"
	if err := os.WriteFile(tmpl, []byte(broken), 0o600); err != nil {
		t.Fatalf("cannot write the template: %v", err)
	}
	failed := r.Run("release", "verify", r.Bundle).Failed()
	failed.OutputContains("does not declare")
	// And names the secret, because "does not declare" alone tells an
	// author which template failed and nothing about what.
	failed.OutputContains("db_passwrod")

	moved := "data: {{ with .Paths }}{{ .Dta }}{{ end }}\n"
	if err := os.WriteFile(tmpl, []byte(moved), 0o600); err != nil {
		t.Fatalf("cannot write the template: %v", err)
	}
	r.Run("release", "verify", r.Bundle).ExitCode(0).
		OutputContains("bundle is valid")
	r.Run("release", "verify", r.Bundle, "--render-check").Failed().
		OutputContains("does not render")

	// A correct bundle still passes both, so neither gate starts refusing
	// what it is supposed to bless.
	if err := os.WriteFile(tmpl, original, 0o600); err != nil {
		t.Fatalf("cannot restore the template: %v", err)
	}
	r.Run("release", "verify", r.Bundle).ExitCode(0)
	r.Run("release", "verify", r.Bundle, "--render-check").ExitCode(0).
		OutputContains("synthetic context")
}

// TestVerifyRefusesWhatTheRuntimeFilesNeedAndTheManifestDoesNotDeclare covers
// the two halves of a release that only meet at deployment.
//
// An image variable no manifest entry sets falls back to whatever default the
// Compose file carries, so the manifest's digest pin decides nothing; a secret
// restarting a service no file defines fails the first rotation. Both are read
// from the files, so plain `verify` refuses them with no Docker installed. The
// service lives in a profile's file, which is read too.
func TestVerifyRefusesWhatTheRuntimeFilesNeedAndTheManifestDoesNotDeclare(t *testing.T) {
	r := clitest.New(t)
	edit := func(rel, old, new string) func() {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path,
			[]byte(strings.Replace(string(original), old, new, 1)), 0o600))
		return func() { require.NoError(t, os.WriteFile(path, original, 0o600)) }
	}

	restore := edit("compose/compose.yaml", "${DEMO_IMAGE_APP:-", "${DEMO_IMAGE_AP:-")
	r.Run("release", "verify", r.Bundle).Failed().
		SaysAll("DEMO_IMAGE_AP is interpolated", "no image or parameter")
	restore()

	restore = edit("secrets.schema.yaml", "services: [app, db]", "services: [app, dbb]")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`secret "db_password" restarts service "dbb"`)
	restore()

	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestVerifyChecksTheEnvFileASecretIsDeliveredThrough: a secret a stock image
// reads from its environment reaches it only through the env_file the Compose
// file names, and an environment: entry for the same variable wins over it,
// even empty (RFC 0064 decisions 1, 5 and 14).
func TestVerifyChecksTheEnvFileASecretIsDeliveredThrough(t *testing.T) {
	r := clitest.New(t)
	edit := func(rel, old, new string) {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
	}
	edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
	edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")

	r.Run("release", "verify", r.Bundle).Failed().
		SaysAll(`service "app" takes a secret as a variable`, "DEMO_ENV_FILE_APP")

	edit("compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    env_file: ${DEMO_ENV_FILE_APP}\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0).
		OutputContains("warning: secret smtp_password reaches app as the variable SMTP_PASSWORD")

	edit("compose/compose.yaml", "      DEMO_LOG_LEVEL:", "      SMTP_PASSWORD: \"\"\n      DEMO_LOG_LEVEL:")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`service "app" sets SMTP_PASSWORD in its environment`)
}

// TestVerifyWantsTheEnvFileOnTheServiceItself: the variable interpolated
// anywhere else, here in a label, delivers nothing; only the service's own
// env_file does (#464).
func TestVerifyWantsTheEnvFileOnTheServiceItself(t *testing.T) {
	r := clitest.New(t)
	edit := func(rel, old, new string) {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
	}
	edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
	edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
	edit("compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    labels:\n      env-file: ${DEMO_ENV_FILE_APP}\n")

	r.Run("release", "verify", r.Bundle).Failed().
		SaysAll(`service "app" takes a secret as a variable`, "DEMO_ENV_FILE_APP")

	edit("compose/compose.yaml", "    labels:\n", "    env_file:\n      - path: ${DEMO_ENV_FILE_APP}\n    labels:\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestVerifyReadsAManagedEnvFileOnlyAsWritten: `format: raw` keeps the
// manager's quotes in the value, and `required: false` starts the service
// without its secret while the file is missing (#464).
func TestVerifyReadsAManagedEnvFileOnlyAsWritten(t *testing.T) {
	r := clitest.New(t)
	edit := func(rel, old, new string) {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
	}
	edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
	edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
	edit("compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    env_file:\n      - path: ${DEMO_ENV_FILE_APP}\n        format: raw\n")
	r.Run("release", "verify", r.Bundle).Failed().
		SaysAll(`service "app"`, "format: raw")

	edit("compose/compose.yaml", "        format: raw\n", "        required: false\n")
	r.Run("release", "verify", r.Bundle).Failed().
		SaysAll(`service "app"`, "required: false")

	edit("compose/compose.yaml", "        required: false\n", "        required: true\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestVerifyRefusesAnInheritedEnvironmentEntry: an `environment:` a service
// extends is merged into it, and wins over its env file as its own would
// (#464).
func TestVerifyRefusesAnInheritedEnvironmentEntry(t *testing.T) {
	r := clitest.New(t)
	edit := func(rel, old, new string) {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
	}
	edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
	edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
	edit("compose/compose.yaml", "services:\n  app:\n",
		"services:\n  defaults:\n    image: x\n    profiles: [never]\n    environment:\n      SMTP_PASSWORD: \"\"\n"+
			"  app:\n    extends: {service: defaults}\n    env_file: ${DEMO_ENV_FILE_APP}\n")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`service "app" sets SMTP_PASSWORD in its environment`)
}

// TestVerifyRefusesAQuadletUnitThatShadowsAnEnvSecret: Podman applies a unit's
// Environment= over its env file, so the unit's entry would win (#464).
func TestVerifyRefusesAQuadletUnitThatShadowsAnEnvSecret(t *testing.T) {
	r := clitest.New(t)
	dir := filepath.Join(r.Bundle, "quadlet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	write("demo-app.container", "[Container]\nImage=${DEMO_IMAGE_APP}\nEnvironment=SMTP_PASSWORD=\n")
	write("demo-db.container", "[Container]\nImage=${DEMO_IMAGE_DB}\n")
	edit := func(rel, old, new string) {
		t.Helper()
		path := filepath.Join(r.Bundle, rel)
		original, err := os.ReadFile(path)
		require.NoError(t, err)
		require.Contains(t, string(original), old)
		require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
	}
	edit("manifest.yaml", "runtimes:\n",
		"runtimes:\n  quadlet:\n    files: [quadlet/demo-app.container, quadlet/demo-db.container]\n")
	edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
	edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
		"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
	edit("compose/compose.yaml", "    restart: unless-stopped\n",
		"    restart: unless-stopped\n    env_file: ${DEMO_ENV_FILE_APP}\n")

	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`quadlet: service "app" sets SMTP_PASSWORD in its environment`)

	write("demo-app.container", "[Container]\nImage=${DEMO_IMAGE_APP}\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestVerifyOrdersInheritedEnvFilesAsComposeDoes: an extends target's env
// files come first and the service's own last, so its own static file after
// an inherited managed one wins, and an inherited static file before its own
// managed one does not (#464).
func TestVerifyOrdersInheritedEnvFilesAsComposeDoes(t *testing.T) {
	for name, files := range map[string][2]string{
		"own static after an inherited managed file":  {"${DEMO_ENV_FILE_APP}", "./defaults.env"},
		"inherited static before an own managed file": {"./defaults.env", "${DEMO_ENV_FILE_APP}"},
	} {
		t.Run(name, func(t *testing.T) {
			r := clitest.New(t)
			edit := func(rel, old, new string) {
				t.Helper()
				path := filepath.Join(r.Bundle, rel)
				original, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Contains(t, string(original), old)
				require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(original), old, new, 1)), 0o600))
			}
			edit("manifest.yaml", `min_manager_version: "0.0.0"`, `min_manager_version: "0.20.0"`)
			edit("secrets.schema.yaml", "    required: false\n    services: [app]\n",
				"    required: false\n    services: [app]\n    env: SMTP_PASSWORD\n")
			require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, "compose", "defaults.env"),
				[]byte("SMTP_PASSWORD=default\n"), 0o600))
			edit("compose/compose.yaml", "services:\n  app:\n",
				"services:\n  base:\n    image: x\n    profiles: [never]\n    env_file: [\""+files[0]+"\"]\n"+
					"  app:\n    extends: base\n    env_file: [\""+files[1]+"\"]\n")
			run := r.Run("release", "verify", r.Bundle)
			if files[1] == "./defaults.env" {
				run.Failed().OutputContains(`reads ./defaults.env after its env file, and it sets SMTP_PASSWORD`)
			} else {
				run.ExitCode(0)
			}
		})
	}
}

// TestVerifyChecksEveryRuntimeTheReleaseDeclares: an installation may be
// created on any runtime its release declares, so each one's files are read,
// and a problem names the runtime whose files have it
// (.telltale/logs/quadlet-adapter.md, "The wiring"). On every host: reading a runtime's
// files runs none of it, so a Mac checks a Quadlet bundle as Linux does.
func TestVerifyChecksEveryRuntimeTheReleaseDeclares(t *testing.T) {
	r := clitest.New(t)
	dir := filepath.Join(r.Bundle, "quadlet")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	write := func(name, text string) {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600))
	}
	write("demo-app.container", "[Container]\nImage=${DEMO_IMAGE_APP}\n")
	write("demo-db.container", "[Container]\nImage=${DEMO_IMAGE_DB}\n")
	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	raw, err := os.ReadFile(manifest)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(manifest, []byte(strings.Replace(string(raw), "runtimes:\n",
		"runtimes:\n  quadlet:\n    files: [quadlet/demo-app.container, quadlet/demo-db.container]\n", 1)), 0o600))
	r.Run("release", "verify", r.Bundle).ExitCode(0)

	write("demo-app.container", "[Container]\nImage=${DEMO_IMAGE_AP}\n")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("quadlet: DEMO_IMAGE_AP is interpolated")

	// A secret's service only compose defines is one only compose restarts,
	// so quadlet's files need not define it (#697).
	write("demo-app.container", "[Container]\nImage=${DEMO_IMAGE_APP}\n")
	require.NoError(t, os.Remove(filepath.Join(dir, "demo-db.container")))
	write("demo-dbb.container", "[Container]\nImage=${DEMO_IMAGE_DB}\n")
	require.NoError(t, os.WriteFile(manifest, []byte(strings.Replace(string(raw), "runtimes:\n",
		"runtimes:\n  quadlet:\n    files: [quadlet/demo-app.container, quadlet/demo-dbb.container]\n", 1)), 0o600))
	r.Run("release", "verify", r.Bundle).ExitCode(0)
}

// TestVerifyAndShowReadTheArchiveAnAuthorShips: the archive `release archive`
// writes is what reaches a customer, so it is what an author checks. It is
// unpacked as `init` unpacks one, checked as its directory would be, and the
// temporary directory it was unpacked into is gone afterwards.
func TestVerifyAndShowReadTheArchiveAnAuthorShips(t *testing.T) {
	r := clitest.New(t)
	r.Run("release", "build", r.Bundle).ExitCode(0)
	archive := filepath.Join(t.TempDir(), "demo-1.2.0.tar.zst")
	r.Run("release", "archive", r.Bundle, "--output", archive).ExitCode(0)

	scratch := t.TempDir()
	t.Setenv("TMPDIR", scratch)

	digest, _ := r.Run("--json", "release", "verify", r.Bundle).ExitCode(0).Field("data.digest").(string)
	require.NotEmpty(t, digest, "verify --json reports the digest")
	r.Run("release", "verify", archive, "--digest", digest).ExitCode(0).
		OutputContains("bundle is valid")
	r.Run("release", "verify", archive, "--digest", "sha256:"+strings.Repeat("0", 64)).Failed().
		OutputContains("expected")
	r.Run("release", "show", archive).ExitCode(0).
		OutputContains("demo").ShowsPath(archive)

	left, err := os.ReadDir(scratch)
	require.NoError(t, err)
	assert.Empty(t, left, "the archive was unpacked into a directory nothing removed")

	gz := filepath.Join(t.TempDir(), "demo-1.2.0.tar.gz")
	raw, err := os.ReadFile(archive)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(gz, raw, 0o600))
	for _, cmd := range []string{"verify", "show"} {
		r.Run("release", cmd, gz).Failed().
			SaysAll("is not a directory", "tar.zst archive", "`morzer release archive` writes")
	}

	// A directory is read as one, whatever its name says.
	named := filepath.Join(t.TempDir(), "demo.tar.zst")
	require.NoError(t, os.Rename(r.Bundle, named))
	r.Run("release", "verify", named).ExitCode(0)
	r.Run("release", "show", named).ExitCode(0).OutputContains("demo")
}

// TestDiffReadsADirectoryAnArchiveAndAnInstalledVersion: each argument is
// resolved as `release show` resolves one, and a difference is a report rather
// than a failure.
func TestDiffReadsADirectoryAnArchiveAndAnInstalledVersion(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0")
	next := r.BundleAt("1.4.0")
	r.Run("release", "build", next).ExitCode(0)
	archive := filepath.Join(t.TempDir(), "demo-1.4.0.tar.zst")
	r.Run("release", "archive", next, "--output", archive).ExitCode(0)

	for _, to := range []string{next, archive} {
		r.Run("release", "diff", "1.3.0", to).ExitCode(0).
			OutputContains("demo 1.3.0 -> demo 1.4.0", "files", "VERSION", "manifest.yaml").
			NoOutputContains("SHA256SUMS", "images", "parameters")
	}
	r.Run("--json", "release", "diff", "1.3.0", archive).ExitCode(0).
		FieldEquals("data.to", "demo 1.4.0").
		FieldLen("data.files", 2)
	r.Run("release", "diff", "1.3.0", "1.3.0").ExitCode(0).
		OutputContains("the same declarations and the same files")
	r.Run("release", "diff", "1.3.0", "9.9.9").Failed().
		SaysAll("release 9.9.9 is not installed")
}

// TestABundleThatCannotBeReadSaysWhy: a path the manager may not look at is
// reported as that, not as a version nobody installed.
func TestABundleThatCannotBeReadSaysWhy(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root traverses a 0000 directory, so this arrangement proves nothing")
	}
	r := clitest.NewInstalled(t)
	sealed := t.TempDir()
	if err := os.Chmod(sealed, 0o000); err != nil {
		t.Fatalf("cannot seal %s: %v", sealed, err)
	}
	t.Cleanup(func() { _ = os.Chmod(sealed, 0o755) })
	// The name carries an escape sequence, which the message quotes
	// rather than hands to the terminal.
	bundle := filepath.Join(sealed, "bundle\x1b[2J")

	r.Run("release", "show", bundle).Failed().
		SaysAll("cannot read", "permission denied", `bundle\x1b[2J"`).
		NoOutputContains("neither a directory nor a version", "\x1b")
	r.Run("release", "diff", bundle, r.Bundle).Failed().
		SaysAll("cannot read", "permission denied", `bundle\x1b[2J"`).
		NoOutputContains("neither a directory nor a version", "\x1b")
}

// TestRenderCheckIsOptIn.
//
// Decision 12 is that it stays opt-in permanently, so the default path must not
// acquire it by accident. A bundle that fails the render check and passes plain
// `verify` is the assertion; the reverse -- a flag that silently became the
// default -- is what it catches.
func TestRenderCheckIsOptIn(t *testing.T) {
	r := clitest.New(t)

	tmpl := filepath.Join(r.Bundle, "templates", "application.yaml.tmpl")
	// `.Urrl` does not exist on the installation: it parses, reading
	// cannot follow the dot `with` moved, and rendering it is an error
	// rather than an empty string because the renderer runs with
	// missingkey=error.
	if err := os.WriteFile(tmpl,
		[]byte("url: {{ with .Installation }}{{ .Urrl }}{{ end }}\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r.Run("release", "verify", r.Bundle).ExitCode(0)
	r.Run("release", "verify", r.Bundle, "--render-check").Failed()
}

// TestUpdateCheckRefusesRatherThanReportingUpToDate.
//
// The command's value is that it never answers a question nobody asked. A
// freshly installed machine here records a local path as its source -- `init`
// installs from one -- and a path keeps no tag list, so the check must say so
// rather than report that nothing newer exists.
func TestUpdateCheckRefusesRatherThanReportingUpToDate(t *testing.T) {
	r := clitest.NewInstalled(t)

	res := r.Run("update", "--check")
	res.Failed()
	out := res.Stdout + res.Stderr
	if strings.Contains(out, "nothing newer is offered") {
		t.Error("a check that could not run reported that nothing newer exists")
	}

	// --to names something already in the store; --check asks the source
	// what it offers. Silently ignoring one of them is the failure.
	r.Run("update", "--check", "--to", "1.3.0").Failed().
		OutputContains("alternatives")
}

// TestACandidateRecordThatCannotBeReadStopsThePruneAndShowsUpInStatus.
//
// The three role lookups that decide which releases are exempt used to discard
// their errors, so a read that failed answered "not current, not previous, not
// staged" -- and a retention pass acting on that answer removes the release a
// poll had just fetched, or worse. Refusing costs an operator a retry; the other
// way costs them the bundle, and on a failed read of the *current* release it
// costs them the deployment.
//
// The pair is asserted together because they are one decision: the record is
// authoritative while it exists, so nothing may quietly treat an unreadable one
// as an absent one -- and `status` is where an operator finds out why the prune
// refused.
func TestACandidateRecordThatCannotBeReadStopsThePruneAndShowsUpInStatus(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")

	paths := domain.PathsUnder(r.Root, "demo")
	require.NoError(t, os.WriteFile(paths.UpdateCandidateFile(),
		[]byte("{\"version\": \n"), 0o640))

	r.Run("release", "prune", "--keep", "1").Failed().
		OutputContains("update candidate")

	if got := storeEntries(t, r); got != 4 {
		t.Errorf("the prune removed %d release(s) it could not prove were unstaged", 4-got)
	}

	r.Run("status").ExitCode(0).OutputContains("cannot read the update candidate")
}

// TestReleaseFetchReportsWhatItFetched.
//
// `finish` is what publishes JSON, and it publishes the result's own data --
// so a payload assigned to the app beside it was overwritten by this call's
// empty one, and `release fetch --json` answered with a null data field. The
// command exists to be scripted: whatever fetched the bundle is the thing that
// needs its version and its root.
//
// Both runs are asserted, because the already-present branch is a second call
// with a second chance to drop the payload -- and it is the one a re-run hits.
func TestReleaseFetchReportsWhatItFetched(t *testing.T) {
	r := clitest.NewInstalled(t)
	bundle := r.BundleAt("1.3.0")

	first := r.Run("release", "fetch", bundle, "--json").ExitCode(0)
	first.FieldEquals("data.version", "1.3.0")
	first.Field("data.digest")
	first.Field("data.root")

	again := r.Run("release", "fetch", bundle, "--json").ExitCode(0)
	again.FieldEquals("data.version", "1.3.0")
}

// TestRetentionFallsBackThroughThePolicyNotPastIt.
//
// When no release is current, or the current one's manifest will not load,
// there is no vendor declaration to read -- and the fallback returned the
// built-in default directly, discarding `policy.retain_releases`. The
// precedence rule is that the operator's policy wins over the vendor's
// declaration, so losing the operator's number in the case where the vendor has
// none is precisely backwards.
//
// A broken current release is the reachable way there: a partial fetch, an
// interrupted apply, a half-restored root. That is also when an operator is most
// likely to be reclaiming disk.
func TestRetentionFallsBackThroughThePolicyNotPastIt(t *testing.T) {
	r := clitest.NewInstalled(t).FetchReleases("1.3.0", "1.4.0", "1.5.0")
	ctx := context.Background()

	store := state.New(domain.PathsUnder(r.Root, "demo"))
	inst, err := store.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Policy.RetainReleases = 1
	require.NoError(t, store.SaveInstallation(ctx, inst))

	require.NoError(t, os.Remove(filepath.Join(
		r.Root, "opt", "demo", "releases", "1.2.0", "manifest.yaml")))

	// No --keep: the number comes from the policy, which is the whole point.
	out := r.Run("release", "prune").ExitCode(0)
	out.OutputContains("1.3.0")
	out.OutputContains("1.4.0")

	r.Run("release", "list").ExitCode(0).OutputContains("1.5.0")
}

// A build the integrity check refuses has already stamped the version and
// written SHA256SUMS. Left behind, they make the tree look built: the list
// covers every file, and minisign signs it without complaint (#619). So a
// refused build puts back what it found, a checksum list it found included.
func TestARefusedBuildLeavesTheTreeAsItFoundIt(t *testing.T) {
	read := func(t *testing.T, path string) []byte {
		t.Helper()
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		return data
	}
	breakTemplate := func(t *testing.T, r *clitest.Runner) {
		t.Helper()
		// Load passes over it; the integrity check after the writes does not.
		require.NoError(t, os.WriteFile(
			filepath.Join(r.Bundle, "templates", "application.yaml.tmpl"),
			[]byte("server:\n  url: {{ .Installation.URL\n"), 0o600))
	}

	t.Run("with no checksum list before", func(t *testing.T) {
		r := clitest.New(t)
		sums := filepath.Join(r.Bundle, "SHA256SUMS")
		if err := os.Remove(sums); err != nil && !os.IsNotExist(err) {
			t.Fatal(err)
		}
		manifest := read(t, filepath.Join(r.Bundle, "manifest.yaml"))
		version := read(t, filepath.Join(r.Bundle, "VERSION"))
		breakTemplate(t, r)

		r.Run("release", "build", r.Bundle, "--version", "9.9.9").Failed().
			OutputContains("does not parse")

		assert.NoFileExists(t, sums, "a refused build left a checksum list")
		assert.Equal(t, string(manifest), string(read(t, filepath.Join(r.Bundle, "manifest.yaml"))),
			"a refused build left the version it stamped")
		assert.Equal(t, string(version), string(read(t, filepath.Join(r.Bundle, "VERSION"))))
	})

	t.Run("with a checksum list before", func(t *testing.T) {
		r := clitest.New(t)
		r.Run("release", "build", r.Bundle).ExitCode(0)
		sums := filepath.Join(r.Bundle, "SHA256SUMS")
		before := read(t, sums)
		breakTemplate(t, r)

		r.Run("release", "build", r.Bundle).Failed().OutputContains("does not parse")

		assert.Equal(t, string(before), string(read(t, sums)),
			"a refused build left a checksum list over the refused tree")
	})
}
