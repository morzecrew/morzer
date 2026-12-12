package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// Attestation emission.
//
// The statement is written as two files beside each other: the document, and a
// detached minisign signature over it.
//
//	<var>/attestations/<operation-id>.json
//	<var>/attestations/<operation-id>.json.minisig
//
// Detached rather than an envelope with the signature inside, because that is
// what makes `minisign -Vm <file> -P <key>` work on the document unmodified --
// the command this project already teaches an operator to run against a
// release. An embedded signature would need the verifier to know how to strip
// it back out before checking, which is a bespoke step for the same gesture.
//
// **A failed emission never fails the operation.** RFC 0009 made a failed
// backup push fail the backup, because reporting success for data that is only
// on the doomed machine is exactly what it existed to prevent. This inverts
// that deliberately: a backup that did not leave is a data-loss risk that has
// already materialised, while an attestation that was not written is a gap in a
// record whose subject -- the deployment -- is fine. Failing an `update`
// because a record could not be filed would be the notification anti-pattern
// RFC 0015 spent a section avoiding.

// emitAttestation writes a signed statement for a finished operation.
//
// Errors are reported as warnings on the bus and swallowed, per the asymmetry
// above. The one thing it must never do is claim to have written a statement it
// did not.
func emitAttestation(ctx context.Context, d *Deps, rec domain.OperationRecord, in domain.AttestationInputs) {
	// Resolved before the lock is taken, so no other writer waits on a
	// credential being read.
	targets, err := d.attestationTargets(ctx, in.Installation)
	if err != nil {
		d.warnf("cannot resolve where attestations are pushed: %s", domain.AsError(err).Message)
	}
	// Off the machine last, after whatever was going to be written
	// locally is written: a push before that would copy bytes this
	// machine does not have, and a record that dies with the disk is
	// the gap RFC 0025 §1 is about.
	if fileAttestation(ctx, d, rec, in, func(path string) {
		pushStatementTo(ctx, d, in.Installation, targets, path)
	}) {
		// After the push, so the statement just filed counts as having
		// left the machine when it did (RFC 0049 decision 5).
		pruneStatements(ctx, d, in.Installation)
	}
}

// fileAttestation writes and signs the statement on this machine, then hands
// push where it is, all under the attestations lock, and reports whether it
// did: false when there is nothing on disk, or when the lock could not be had
// to push it under.
//
// The push is the caller's because `installation remove` resolves its targets
// before it deletes the secret state their credentials are read from, and
// pushes with those (RFC 0034 §5.4).
func fileAttestation(
	ctx context.Context, d *Deps, rec domain.OperationRecord, in domain.AttestationInputs, push func(path string),
) bool {
	// A record with no id is an operation that never ran: the deployment
	// lock was held by somebody else, or the unfinished-operation gate
	// refused it before the engine started. There is nothing to attest.
	//
	// Every caller emits *before* returning its error, deliberately, so
	// that a failure is attested as well as a success -- and that is the
	// path that reaches here with a zero record. Without this guard a
	// refusal filed a statement naming no operation, no kind and no
	// outcome, at the path `<attestations>/.json`, overwritten by the next
	// one; `attest verify` then read it back as a statement, because it is
	// one. A guard must not journal its own refusals.
	if rec.ID == "" {
		return false
	}

	// No early return on a missing bus. Writing the record is the job;
	// warning about a failure to write it is a courtesy, and making the
	// first conditional on the second would mean a build wired without a
	// bus silently filed nothing.
	if key := d.signingKeyForDocument(ctx, in.Installation, "attesting"); key != "" {
		in.Installation.Signing.PublicKey = key
	}
	// The ML-DSA key that signs, or none: `signing_keys` names the keys
	// that sign, never one that does not.
	pq := d.pqKeyForDocument(ctx, in.Installation, "attesting", false)
	in.Installation.Signing.PQKey = pq

	stmt := domain.Attest(rec, in)

	body, err := json.MarshalIndent(stmt, "", "  ")
	if err != nil {
		d.warnf("cannot serialise the attestation for %s: %s", rec.ID, err)
		return false
	}
	body = append(body, '\n')

	dir := d.Paths.AttestationsDir()
	if err := atomicfs.MkdirAll(dir, 0o755); err != nil {
		d.warnf("cannot create %s: %s", dir, domain.AsError(err).Message)
		return false
	}

	path := filepath.Join(dir, rec.ID+".json")

	// Held until the signature is written too, so neither the prune nor
	// `attest push` sees the statement without the signature it will have
	// (RFC 0049). Unheld, the statement is written anyway: the record
	// matters more than the race.
	//
	// And held through the push, so a remote prune reads the target and
	// sends each delete request wholly before or after it: one that took
	// the lock between the filing and the push could remove the keys
	// pushed, leaving a signature without its statement (#727).
	release, err := d.lockAttestations(ctx, rec.ID)
	if err != nil {
		d.warnf("writing the attestation for %s without its lock: %s", rec.ID, domain.AsError(err).Message)
		if !writeStatement(ctx, d, rec, in, path, body, pq) {
			return false
		}
		// Never pushed without the lock. Filed again under it, so a
		// prune that stamped the file written above drops the statement,
		// and pushed then; or left on this machine.
		if release, err = d.lockAttestations(ctx, rec.ID); err != nil {
			d.warnf("the attestation for %s is on this machine and was not pushed, as the attestation "+
				"lock is still held: %s. Run `morzer attest push` once it is free",
				rec.ID, domain.AsError(err).Message)
			return false
		}
	}
	defer release()
	if !writeStatement(ctx, d, rec, in, path, body, pq) {
		return false
	}
	push(path)
	return true
}

