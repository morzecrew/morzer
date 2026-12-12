package ops

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Statements leaving the machine (RFC 0025 §4.6).
//
// Local first, pushed second, and **a failed push does not fail the
// operation** -- which is the exact inverse of what RFC 0009 does for a backup,
// so the asymmetry is worth stating rather than discovering:
//
//   - A backup that did not leave the machine is a data-loss risk that has
//     already materialised. Reporting success for data that is only on the
//     doomed disk is what pushing exists to prevent, so a failed push fails the
//     backup.
//   - An attestation that did not leave is a gap in a *record* whose subject --
//     the deployment -- is fine, and whose local copy is still there to push
//     again. Failing an update because a log shipper was down would stop the
//     security fix an operator is applying, for bookkeeping.
//
// So the gap is reported instead: by a warning at the time, by `doctor` until
// it is closed, and by `morzer attest push` which closes it.

// pushStatement copies one statement, and its signature, to every target. The
// caller holds the attestations lock (#727).
//
// Called from the emission path, where nothing may fail: the caller has already
// written the record locally and returning an error here would turn a
// bookkeeping problem into a failed operation.
func pushStatement(ctx context.Context, d *Deps, inst domain.Installation, file string) {
	targets, err := d.attestationTargets(ctx, inst)
	if err != nil {
		d.warnf("cannot resolve where attestations are pushed: %s", domain.AsError(err).Message)
		return
	}
	pushStatementTo(ctx, d, inst, targets, file)
}

// pushStatementTo is pushStatement with the targets already resolved.
func pushStatementTo(ctx context.Context, d *Deps, inst domain.Installation, targets []ports.TargetRef, file string) {
	if len(targets) == 0 {
		return
	}
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	if err != nil {
		d.warnf("the attestation for %s stays on this machine: %s", filepath.Base(file), domain.AsError(err).Message)
		return
	}
	for _, target := range targets {
		// Every target is attempted. Stopping at the first failure hides
		// the state of the rest, so an operator fixing one unreachable
		// target cannot tell whether the others worked -- the same
		// lesson the pre-update backup push already learned.
		if err := pushOne(ctx, d, target, prefix, file); err != nil {
			d.warnf("the attestation for %s is on this machine but did not reach %s: %s. "+
				"Run `morzer attest push` once it is reachable",
				filepath.Base(file), target, domain.AsError(err).Message)
		}
	}
}

// pushOne copies a statement and whatever signature sits beside it, under the
// installation's prefix and only there (RFC 0082 decision 1): a second, flat
// copy would double the objects on the target.
//
// The signature goes last, on the same reasoning that puts a backup's
// manifest last: a transfer interrupted between them leaves a statement
// somebody can read and cannot check, which is honest, rather than a signature
// over bytes that are not there, which is not. The post-quantum set goes
// between them, so a statement with its `.minisig` there has its set too (RFC
// 0078 decision 68's order).
func pushOne(ctx context.Context, d *Deps, target ports.TargetRef, prefix, file string) error {
	body, err := os.ReadFile(file)
	if err != nil {
		return domain.Internal(err, "cannot read %s", file)
	}
	if err := d.Objects.PutObject(ctx, target, objectKeyFor(prefix, file), body); err != nil {
		return err
	}

	set, err := os.ReadFile(file + ports.SignaturesExt)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, lerr := os.Lstat(file + ports.SignaturesExt); lerr == nil {
			// As `attest verify` refuses it: a set that did not go.
			return domain.Usage("the signature set beside %s is a link to nothing", file)
		}
		// A machine that signs with minisign alone writes none.
	case err != nil:
		return domain.Internal(err, "cannot read the signature set beside %s", file)
	default:
		if err := d.Objects.PutObject(ctx, target, objectKeyFor(prefix, file)+ports.SignaturesExt, set); err != nil {
			return err
		}
	}

	sig, err := os.ReadFile(file + minisigExt)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if _, lerr := os.Lstat(file + minisigExt); lerr == nil {
			// A link to nothing is a signature that did not go, as
			// `attest verify` refuses it, not one that was never made.
			return domain.Usage("the signature beside %s is a link to nothing", file)
		}
		// No signature is a state, not a failure: a machine with no key
		// files unsigned statements, and refusing to push them would
		// leave the machines with the least evidence keeping all of it.
		return nil
	case err != nil:
		// Anything else -- a permission, a short read -- is a signature
		// that exists and did not go. Reported, because the alternative
		// is a target holding a document nobody can check while this
		// command says it pushed one.
		return domain.Internal(err, "cannot read the signature beside %s", file)
	}
	return d.Objects.PutObject(ctx, target, objectKeyFor(prefix, file)+minisigExt, sig)
}

