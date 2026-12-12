package suite

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// `attest verify`, and the case RFC 0025 decision 8 makes the design
// conditional on.
//
// The decision is unusually blunt: `--against-live` must have a fault-injection
// case that makes it fail before P3 can be called complete, and if none can be
// constructed the RFC closes as rejected. A verifier that can only pass proves
// nothing, and the RFC's own §2 calls that the theatre it is most at risk of.
//
// So the test below is not a nicety. It is the condition on which this feature
// exists, written as an assertion.

func verifyHarness(t *testing.T) *harness {
	t.Helper()
	return verifyHarnessFor(t, "demo")
}

func verifyHarnessFor(t *testing.T, product string) *harness {
	t.Helper()
	return verifying(newHarnessFor(t, product))
}

// verifying gives h a real signer and checker, the checker of both suites as
// the binary wires it, and a runtime reporting the images its release pins.
func verifying(h *harness) *harness {
	h.t.Helper()
	h.Deps.Signer = signer.New(h.Paths.SigningKeyFile(), h.Paths.Product)
	h.Deps.SuiteSigner = signmldsa.New(h.Paths.SigningKeyPQFile(), domain.SuiteMLDSA65)
	h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())

	// What the services run, as the real adapter would report after an
	// apply: the references the manifest pins. Without this the fake
	// reports no image at all, and every comparison reads as "nothing is
	// running" rather than as agreement.
	for name, spec := range h.Release.Manifest.Images {
		h.Runtime.Images[name] = spec.Ref
	}
	return h
}

// attested runs one apply so there is a statement to verify.
func attested(t *testing.T, h *harness) domain.Installation {
	t.Helper()
	inst := signingInstallation(t, h)
	applyOnce(t, h)
	return inst
}

// signingInstallation installs and gives the machine an identity to sign with.
//
// Separate from the apply because `h.install()` writes a whole installation:
// anything a test configured before it -- targets, above all -- is gone.
// Tests that need both call this first and apply afterwards.
func signingInstallation(t *testing.T, h *harness) domain.Installation {
	t.Helper()
	inst := h.install()
	key, err := h.Deps.Signer.EnsureKey(context.Background())
	require.NoError(t, err)
	inst.Signing.PublicKey = key.Line
	inst.AttestationSalt = "0123456789abcdef0123456789abcdef"
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	return inst
}

// applyOnce runs one apply, which files one statement.
func applyOnce(t *testing.T, h *harness) {
	t.Helper()
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
}

// statementsOnDisk lists the statements this installation has filed.
func statementsOnDisk(t *testing.T, h *harness) []string {
	t.Helper()
	entries, err := os.ReadDir(h.Paths.AttestationsDir())
	require.NoError(t, err)

	var out []string
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".json" {
			out = append(out, filepath.Join(h.Paths.AttestationsDir(), e.Name()))
		}
	}
	return out
}

func TestVerifyAcceptsWhatThisMachineSigned(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)

	require.NotEmpty(t, report.Statements)
	for _, s := range report.Statements {
		assert.Equal(t, domain.SignedByCurrentKey, s.Signature.Outcome, s.File)
	}
	assert.Empty(t, report.Chain)
	assert.Zero(t, report.Problems())
}

// An edited statement is unverifiable. Without this the test above passes for a
// verifier that checks nothing.
func TestVerifyRefusesAnEditedStatement(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	files, err := os.ReadDir(h.Paths.AttestationsDir())
	require.NoError(t, err)
	var doc string
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".json" {
			doc = filepath.Join(h.Paths.AttestationsDir(), f.Name())
		}
	}
	require.NotEmpty(t, doc)

	body, err := os.ReadFile(doc)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(doc, append(body, ' '), 0o644))

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Equal(t, domain.Unverifiable, report.Statements[0].Signature.Outcome)
	assert.Positive(t, report.Problems())
}

// A signature from a key this installation has retired is its own outcome.
//
// RFC 0028 decision 10 written as a test: a verifier that reported this
// identically to a current-key signature would pass every other test in this
// file, and would also accept whatever a stolen key signs after a rotation --
// which is the one case rotation exists for.
func TestASignatureFromARetiredKeyIsItsOwnOutcome(t *testing.T) {
	h := verifyHarness(t)
	inst := attested(t, h)

	// The machine rotates: what signed the statement becomes a predecessor,
	// and a new key takes its place.
	rotated := inst.SucceedSigning(domain.NewTime(time.Now()), domain.RetiredByRotation)
	rotated.Signing.PublicKey = "RWTaKeyThisMachineNowSignsWithButDidNotThen0000000000000"
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), rotated))

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)

	got := report.Statements[0].Signature
	assert.Equal(t, domain.SignedByPredecessor, got.Outcome,
		"a retired key's signature must not report as the current key's")
	assert.Equal(t, inst.Signing.PublicKey, got.Key)
	assert.Equal(t, domain.RetiredByRotation, got.Reason)

	// And it is not a problem: a rotated machine has a normal history.
	assert.Zero(t, report.Problems())
}