// writeStatement writes the statement and its signatures beside it, and
// reports whether the statement is on disk.
func writeStatement(
	ctx context.Context, d *Deps, rec domain.OperationRecord, in domain.AttestationInputs,
	path string, body []byte, pq string,
) bool {
	// 0644: an audit record with no secret in it by construction, and one
	// an auditor cannot read is one they will not read.
	if err := atomicfs.WriteFile(path, body, 0o644); err != nil {
		d.warnf("cannot write the attestation to %s: %s", path, domain.AsError(err).Message)
		return false
	}

	// Signed if this machine can, and pushed either way.
	//
	// **Either way** is the deliberate part, and it is why this is a
	// sequence rather than a chain of early returns -- which is what it was,
	// and which meant an unsigned statement never left the machine. A
	// build with no signer, or a machine that has never minted a key,
	// produces exactly the record that most needs to survive its disk, and
	// keeping it local because it lacked a signature would withhold
	// evidence from the installations with the least of it.
	signSetBeside(ctx, d, path, body, pq)
	sign(ctx, d, rec, in, path, body)
	return true
}

// signSetBeside writes the statement's signature set, before its `.minisig`,
// so a statement whose minisign signature is there has its set already (RFC
// 0078 decision 68's order). With no set to write, the one beside the
// statement is removed: a resume files over the interrupted run's statement,
// and a set left there would sign other bytes.
func signSetBeside(ctx context.Context, d *Deps, path string, body []byte, pq string) {
	setPath := path + ports.SignaturesExt
	var set []byte
	if pq != "" {
		set = d.signatureSet(ctx, body, domain.PurposeAttestation, filepath.Base(setPath))
	}
	if set != nil {
		err := atomicfs.WriteFile(setPath, set, 0o644)
		if err == nil {
			return
		}
		d.warnf("cannot write the attestation's signature set for %s: %s",
			filepath.Base(path), domain.AsError(err).Message)
	}
	if err := os.Remove(setPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		d.warnf("cannot remove the earlier signature set beside %s: %v", path, err)
	}
}

// signingKeyForDocument resolves the key that will actually sign, so a document
// about to be built can name the key that signed it.
//
// Two failures this closes, and both were found in the attestation path before
// a second consumer existed. A machine that reached schema 6 by migration has
// no key and no operation had ever minted one, so it would have emitted
// unsigned documents forever -- RFC 0028 §5.6 says the minting step runs for
// `init` *and* for any operation that needs to sign, and only the first half
// was wired. And when the key on disk disagreed with the key in state, the
// document named state's key while the .minisig came from the other: a document
// attributable to nobody, which is precisely the case `doctor` exists to
// report.
//
// Returns empty when this machine cannot sign, which is a state and not a
// fault: the caller publishes the document unsigned rather than withholding it,
// because the installations with the least evidence are the ones that would be
// silenced.
//
// The verb names what the caller is doing, so the warning reads as a sentence
// on whichever command produced it.
func (d *Deps) signingKeyForDocument(
	ctx context.Context, inst domain.Installation, verb string,
) string {
	if d.Signer == nil {
		return ""
	}

	key, err := d.Signer.EnsureKey(ctx)
	switch {
	case err != nil:
		d.warnf("cannot resolve this machine's signing key: %s",
			domain.AsError(err).Message)
		return ""
	case inst.Signing.HasKey() && inst.Signing.PublicKey != key.Line:
		// State is not silently overwritten here -- that is
		// `init --repair`'s job, and doctor names it. What is refused is
		// emitting a document that lies about which key signed it.
		d.warnf("the signing key on disk is not the one installation state records; "+
			"%s under the key that signs (%s)", verb, key.KeyID)
	}
	return key.Line
}