// minisigExt is the suffix of a detached minisign signature.
const minisigExt = ".minisig"

// objectKeyFor is where a local statement is pushed on a target: prefix is the
// installation's (domain.AttestationPrefix).
//
// Beside the backups, and never confused with one: `backup list` reports a
// directory only when it holds a `backup.json`, and nothing here writes one,
// which is the property RFC 0025 decision 5 wanted.
func objectKeyFor(prefix, file string) string {
	return path.Join(prefix, filepath.Base(file))
}

// attestationTargets resolves where this installation's statements are pushed.
//
// The same targets its backups go to (RFC 0025 decision 5), so there is one
// list to configure and one to keep reachable. Empty when the installation
// configures none, or when this build wires no object store -- both are
// ordinary states, and neither is an error to a caller that is only asking.
func (d *Deps) attestationTargets(
	ctx context.Context, inst domain.Installation,
) ([]ports.TargetRef, error) {
	if d.Objects == nil || !inst.Backup.HasTargets() {
		return nil, nil
	}
	return d.resolveTargets(ctx, inst)
}

// AttestPushReport is what `attest push` and `doctor` both need to know.
type AttestPushReport struct {
	// Targets is one entry per configured target.
	Targets []AttestTargetStatus `json:"targets"`

	// Local is how many statements this machine holds.
	Local int `json:"local"`

	// pushed is how many statements this run sent to at least one target.
	// Each target's own count is what is published; this is the total the
	// summary reports, in the same unit as Local.
	pushed int

	// prefix is where this installation's statements go on every target.
	prefix string
}

// AttestTargetStatus is one target's share of it.
type AttestTargetStatus struct {
	URL string `json:"url"`

	// Missing is how many local statements this target does not hold
	// completely -- the document, and the signature when there is one.
	Missing int `json:"missing"`

	// Pushed is how many this run copied.
	Pushed int `json:"pushed"`

	// Retired is how many local statements this target lacks and is not
	// expected to hold, being older than everything
	// retention.attestations_remote keeps there (RFC 0082 decision 8).
	// Missing plus Retired is what Missing counted before the bound.
	Retired int `json:"retired"`

	// Error is why the target could not be read or written, when it could
	// not. A target that cannot be reached is a finding to report, never a
	// reason to fail the command that asked.
	Error string `json:"error,omitempty"`

	// ref and missing are what the push needs and the report does not
	// publish: the resolved target, credentials attached, and the names of
	// the local statements it turned out not to have.
	//
	// Carried here rather than recomputed, so the listing and the push
	// cannot end up talking about different targets -- and so a credential
	// is resolved once per run rather than once per phase.
	ref     ports.TargetRef
	missing map[string]bool
	retired map[string]bool

	// held and flat are how many of this installation's statements the
	// target holds, by name across both layouts, and how many of those are
	// flat; prune is the keys of those past the bound, oldest first, each
	// statement's companions before it. Counted only when the bound is set
	// or a caller asks (stateRead.counts).
	held, flat int
	prune      [][]string

	// hint is the line a credential limited to the installation's prefixes
	// lacks, when a prefix-only target refused its listing (RFC 0082 §9).
	hint string
}