// An unsigned statement is distinct from an unverifiable one, because the
// remedies are entirely different.
func TestAnUnsignedStatementIsNotAnUnverifiableOne(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	files, err := os.ReadDir(h.Paths.AttestationsDir())
	require.NoError(t, err)
	for _, f := range files {
		if filepath.Ext(f.Name()) == ".minisig" {
			require.NoError(t, os.Remove(filepath.Join(h.Paths.AttestationsDir(), f.Name())))
		}
	}

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	require.Len(t, report.Statements, 1)
	assert.Equal(t, domain.Unsigned, report.Statements[0].Signature.Outcome)
	assert.Zero(t, report.Problems(), "an unsigned record is a gap, not a finding")
}

// TestAgainstLiveFailsWhenAnImageWasSwappedByHand is decision 8.
//
// The whole RFC is conditional on this test existing and failing for a reason
// nobody planted in the verifier: the deployment is changed *behind* the
// manager, and the check notices.
func TestAgainstLiveFailsWhenAnImageWasSwappedByHand(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	// Clean first: the deployment as the manager left it must verify, or a
	// failure below would prove nothing about the swap.
	clean, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)
	require.True(t, clean.LiveChecked)
	require.Empty(t, clean.Live,
		"the deployment the manager just applied does not match its own statement")

	// Somebody pulls a different image and restarts the container by hand.
	// The manager is not involved and files no statement, which is exactly
	// the situation an audit is trying to detect.
	h.Runtime.SwapImage("app", "registry.example/demo/app@sha256:"+
		"deadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeefdeadbeef")

	report, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)

	require.NotEmpty(t, report.Live,
		"an image swapped by hand did not make --against-live fail; "+
			"RFC 0025 decision 8 closes the design as rejected if this cannot be constructed")
	assert.Equal(t, "image", report.Live[0].Kind)
	assert.Positive(t, report.Problems())
}

// And the other direction: a service the statement attested that is no longer
// running.
func TestAgainstLiveNoticesAnAttestedServiceThatIsGone(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	h.Runtime.RemoveService("app")

	report, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)

	require.NotEmpty(t, report.Live)
	assert.Equal(t, "missing", report.Live[0].Kind)
}

// migrateImage is an image only the one-shot migration service runs.
const migrateImage = "registry.example/demo/migrate@sha256:" +
	"0000000000000000000000000000000000000000000000000000000000000003"

// withMigrationService makes the release migrate by running service, as a
// one-shot, on image. A new image is also declared in the manifest, as a
// release with its own migrations image declares it, so it is attested.
//
// `migrate` stays out of what Up starts, which is how the fake spells a service
// behind a profile.
func withMigrationService(t *testing.T, h *harness, service, image string) {
	t.Helper()
	path := filepath.Join(h.Release.Root, "manifest.yaml")
	raw, err := os.ReadFile(path)
	require.NoError(t, err)

	patched := strings.Replace(string(raw), singleMigrate,
		"  migrate:\n    kind: runtime-service\n    service: "+service+"\n    timeout: 10m\n", 1)
	require.NotEqual(t, string(raw), patched, "the fixture's migrate operation is no longer the one this rewrites")
	if image == migrateImage {
		patched = strings.Replace(patched, "\nconfiguration:\n", "  migrate: "+image+"\n\nconfiguration:\n", 1)
	}
	require.NoError(t, os.WriteFile(path, []byte(patched), 0o644))
	h.Runtime.Images[service] = image

	// Reloaded so the digest install records is the patched bundle's.
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
}

// A one-shot migration service exits by design, so its image is never running
// on a healthy machine (#136). Reported as missing, it failed `--against-live`
// on every installation of a release that migrates with one, which is exactly
// the machine a cron or CI gate would be pointed at.
func TestAgainstLiveExpectsNothingToRunAMigrationImage(t *testing.T) {
	h := verifyHarness(t)
	withMigrationService(t, h, "migrate", migrateImage)
	attested(t, h)

	report, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)
	require.True(t, report.LiveChecked)
	assert.Empty(t, report.Live,
		"an image only a one-shot migration runs was reported, and it is never running")
}