// pqKeyForDocument is signingKeyForDocument for the machine's ML-DSA key: the
// key on disk, which signs the set and which a document names, warned of when
// the record names another (RFC 0078 decision 58's record is what readers
// trust). Empty when this machine signs with minisign alone, a state and not a
// fault: `doctor` names the rotation that gives it a key. A plan reads it
// silently, as fleetSigningKey reads the minisign key.
func (d *Deps) pqKeyForDocument(ctx context.Context, inst domain.Installation, verb string, planning bool) string {
	if d.SuiteSigner == nil {
		return ""
	}
	keys, err := d.SuiteSigner.PublicKeys(ctx)
	switch {
	case errors.Is(err, domain.ErrNoSigningKey):
		return ""
	case err != nil:
		if !planning {
			d.warnf("cannot resolve this machine's ML-DSA key, so %s signs with minisign alone: %s",
				verb, domain.AsError(err).Message)
		}
		return ""
	case len(keys) == 0:
		return ""
	}
	key := keys[0].String()
	if !planning && inst.Signing.PQKey != "" && inst.Signing.PQKey != key {
		d.warnf("the ML-DSA key on disk is not the one installation state records; "+
			"%s under the key that signs (%s)", verb, keys[0].ID())
	}
	return key
}

// signatureSet signs body for purpose with the machine's ML-DSA key and
// returns the `.sigs` file called name, or nil when it cannot: silently for a
// machine with no ML-DSA key, which `doctor` names, and said otherwise. A
// document goes out with minisign's signature alone rather than not at all, as
// one goes out unsigned when minisign cannot sign it.
func (d *Deps) signatureSet(ctx context.Context, body []byte, purpose domain.SignaturePurpose, name string) []byte {
	if d.SuiteSigner == nil {
		return nil
	}
	entries, err := d.SuiteSigner.SignSet(ctx, body, purpose)
	if errors.Is(err, domain.ErrNoSigningKey) {
		return nil
	}
	if err == nil {
		var set []byte
		if set, err = domain.FormatSignatureFile(name, purpose, entries); err == nil {
			return set
		}
	}
	d.warnf("%s goes without its post-quantum signature: %s", name, domain.AsError(err).Message)
	return nil
}

// sign writes the detached signature beside a statement, or says why it could
// not. Never fails the emission; the statement is already on disk.
//
// A resume files its statement under the interrupted run's id, over that run's
// signed pair, so a signature not written here would leave the old one beside
// a document it does not sign. It is removed instead.
func sign(
	ctx context.Context, d *Deps, rec domain.OperationRecord,
	in domain.AttestationInputs, path string, body []byte,
) {
	signed := false
	defer func() {
		if !signed {
			if err := os.Remove(path + minisigExt); err != nil && !errors.Is(err, fs.ErrNotExist) {
				d.warnf("cannot remove the earlier signature beside %s: %v", path, err)
			}
		}
	}()

	if d.Signer == nil {
		// An unsigned statement is still a record, and this build signs
		// nothing. Said out loud rather than left for a reader to infer
		// from a missing file.
		d.warnf("wrote %s unsigned: this build has no signer", path)
		return
	}

	sig, err := d.Signer.Sign(ctx, body, fmt.Sprintf(
		"morzer %s %s %s", in.Installation.Product, rec.Type, rec.ID))
	if err != nil {
		// The commonest cause is a machine that has never minted a key,
		// which is not a fault -- so the statement stays, unsigned, and
		// the operator is told which of the two it is.
		d.warnf("wrote %s unsigned: %s", path, domain.AsError(err).Message)
		return
	}

	if err := atomicfs.WriteFile(path+minisigExt, sig.Encoded, 0o644); err != nil {
		d.warnf("cannot write the attestation signature for %s: %s",
			rec.ID, domain.AsError(err).Message)
		return
	}
	signed = true
}

// attestationLockWait bounds the wait for the attestation lock. Long enough for
// another operation's statement to be written, signed and pushed. A push of a
// long backlog to a slow target can hold it longer; then the statement is
// written without it, which that push cannot see, since it chose what to send
// before it took the lock, and is pushed only once it is filed again under it
// (#727). A variable for tests.
var attestationLockWait = 30 * time.Second

// lockAttestations takes the lock every writer of the attestation directory
// holds: filing a statement with its signature, the prune, and `attest push`.
// A build with no locker has nothing to take.
func (d *Deps) lockAttestations(ctx context.Context, opID string) (func(), error) {
	if d.Locker == nil {
		return func() {}, nil
	}
	// Bounds the wait only: the lock is held until release.
	wait, cancel := context.WithTimeout(ctx, attestationLockWait)
	defer cancel()
	release, err := d.Locker.Acquire(wait, "attestations", ports.LockOptions{
		Wait: true,
		Owner: ports.LockOwner{
			PID: os.Getpid(), OperationID: opID, Type: "attestations", StartedAt: domain.NewTime(d.now()),
		},
	})
	if err != nil {
		return nil, err
	}
	return func() {
		if err := release(); err != nil {
			d.warnf("cannot release the attestation lock: %v", err)
		}
	}, nil
}