// Unreachable reports whether anything went wrong anywhere.
func (r AttestPushReport) Unreachable() bool {
	return slices.ContainsFunc(r.Targets, func(t AttestTargetStatus) bool { return t.Error != "" })
}

// Missing counts the statements that are not on every target.
//
// Statements, not (statement, target) pairs. Summing each target's count read
// "10 of 5" with two targets, against a total that is a count of statements: a
// statement missing from both is one record at risk, not two.
func (r AttestPushReport) Missing() int {
	missing := map[string]bool{}
	for _, t := range r.Targets {
		for key := range t.missing {
			missing[key] = true
		}
	}
	return len(missing)
}

// Retired counts the statements a run leaves unsent to a target the bound
// retired them from, once each, as Missing counts.
func (r AttestPushReport) Retired() int {
	retired := map[string]bool{}
	for _, t := range r.Targets {
		for name := range t.retired {
			retired[name] = true
		}
	}
	return len(retired)
}

// AttestPush copies every statement that is not on a target to it.
//
// The remedy `doctor` names, and the reason the emission path is allowed to
// warn rather than fail: a push that did not happen has to be closable
// afterwards, or the warning is an instruction to do something impossible.
//
// Read-only against the statements, and idempotent: what is already there is
// not sent again, and nothing retention.attestations_remote retired is sent, which is what makes it safe to run from cron on an
// installation whose target is usually up.
func AttestPush(ctx context.Context, d *Deps, opts Options) (Result, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}
	if d.Objects == nil {
		return Result{}, domain.Internal(nil, "no target registry was wired")
	}
	if !inst.Backup.HasTargets() {
		return Result{}, domain.Usage("this installation configures no targets").
			WithHint("add one with `morzer backup target add file:///mnt/backups`; " +
				"attestations go to the same places backups do")
	}

	if !opts.DryRun {
		// Held for the whole push, so every statement it reads has the
		// signature it will keep, and no prune removes one mid-send.
		release, err := d.lockAttestations(ctx, "")
		if err != nil {
			return Result{}, err
		}
		defer release()
	}

	report, err := d.attestationPushState(ctx, inst, stateRead{write: !opts.DryRun})
	if err != nil {
		return Result{}, err
	}

	if opts.DryRun {
		return Result{
			Summary: pushSummary(report, true),
			Data:    report,
		}, nil
	}

	local, err := localStatements(d.Paths.AttestationsDir())
	if err != nil {
		return Result{}, err
	}

	sent := map[string]bool{}
	for i := range report.Targets {
		status := &report.Targets[i]
		if status.Error != "" {
			continue
		}
		for _, file := range local {
			name := filepath.Base(file)
			if !status.missing[name] {
				continue
			}
			if err := pushOne(ctx, d, status.ref, report.prefix, file); err != nil {
				status.Error = domain.AsError(err).Message
				break
			}
			delete(status.missing, name)
			sent[file] = true
			status.Pushed++
			status.Missing--
		}
	}
	report.pushed = len(sent)

	return Result{Summary: pushSummary(report, false), Data: report}, nil
}

// stateRead is what a reading of the targets is for, beyond P1's question of
// which local statements each target lacks.
type stateRead struct {
	// ordered is the local statements oldest first, when the caller has
	// them already.
	ordered []filedStatement

	// write lets ordering rewrite the order index. Only a caller holding the
	// attestations lock sets it: `doctor` promises to change nothing, and a
	// dry run plans (RFC 0082 decision 17, as built).
	write bool

	// counts asks for this installation's statements on each target with the
	// bound unset as well, as backup.attestations-retained reports them.
	counts bool

	// skip leaves these targets, by URL, unread: the remote prune's, until
	// a prune there could be due (#721). Only when no local prune is due,
	// which keeps whatever a target it did not read may lack.
	skip map[string]bool

	// prefixOnly reads these targets, by URL, under the installation's
	// prefix alone, as one marked prefix-only is: the remote prune's, for a
	// day after a listing of both layouts found none of its statements flat
	// there (#721).
	prefixOnly map[string]bool
}