// The excuse is for the image, and only while nothing the deployment starts
// runs it. A migration that runs the application's own image -- the commonest
// way to ship one -- must not hide the application's disappearance.
func TestAgainstLiveStillMissesAServiceThatSharesTheMigrationImage(t *testing.T) {
	h := verifyHarness(t)
	withMigrationService(t, h, "migrate", h.Release.Manifest.Images["app"].Ref)
	attested(t, h)

	h.Runtime.RemoveService("app")

	report, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)
	require.NotEmpty(t, report.Live,
		"the application is gone and its image was excused because a migration also runs it")
	assert.Equal(t, "missing", report.Live[0].Kind)
}

// A migrate step may name a service the deployment also starts, `app` running
// its own migrations, and that service is still expected to be running. Naming
// it a one-shot excused its digest, so the application's disappearance went
// unreported.
func TestAgainstLiveStillMissesAStartedServiceAMigrationAlsoRuns(t *testing.T) {
	h := verifyHarness(t)
	withMigrationService(t, h, "app", h.Release.Manifest.Images["app"].Ref)
	attested(t, h)

	h.Runtime.RemoveService("app")

	report, err := ops.AttestVerify(context.Background(), h.Deps,
		ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)
	require.NotEmpty(t, report.Live,
		"the application is gone and its image was excused because a migrate step names it")
	assert.Equal(t, "missing", report.Live[0].Kind)
}

// An update files a statement that joins the chain.
//
// This is what makes `attest verify`'s chain check mean anything on a real
// machine. Only version-moving operations participate, and `apply` moves
// nothing -- so until `update` attested, the chain check was exercised by unit
// tests over synthetic statements and was inert in production. A check for data
// nothing produces is not a check.
func TestAnUpdateFilesAStatementThatJoinsTheChain(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)

	before := len(statementsOnDisk(t, h))

	// A real second version, retargeted the way every other update test
	// retargets it, so what is installed is a release this machine could
	// really run.
	next := filepath.Join(t.TempDir(), "bundle-1.3.0")
	copyBundle(t, filepath.Join(testBundlePath(t), "..", "bundle-1.3.0"), next)
	retargetManifest(t, next, h.Root)

	_, err := ops.Update(context.Background(), h.Deps, ops.UpdateOptions{Ref: next})
	require.NoError(t, err)

	files := statementsOnDisk(t, h)
	require.Greater(t, len(files), before, "the update filed no statement")

	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)

	// The update's statement carries a from_version, which is what the
	// chain is built out of -- an apply's never does.
	var moved int
	for _, f := range files {
		body, err := os.ReadFile(f)
		require.NoError(t, err)
		var s domain.Statement
		require.NoError(t, json.Unmarshal(body, &s))
		if s.Predicate.Release.FromVersion != "" {
			moved++
		}
	}
	assert.Positive(t, moved, "no statement records the version it moved from, so the chain check has nothing to follow")

	assert.Empty(t, report.Chain, "a straightforward update broke its own chain")
	assert.Zero(t, report.Problems())
}

