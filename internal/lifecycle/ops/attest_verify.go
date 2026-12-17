package ops

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// `morzer attest verify` — reading the record back.
//
// Three questions, answered separately because they fail for different reasons
// and an operator acts on them differently:
//
//   - **Signature.** Did a key this installation knows about produce these
//     bytes, and was it the current one or a retired one?
//   - **Chain.** Do the version-moving statements join up, or did something
//     install a release without filing a record?
//   - **Live** (`--against-live`). Does the deployment running right now match
//     the newest successful statement?
//
// The third is the one RFC 0025 decision 8 makes the design conditional on. A
// verifier that can only pass is a verifier that proves nothing, so `--against-live`
// exists to be able to fail for a reason nobody planted -- and the acceptance
// suite injects exactly that.

// VerifyOptions is what `attest verify` needs.
type VerifyOptions struct {
	Options

	// Path is a statement file or a directory of them. Empty means the
	// installation's own attestation directory.
	Path string

	// AgainstLive compares the newest successful statement with the
	// deployment that is running.
	AgainstLive bool
}

// StatementReport is one statement's verdict.
type StatementReport struct {
	File      string `json:"file"`
	Operation string `json:"operation,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Outcome   string `json:"outcome,omitempty"`

	Signature domain.SignatureResult `json:"signature"`

	// Signatures is what was found for each signature suite (RFC 0078
	// §5.4): minisign as Signature says, then what the post-quantum set
	// beside the statement established.
	Signatures []domain.SuiteCoverage `json:"signatures,omitempty"`

	// SetRefused is why the post-quantum set beside the statement refuses
	// it (RFC 0078 decision 24), empty when it does not. A problem whatever
	// the minisign signature established: accepting the statement on
	// minisign alone would be the weaker retry RFC 0076 decision 3 forbids.
	SetRefused string `json:"signature_set_refused,omitempty"`

	// Unreadable marks a file that is not a statement at all, kept in the
	// report rather than skipped: a directory of audit records containing
	// something unparseable is itself a finding.
	Unreadable string `json:"unreadable,omitempty"`
}

// VerifyReport is what the command prints.
type VerifyReport struct {
	Statements []StatementReport     `json:"statements"`
	Chain      []domain.ChainBreak   `json:"chain_breaks,omitempty"`
	Live       []domain.LiveMismatch `json:"live_mismatches,omitempty"`

	// LiveChecked distinguishes "compared and found nothing" from "did not
	// compare", which an empty mismatch list cannot.
	LiveChecked bool `json:"live_checked"`

	// LiveAgainst names the statement the live comparison used.
	LiveAgainst string `json:"live_against,omitempty"`
}

// Problems reports whether anything in the report needs a human.
//
// A predecessor signature is **not** a problem: it is a machine that was
// rebuilt or rotated, which is a normal history and the whole reason that
// outcome is distinct rather than folded into failure. What is a problem is a
// signature no key accounts for, a broken chain, or a live mismatch.
func (r VerifyReport) Problems() int {
	n := len(r.Chain) + len(r.Live)
	for _, s := range r.Statements {
		if s.Unreadable != "" || s.SetRefused != "" || s.Signature.Outcome == domain.Unverifiable {
			n++
		}
	}
	return n
}

// AttestVerify checks the statements on this machine, or at a path.
func AttestVerify(ctx context.Context, d *Deps, opts VerifyOptions) (VerifyReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return VerifyReport{}, err
	}

	path := opts.Path
	if path == "" {
		path = d.Paths.AttestationsDir()
	}

	files, err := statementFiles(path)
	if err != nil {
		return VerifyReport{}, err
	}
	trusted, err := inst.Signing.SetKeys()
	if err != nil {
		return VerifyReport{}, err
	}
	if len(files) == 0 {
		return VerifyReport{}, domain.InstallationError(domain.ErrNotFound, "no attestations at %s", path).
			WithHint("statements are written after each operation; " +
				"an installation that has not run one since upgrading has none")
	}

	report := VerifyReport{}
	parsed := make([]domain.Statement, 0, len(files))

	for _, file := range files {
		item := StatementReport{File: file}

		// Bounded as every object read off a target is (RFC 0078 row
		// 20): --path reads whatever directory an auditor was handed.
		body, err := readBoundedFile(file, ports.MaxObjectBytes)
		if err != nil {
			item.Unreadable = domain.AsError(err).Message
			report.Statements = append(report.Statements, item)
			continue
		}

		var stmt domain.Statement
		if err := json.Unmarshal(body, &stmt); err != nil {
			item.Unreadable = "not a JSON statement: " + err.Error()
			report.Statements = append(report.Statements, item)
			continue
		}
		if !domain.ReadablePredicateType(stmt.PredicateType) {
			// Refused by name rather than verified anyway. A
			// document of another predicate type may be a perfectly
			// good attestation of something else, and reporting on
			// it as though it described this deployment is the
			// confusion the predicate type exists to prevent.
			item.Unreadable = fmt.Sprintf("predicate type %q is not %s, %s, %s, %s or %s",
				stmt.PredicateType, domain.PredicateTypeV5, domain.PredicateTypeV4, domain.PredicateTypeV3,
				domain.PredicateTypeV2, domain.PredicateTypeV1)
			report.Statements = append(report.Statements, item)
			continue
		}

		item.Operation = stmt.Predicate.Operation.ID
		item.Kind = stmt.Predicate.Operation.Kind
		item.Outcome = stmt.Predicate.Operation.Outcome

		signature, hasSig, err := readSignature(file)
		if err != nil {
			// Still parsed, so it still joins the chain: what could not
			// be read is the signature, not the statement.
			item.Unreadable = domain.AsError(err).Message
		} else {
			item.Signature = domain.VerifySignature(inst.Signing, hasSig, func(key string) bool {
				return d.Checker != nil && d.Checker.Check(body, signature, key)
			})
		}
		// Beside an unreadable signature too, whose zero result reads as
		// minisign unverified.
		item.Signatures, item.SetRefused = d.judgeSignatureSet(
			file, body, domain.PurposeAttestation, item.Signature.Coverage(), trusted)

		parsed = append(parsed, stmt)
		report.Statements = append(report.Statements, item)
	}

	report.Chain = domain.VerifyChain(parsed)

	if opts.AgainstLive {
		newest, ok := newestSucceeded(parsed)
		if !ok {
			return report, domain.InstallationError(domain.ErrNotFound,
				"no successful statement to compare the deployment against").
				WithHint("--against-live needs one operation that succeeded; " +
					"every statement here records a failure")
		}
		rel, err := d.currentReleaseFor(ctx)
		if err != nil {
			return report, err
		}
		live, err := d.liveImages(ctx, inst, rel)
		if err != nil {
			return report, err
		}
		onDemand, err := d.onDemandDigests(ctx, inst, rel)
		if err != nil {
			return report, err
		}
		report.LiveChecked = true
		report.LiveAgainst = newest.Predicate.Operation.ID
		report.Live = domain.CompareToLive(newest, live, onDemand)

		// Two comparisons, one list. They answer the same question about
		// different halves of a deployment -- what is running, and what
		// it was configured with -- and an operator who has to ask for
		// the second one separately is an operator who will not.
		report.Live = append(report.Live,
			domain.CompareConfigToLive(newest, inst.AttestationSalt, configOnDisk(d, rel))...)
	}

	return report, nil
}

// statementFiles lists the statements at a path, which may be one file.
func statementFiles(path string) ([]string, error) {
	info, err := os.Stat(path)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, domain.InstallationError(domain.ErrNotFound, "%s does not exist", path)
		}
		return nil, domain.Internal(err, "cannot read %s", path)
	}
	if !info.IsDir() {
		return []string{path}, nil
	}

	// The same listing `attest push` walks. Two functions reading one
	// directory for one kind of file is two chances to disagree about what
	// counts as a statement -- and the count `doctor` reports would then be
	// about a different set from the one `verify` checked.
	return localStatements(path)
}

// readSignature reads the detached signature beside a statement, bounded as
// `support inspect` bounds its own (RFC 0078 row 20): `--path` reads whatever
// directory an auditor was handed. None is a statement filed unsigned; one that
// is there and cannot be read is an error, never "unsigned" -- a link to
// nothing included, which the stat reports as not there.
func readSignature(file string) ([]byte, bool, error) {
	path := file + minisigExt
	body, err := readBoundedFile(path, maxInspectSignature)
	if errors.Is(err, fs.ErrNotExist) {
		if _, lerr := os.Lstat(path); lerr == nil {
			return nil, false, domain.Usage("%s is a link to nothing", path)
		}
		return nil, false, nil
	}
	return body, err == nil, err
}

// judgeSignatureSet reads the post-quantum set beside file, bounded, and judges
// it over body against trusted (RFC 0078 decisions 24 and 28). The coverage is
// minisign's as its reader found it, then the set's suites; refused is why the
// set refuses what it is beside, and empty when it does not. Absent, it
// changes nothing. Present, it is refused when it cannot be read, a link to
// nothing included, when it is malformed, or when it carries signatures of a
// suite trusted holds a key of and none verifies against one.
func (d *Deps) judgeSignatureSet(
	file string, body []byte, purpose domain.SignaturePurpose,
	minisign domain.Coverage, trusted []domain.PublicKey,
) (coverage []domain.SuiteCoverage, refused string) {
	coverage = []domain.SuiteCoverage{{Suite: domain.SuiteMinisign, Result: minisign}}
	path := file + ports.SignaturesExt
	name := filepath.Base(path)

	var entries []domain.SignatureEntry
	raw, err := readBoundedFile(path, domain.MaxSignatureFileSize)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, lerr := os.Lstat(path); lerr == nil {
			return coverage, path + " is a link to nothing"
		}
	case err != nil:
		return coverage, domain.AsError(err).Message
	default:
		if entries, err = domain.ParseSignatureFile(name, raw, purpose); err != nil {
			return coverage, domain.AsError(err).Message
		}
	}

	var results []domain.KeyResult
	if checker, ok := d.Checker.(ports.SetChecker); ok {
		results = checker.CheckSet(body, purpose, entries, trusted)
	}
	judged, err := domain.JudgeSignatureSet(name, purpose, entries, trusted, results, false)
	if err != nil {
		return coverage, domain.AsError(err).Message
	}
	return append(coverage, judged...), ""
}

// liveImages asks the runtime what each service is actually running.
//
// Reported by repository and digest so it lines up with what the statement
// recorded. A service whose image carries no digest contributes an empty one,
// and CompareToLive treats that as "cannot tell" rather than as a mismatch --
// an unpinned image is a manifest that never promised a digest, not evidence
// that somebody swapped one.
func (d *Deps) liveImages(
	ctx context.Context, inst domain.Installation, rel domain.Release,
) ([]domain.LiveImage, error) {
	if d.Runtime == nil {
		return nil, domain.Internal(nil, "no runtime configured")
	}

	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return nil, err
	}

	states, err := d.Runtime.Status(ctx, cfg)
	if err != nil {
		return nil, err
	}

	out := make([]domain.LiveImage, 0, len(states))
	for _, s := range states {
		if s.Image == "" {
			continue
		}
		digest := domain.DigestFromRef(s.Image)
		out = append(out, domain.LiveImage{
			Service: s.Name,
			Ref:     domain.RepositoryOf(s.Image),
			Digest:  digest,
		})
	}
	return out, nil
}

// onDemandDigests are the images only the release's migration services run.
//
// Nil when the release migrates with no service, and when the runtime cannot
// say what each service runs. The second keeps the image reported missing: a
// finding an operator can look into, rather than a check that excuses what it
// cannot see.
func (d *Deps) onDemandDigests(
	ctx context.Context, inst domain.Installation, rel domain.Release,
) (map[string]bool, error) {
	var oneShots []string
	for _, step := range rel.Manifest.OperationSteps(inst.RuntimeName(), domain.OpMigrate, d.platform()) {
		if step.Kind == domain.OperationKindRuntimeService {
			oneShots = append(oneShots, step.Service)
		}
	}
	imager, ok := d.Runtime.(ports.ServiceImager)
	if len(oneShots) == 0 || !ok {
		return nil, nil
	}

	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return nil, err
	}
	started, err := imager.ServiceImages(ctx, cfg)
	if err != nil {
		return nil, err
	}
	declared, err := imager.ServiceImages(ctx, cfg, oneShots...)
	if err != nil {
		return nil, err
	}
	return domain.OnDemandDigests(started, declared), nil
}

// currentReleaseFor loads the installed release, for the comparisons that need
// to know what should be there.
func (d *Deps) currentReleaseFor(ctx context.Context) (domain.Release, error) {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return domain.Release{}, err
	}
	return d.resolveCurrentRelease(ctx, current)
}

// configOnDisk reads the configuration files the release renders, as they are
// now.
//
// Keyed by the same target paths the render step wrote them to, because that is
// what the attested digest was taken over -- the statement carries the digest
// and never the paths, so the release manifest is the only thing that can say
// which files were in it.
//
// A file that cannot be read is left out rather than reported here. That makes
// the digest differ, which is the finding, and it keeps the decision about what
// a missing file *means* in one place instead of two.
func configOnDisk(d *Deps, rel domain.Release) map[string][]byte {
	entries := rel.Manifest.ConfigurationOn(d.platform())
	out := make(map[string][]byte, len(entries))
	for _, cfg := range entries {
		target := d.configTarget(cfg.Target)
		body, err := os.ReadFile(target)
		if err != nil {
			continue
		}
		out[target] = body
	}
	return out
}

// newestSucceeded returns the latest statement whose operation succeeded.
//
// Succeeded, not merely latest: comparing the running deployment against a
// failed operation would report every difference the failure caused as though
// somebody had made it by hand.
//
// **Ties are broken by id, and getting that wrong compared against stale
// data.** `domain.Time` truncates to the second, so an update and the apply
// that follows it share a timestamp — routine, not an edge case. A strict
// `After` keeps whichever arrived first, and the caller hands them over in
// filename order, which is oldest first: `--against-live` would then check the
// deployment against a statement that a later operation had already
// superseded, and report every difference that operation made as though
// somebody had made it by hand.
//
// Ids are ULIDs, whose first 48 bits are the mint time in milliseconds, so the
// higher id is the later operation at a thousand times the resolution the
// timestamp survives at.
func newestSucceeded(statements []domain.Statement) (domain.Statement, bool) {
	var best domain.Statement
	found := false
	for _, s := range statements {
		if s.Predicate.Operation.Outcome != string(domain.StatusSucceeded) {
			continue
		}
		if !found || newer(s, best) {
			best, found = s, true
		}
	}
	return best, found
}

// newer reports whether a is the later of two statements.
func newer(a, b domain.Statement) bool {
	at, bt := a.Predicate.Operation.Started, b.Predicate.Operation.Started
	if !at.Equal(bt.Time) {
		return at.After(bt.Time)
	}
	return a.Predicate.Operation.ID > b.Predicate.Operation.ID
}