// attestationPushState reads what each target already holds of this machine's
// statements, with one listing per target (RFC 0082 §5.3).
//
// On a target not marked prefix-only, the listing is all of attestations/,
// recursively, which holds both layouts: the installation's prefix, and the
// flat keys a manager before RFC 0082 pushed. A statement is on the target in
// either, once. On a prefix-only target only the installation's prefix is
// listed, so a credential limited to it is enough, and the flat keys there are
// never read (decisions 4 and 23).
//
// With retention.attestations_remote set, a local statement the target lacks is
// missing only inside the target's window, and retired from it before that
// (§5.5); the statements the target holds past the window are what the prune
// removes. A journal that cannot be read when a name needs it fails the reading
// rather than shorten what is counted (decision 27).
func (d *Deps) attestationPushState(
	ctx context.Context, inst domain.Installation, read stateRead,
) (AttestPushReport, error) {
	local, err := localStatements(d.Paths.AttestationsDir())
	if err != nil {
		return AttestPushReport{}, err
	}
	prefix, err := domain.AttestationPrefix(inst.Product, inst.ID)
	if err != nil {
		return AttestPushReport{}, err
	}

	report := AttestPushReport{Local: len(local), prefix: prefix}
	bound := inst.Policy.RetainAttestationsRemote

	// Which statements this machine has a signature for, read once. Asking
	// the filesystem again per target would let two targets disagree about
	// the same local file -- an operation finishing mid-run writes one, and
	// the target listed after that would count it while the one before did
	// not, from a single command.
	signed := make(map[string]bool, len(local))
	hasSet := make(map[string]bool, len(local))
	for _, file := range local {
		signed[file] = hasSignature(file)
		// Only a set that is not there is none: one that cannot be
		// looked at, a link to nothing included, is sent, and the send
		// says why it failed.
		_, err := os.Lstat(file + ports.SignaturesExt)
		hasSet[file] = !errors.Is(err, fs.ErrNotExist)
	}

	// Each at most once a reading, and only when a name needs it: the
	// journal read whole (decision 3), the local statements in order.
	journal := sync.OnceValues(func() (map[string]domain.AttestedOperation, error) {
		return d.journalOperations(ctx)
	})
	order := sync.OnceValue(func() []filedStatement {
		if read.ordered != nil {
			return read.ordered
		}
		return oldestFirst(local, d.Paths.AttestationOrderFile(), read.write)
	})

	for _, cfg := range inst.Backup.Targets {
		if read.skip[cfg.URL] {
			continue
		}
		status := AttestTargetStatus{URL: cfg.URL, missing: map[string]bool{}, retired: map[string]bool{}}

		target, err := d.resolveTarget(ctx, cfg)
		if err != nil {
			status.Error = domain.AsError(err).Message
			report.Targets = append(report.Targets, status)
			continue
		}

		status.ref = target

		// The prefix is listed without its slash, which is what a
		// credential limited to it may ask for. Every adapter matches it
		// as a string, so a neighbour whose id begins with this one's
		// comes back too; the lookups below name a key exactly, slash
		// included, and never match one of the neighbour's (decision 2).
		prefixOnly := cfg.PrefixOnly || read.prefixOnly[cfg.URL]
		listed := domain.AttestationsPrefix
		if prefixOnly {
			listed = prefix
		}
		// Never capped: absence is inferred from what came back, so a
		// listing cut short would report every statement past the cut
		// as missing (decision 13).
		keys, err := d.Objects.ObjectKeys(ctx, target, listed)
		if err != nil {
			status.Error = domain.AsError(err).Message
			if cfg.PrefixOnly {
				status.hint = "run `morzer attest push` once it is reachable; if its credential is " +
					"limited to this installation's prefixes, let it list " + policyLine(target, prefix) + " as well"
			}
			report.Targets = append(report.Targets, status)
			continue
		}

		there := make(map[string]bool, len(keys))
		for _, key := range keys {
			there[key] = true
		}
		for _, file := range local {
			// The signature counts as well as the document, and
			// only because this machine has one to send. Counting
			// the document alone left the gap this command's own
			// failure mode creates: `pushOne` writes the document
			// first, so a transfer that died between the two put a
			// statement on the target and not its signature --
			// after which the document was there, nothing was
			// missing, `doctor` said all clear, and the record an
			// auditor holds could never be checked.
			//
			// A machine with no local signature asks for nothing,
			// which keeps the count reachable on an installation
			// that signs nothing at all.
			//
			// Each layout is asked for the whole pair, so a document in
			// one and its signature in the other is missing: a reader
			// of either could not check it. A flat key is looked up
			// only by the name of a statement this machine holds,
			// decision 3's local half, which proves it this
			// installation's; on a prefix-only target none is listed.
			// The set likewise, when this machine holds one.
			whole := func(key string) bool {
				return there[key] && (!signed[file] || there[key+minisigExt]) &&
					(!hasSet[file] || there[key+ports.SignaturesExt])
			}
			if !whole(objectKeyFor(prefix, file)) && !whole(objectKeyFor(domain.AttestationsPrefix, file)) {
				status.missing[filepath.Base(file)] = true
			}
		}

		if bound > 0 || read.counts {
			held, err := ownStatements(keys, prefix, prefixOnly, local, journal)
			if err != nil {
				return AttestPushReport{}, err
			}
			status.held = len(held)
			for _, h := range held {
				if h.flat {
					status.flat++
				}
			}
			var older []string
			if bound > 0 {
				if older, err = outsideWindow(local, held, bound, order, journal); err != nil {
					return AttestPushReport{}, err
				}
			}
			for _, name := range older {
				if status.missing[name] {
					delete(status.missing, name)
					status.retired[name] = true
				}
				if h := held[name]; h != nil {
					status.prune = append(status.prune, removalOrder(name, h.keys))
				}
			}
		}
		status.Missing, status.Retired = len(status.missing), len(status.retired)
		report.Targets = append(report.Targets, status)
	}
	return report, nil
}