// A statement's signature is read to 64 KiB and no further: past that the
// statement is reported unreadable, naming the file and the bound, rather than
// read whole or cut off and checked (RFC 0078 row 20). `--path` points this at
// any directory somebody hands an auditor.
//
// The statement itself was read, so it still holds its place in the chain:
// unsigned statements filed before and after it move to and from the version
// it left, and dropping it would report a break nobody made.
func TestASignaturePastTheBoundMakesTheStatementUnreadable(t *testing.T) {
	const bound = 64 << 10
	for name, tc := range map[string]struct {
		size       int
		unreadable bool
	}{
		"one byte past the bound": {bound + 1, true},
		"at the bound":            {bound, false},
	} {
		t.Run(name, func(t *testing.T) {
			h := verifyHarness(t)
			attested(t, h)
			files := statementsOnDisk(t, h)
			require.Len(t, files, 1)
			sig := files[0] + ".minisig"
			padSignature(t, sig, tc.size)

			body, err := os.ReadFile(files[0])
			require.NoError(t, err)
			var middle domain.Statement
			require.NoError(t, json.Unmarshal(body, &middle))
			left := middle.Predicate.Release.ToVersion
			require.NotEmpty(t, left)
			file := func(name string, at time.Duration, from, to string) {
				s := middle
				s.Predicate.Operation.ID = name
				s.Predicate.Operation.Started = domain.NewTime(middle.Predicate.Operation.Started.Add(at))
				s.Predicate.Release.FromVersion, s.Predicate.Release.ToVersion = from, to
				data, err := json.Marshal(s)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(h.Paths.AttestationsDir(), name+".json"), data, 0o644))
			}
			file("op_before", -time.Hour, "0.0.1", "0.0.2")
			file("op_after", time.Hour, left, "9.9.9")

			report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
			require.NoError(t, err)
			require.Len(t, report.Statements, 3)
			assert.Empty(t, report.Chain, "the statement was read, so it still joins the chain")
			var got ops.StatementReport
			for _, s := range report.Statements {
				if s.File == files[0] {
					got = s
				}
			}
			if !tc.unreadable {
				// The padding verifies, so the refusal is the bound's.
				assert.Equal(t, domain.SignedByCurrentKey, got.Signature.Outcome)
				assert.Empty(t, got.Unreadable)
				assert.Zero(t, report.Problems())
				return
			}
			assert.Contains(t, got.Unreadable, sig)
			assert.Contains(t, got.Unreadable, "past the 65536")
			assert.Empty(t, got.Signature.Outcome, "a signature not read is not checked")
			assert.Equal(t, 1, report.Problems())
		})
	}
}

// A signature that is there and cannot be read is unreadable, never unsigned
// and never read past the bound: a link to nothing, and a file whose size the
// stat understates -- procfs reports none for megabytes -- which a bound
// resting on the stat alone reads whole.
func TestASignatureThatCannotBeReadIsNeitherUnsignedNorReadWhole(t *testing.T) {
	for name, tc := range map[string]struct {
		plant func(t *testing.T, path string)
		want  string
	}{
		"a link to nothing": {func(t *testing.T, path string) {
			require.NoError(t, os.Symlink(filepath.Join(t.TempDir(), "gone"), path))
		}, "a link to nothing"},
		"a file larger than its size says": {func(t *testing.T, path string) {
			if f, err := os.Open("/proc/kallsyms"); err != nil {
				t.Skip("no /proc/kallsyms to stand in for a file larger than its size says")
			} else {
				_ = f.Close()
			}
			require.NoError(t, os.Symlink("/proc/kallsyms", path))
		}, "past the 65536"},
		"a file this user may not read": {func(t *testing.T, path string) {
			if os.Geteuid() == 0 {
				t.Skip("root reads a file whatever its mode")
			}
			require.NoError(t, os.WriteFile(path, []byte("x"), 0o000))
		}, "permission denied"},
	} {
		t.Run(name, func(t *testing.T) {
			h := verifyHarness(t)
			attested(t, h)
			files := statementsOnDisk(t, h)
			require.Len(t, files, 1)
			sig := files[0] + ".minisig"
			require.NoError(t, os.Remove(sig))
			tc.plant(t, sig)

			report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
			require.NoError(t, err)
			require.Len(t, report.Statements, 1)
			got := report.Statements[0]
			assert.Contains(t, got.Unreadable, sig)
			assert.Contains(t, got.Unreadable, tc.want)
			assert.Empty(t, got.Signature.Outcome)
			assert.Equal(t, 1, report.Problems())
		})
	}
}

// A statement, its set and a fleet row are written as compact JSON, with no
// indentation (#726): signatures cover the bytes written, so nothing re-encodes
// them, and the readers parse them as they did indented ones.
func TestSignedObjectsAreCompactJSON(t *testing.T) {
	h := verifyHarness(t)
	attested(t, h)
	report, err := ops.AttestVerify(context.Background(), h.Deps, ops.VerifyOptions{})
	require.NoError(t, err)
	assert.Zero(t, report.Problems())

	paths := statementsOnDisk(t, h)
	require.NotEmpty(t, paths)
	for _, p := range paths {
		for _, file := range []string{p, p + ".sigs"} {
			body, err := os.ReadFile(file)
			if errors.Is(err, fs.ErrNotExist) && file != p {
				continue
			}
			require.NoError(t, err)
			assert.NotContains(t, string(body), "\n ", "%s is indented", filepath.Base(file))
			assert.True(t, strings.HasSuffix(string(body), "}\n"), "%s does not end in one newline", filepath.Base(file))
		}
	}
}