// warnf publishes a warning without failing anything.
func (d *Deps) warnf(format string, args ...any) {
	if d.Bus == nil {
		return
	}
	d.Bus.Publish(events.Message(events.LevelWarn, format, args...))
}

// attestationInputs assembles what the statement needs that the operation
// record does not carry.
//
// Separated from emitAttestation so the assembly is testable without a
// filesystem, and so the one place that decides what a statement says about
// verification is a single function rather than each caller's idea of it.
// from is the version this operation moved *away* from, and is zero for an
// operation that moved nothing. `apply` converges an installation onto the
// release already recorded as current, so it passes zero: writing
// from_version == to_version there would describe an update that did not
// happen.
func attestationInputs(
	inst domain.Installation,
	rel domain.Release,
	record domain.ReleaseRecord,
	from domain.Version,
	rendered []byte,
) domain.AttestationInputs {
	in := domain.AttestationInputs{
		Installation:   inst,
		RenderedConfig: rendered,
		SubjectName:    inst.Product,
	}

	if rel.Name() != "" {
		in.SubjectName = rel.String()
		in.Release = domain.AttestedRelease{
			ToVersion:     rel.Version().String(),
			ContentDigest: rel.Digest,
		}
		in.Images = attestedImages(rel)
	}
	if !from.IsZero() {
		in.Release.FromVersion = from.String()
	}
	// The scheme the *installed* release came from -- oci, https, file --
	// without the rest of the ref, which can name a private registry and a
	// path inside it.
	in.Release.SourceScheme = schemeOf(record.SourceRef)

	// What the manager checked before it acted, which is the part an
	// auditor is actually asking about -- and the part where it is easiest
	// to write a field that reads as a check and is not one.
	//
	// SignatureVerified is **left unset** here, which the document renders
	// as an absent field rather than a false one. Only `update` verifies a
	// signature itself, and it fills the field in from what its own
	// verify-bundle step saw.
	//
	// The tempting shortcut is `SignatureVerified: policy.RequireSignature`,
	// on the reasoning that an operation which completed under that policy
	// must have verified a signature. The reasoning is even sound. It is
	// still the document asserting a check from a *setting* rather than
	// reporting one that happened, which is RFC 0013's defect -- `release
	// verify` printing "bundle is valid" for a bundle that could not render
	// -- reproduced in an artifact that travels to an auditor.
	//
	// And `apply` genuinely cannot establish it: signatures are checked when
	// a release is *staged*, and apply runs against one already on disk. So
	// the honest output for this operation is silence on the question, which
	// is what the absent field means -- with the check the staging operation
	// recorded reported beside it, as that operation's, never this one's.
	// DigestMatched is left unset for the same reason SignatureVerified is,
	// and it was the same mistake: `rel.Digest != ""` says the release
	// *has* a digest, not that anything compared against it. The comparison
	// happens when a bundle is fetched and staged, and this operation
	// fetched nothing.
	in.Verification = domain.AttestedVerification{
		SignatureRequired: inst.Policy.RequireSignature,
		DigestPinned:      rel.Digest != "",
	}
	// Only when the record describes the release being attested: `update`
	// passes the record of the release it moved away from.
	if rel.Digest != "" && record.Digest == rel.Digest {
		in.Verification.SignatureVerifiedWhenStaged = record.SignatureVerified
	}
	return in
}

// attestedImages records what the release said should run, by repository and
// digest.
//
// From the manifest rather than from the runtime, deliberately: the statement
// says what the manager *deployed*, and asking the daemon what is running would
// make the document agree with reality by construction -- which is precisely
// the comparison `--against-live` exists to perform. A statement that recorded
// the running state could never disagree with it, and RFC 0025 decision 8 makes
// the design conditional on that disagreement being possible.
func attestedImages(rel domain.Release) []domain.AttestedImage {
	names := slices.Sorted(maps.Keys(rel.Manifest.Images))

	out := make([]domain.AttestedImage, 0, len(names))
	for _, name := range names {
		spec := rel.Manifest.Images[name]
		digest, _ := spec.Digest()
		out = append(out, domain.AttestedImage{
			Ref:    domain.RepositoryOf(spec.Ref),
			Digest: digest,
			Origin: string(spec.Source()),
		})
	}
	return out
}

// schemeOf pulls the scheme out of a source ref -- "oci", "https", "file" --
// without the rest, which can name a private registry and a path.
func schemeOf(ref string) string {
	if i := strings.Index(ref, "://"); i > 0 {
		return ref[:i]
	}
	return ""
}