// policyLine is key as a policy for target names it: an s3:// target's path
// below the bucket comes first.
func policyLine(target ports.TargetRef, key string) string {
	if _, under := target.Bucket(); target.Scheme == "s3" && under != "" {
		return path.Join(under, key)
	}
	return key
}

// heldStatement is one of this installation's statements on a target: every
// key of it the listing holds, its document and its companions, in both
// layouts.
type heldStatement struct {
	keys []string
	flat bool
}

// ownStatements filters a listing to this installation's statements, by name
// (RFC 0082 §5.2, decision 2): keys exactly one level below its prefix, and, on
// a target not marked prefix-only, keys exactly one level below attestations/
// whose statement the local directory or the journal names. Nothing else is
// counted or removed. The names are compared and otherwise ignored
// (decision 22).
func ownStatements(
	keys []string, prefix string, prefixOnly bool, local []string,
	journal func() (map[string]domain.AttestedOperation, error),
) (map[string]*heldStatement, error) {
	named := make(map[string]bool, len(local))
	for _, file := range local {
		named[filepath.Base(file)] = true
	}
	held := map[string]*heldStatement{}
	add := func(name, key string, flat bool) {
		h := held[name]
		if h == nil {
			h = &heldStatement{}
			held[name] = h
		}
		h.keys = append(h.keys, key)
		h.flat = h.flat || flat
	}
	// Flat keys only the journal can prove this installation's.
	unnamed := map[string][]string{}
	for _, key := range keys {
		rest, ok := strings.CutPrefix(key, prefix+"/")
		flat := !ok
		if flat && !prefixOnly {
			rest, ok = strings.CutPrefix(key, domain.AttestationsPrefix+"/")
		}
		if !ok || strings.Contains(rest, "/") {
			continue
		}
		name, ok := statementName(rest)
		switch {
		case !ok:
		case flat && !named[name]:
			unnamed[name] = append(unnamed[name], key)
		default:
			add(name, key, flat)
		}
	}
	if len(unnamed) == 0 {
		return held, nil
	}
	ops, err := journal()
	if err != nil {
		return nil, err
	}
	for name, keys := range unnamed {
		if _, ok := ops[strings.TrimSuffix(name, ".json")]; ok {
			for _, key := range keys {
				add(name, key, true)
			}
		}
	}
	return held, nil
}

// statementName is the statement a listed name belongs to: the name up to its
// first ".json" that ends it or is followed by a dot, so "op_X.json.minisig"
// and "op_X.json.sigs" are companions of "op_X.json" (decision 22, as built).
// Any other name is neither, and is left alone.
func statementName(name string) (string, bool) {
	for i := 0; ; {
		j := strings.Index(name[i:], ".json")
		if j < 0 {
			return "", false
		}
		end := i + j + len(".json")
		if end == len(name) || name[end] == '.' {
			return name[:end], true
		}
		i = end
	}
}

// outsideWindow names, oldest first, the statements the machine knows of for a
// target that are older than its expected set: the newest bound of them, the
// newest that succeeded, and everything newer than the oldest of those (RFC
// 0082 §5.5 and §5.6). Known are the local statements and those the target
// holds, once each; one it no longer holds takes its start and outcome from the
// journal, and one the journal does not hold sorts oldest (decision 7).
func outsideWindow(
	local []string, held map[string]*heldStatement, bound int,
	order func() []filedStatement, journal func() (map[string]domain.AttestedOperation, error),
) ([]string, error) {
	isLocal := make(map[string]bool, len(local))
	for _, file := range local {
		isLocal[filepath.Base(file)] = true
	}
	var gone []string
	for name := range held {
		if !isLocal[name] {
			gone = append(gone, name)
		}
	}
	// Needed whenever there is such a name, so an unreadable journal fails
	// the reading whether or not the window would have moved (decision 27,
	// as built).
	var ops map[string]domain.AttestedOperation
	if len(gone) > 0 {
		var err error
		if ops, err = journal(); err != nil {
			return nil, err
		}
	}
	if len(local)+len(gone) <= bound {
		return nil, nil
	}

	known := slices.Clone(order())
	for _, name := range gone {
		op, ok := ops[strings.TrimSuffix(name, ".json")]
		s := filedStatement{file: name, read: ok}
		s.stmt.Predicate.Operation = op
		known = append(known, s)
	}
	// By name first, so those nobody can place sort oldest in name order.
	slices.SortFunc(known, func(a, b filedStatement) int {
		return strings.Compare(filepath.Base(a.file), filepath.Base(b.file))
	})
	slices.SortStableFunc(known, olderFirst)

	from := len(known) - bound
	for i := len(known) - 1; i >= 0; i-- {
		if succeeded(known[i]) {
			from = min(from, i)
			break
		}
	}
	names := make([]string, from)
	for i, s := range known[:from] {
		names[i] = filepath.Base(s.file)
	}
	return names, nil
}

// removalOrder is the keys of one statement in the order the prune deletes
// them: every companion, then the document, in both layouts (decision 10).
func removalOrder(name string, keys []string) []string {
	out := slices.Clone(keys)
	sort.Strings(out)
	document := func(key string) int {
		if path.Base(key) == name {
			return 1
		}
		return 0
	}
	slices.SortStableFunc(out, func(a, b string) int { return document(a) - document(b) })
	return out
}

// journalOperations is every operation the journal holds, by id, read whole: a
// Limit would make the oldest statements on a target look like somebody else's
// (RFC 0082 decisions 3 and 25). Its archive too, where a trim moved the
// facts runs it dropped (#720).
func (d *Deps) journalOperations(ctx context.Context) (map[string]domain.AttestedOperation, error) {
	recs, err := d.State.Operations(ctx, ports.Filter{Archived: true})
	if err != nil {
		return nil, err
	}
	ops := make(map[string]domain.AttestedOperation, len(recs))
	for _, rec := range recs {
		ops[rec.ID] = domain.AttestedOperation{ID: rec.ID, Started: rec.StartedAt, Outcome: string(rec.Status)}
	}
	return ops, nil
}

// localStatements lists the statements on this machine, oldest name first.
//
// A directory that is not there holds none. That is every installation which
// has not run an operation since attestations existed, and it is not a failure
// to report to somebody who only asked how many there were.
func localStatements(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, domain.Internal(err, "cannot read %s", dir)
	}

	var out []string
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		out = append(out, filepath.Join(dir, e.Name()))
	}
	sort.Strings(out)
	return out, nil
}

// pushSummary says what happened, in the tense it happened in, and how many
// statements a bound left unsent.
func pushSummary(r AttestPushReport, dry bool) string {
	if r.Local == 0 {
		return "there are no attestations on this machine to push"
	}
	summary := pushCount(r, dry)
	switch n := r.Retired(); {
	case n > 0 && dry:
		summary += fmt.Sprintf("; would leave %d past retention.attestations_remote unsent", n)
	case n > 0:
		summary += fmt.Sprintf("; left %d past retention.attestations_remote unsent", n)
	}
	return summary
}

func pushCount(r AttestPushReport, dry bool) string {
	// "Every one" is not true of a run that leaves retired statements
	// behind.
	already := fmt.Sprintf("every one of %d attestation(s) is already on %s",
		r.Local, describeTargetCount(len(r.Targets)))
	if r.Retired() > 0 {
		already = "nothing to push to " + describeTargetCount(len(r.Targets))
	}
	switch {
	// A target that did not answer contributes **nothing** to the missing
	// count, because a listing that failed says nothing about what is
	// there. So "every one is already pushed" must never be the answer when
	// one of them could not be read -- that reading sends an operator away
	// from a target holding no record at all.
	//
	// The actionable count still leads when there is one: a run with three
	// statements to send and one unreachable target has something to do,
	// and burying that under the unknown would be the opposite mistake.
	case dry && r.Missing() > 0:
		summary := fmt.Sprintf("would push %d attestation(s) to %s",
			r.Missing(), describeTargetCount(len(r.Targets)))
		if r.Unreachable() {
			summary += "; cannot tell what " + unreachableTargets(r) + " holds"
		}
		return summary
	case dry && r.Unreachable():
		return fmt.Sprintf(
			"cannot tell what %s holds; %d attestation(s) on this machine",
			unreachableTargets(r), r.Local)
	case dry:
		return already
	}

	if r.pushed == 0 && !r.Unreachable() {
		return already
	}
	summary := fmt.Sprintf("pushed %d attestation(s) to %s",
		r.pushed, describeTargetCount(len(r.Targets)))
	if r.Unreachable() {
		summary += "; " + unreachableTargets(r) + " did not answer"
	}
	return summary
}

// unreachableTargets names the targets that could not be read or written.
func unreachableTargets(r AttestPushReport) string {
	var out []string
	for _, t := range r.Targets {
		if t.Error != "" {
			out = append(out, t.URL)
		}
	}
	return strings.Join(out, ", ")
}

// Hint is what to do about a target that could not be listed, when the report
// knows more than "once it is reachable": the first target's that does.
func (r AttestPushReport) Hint() string {
	for _, t := range r.Targets {
		if t.hint != "" {
			return t.hint
		}
	}
	return ""
}
