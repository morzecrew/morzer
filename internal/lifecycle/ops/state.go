package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/ports"
)

// The authority's side of desired state (RFC 0057 §5.11).
//
// Commands that need no installation of their own, as `fleet ls` needs none:
// they run on the machine that holds the authority's key, read the fleet rows
// the managed machines publish, and write documents where those machines look.
//
// **The roster is the only trust anchor** (decision 13). A row carries the key
// that signed it and the recipient to encrypt to, and another machine with
// write access to the bucket can post a row of its own for any id. So a
// document is encrypted only to the recipient of a row that verifies against
// the key the roster lists for that installation, and never to one a row
// vouches for itself.

const (
	// DefaultDesiredStateValidity is how long a document stays valid when
	// the authority does not say (decision 9).
	DefaultDesiredStateValidity = 7 * 24 * time.Hour

	// desiredStateKept is how many complete pairs a publish leaves behind
	// it (§5.3): the new one and the two before it.
	desiredStateKept = 3
)

// StatePublishOptions are `state publish`'s.
type StatePublishOptions struct {
	TargetOptions

	// Roster is the expected population, and the trust anchor. Required.
	Roster domain.FleetRoster

	Product        string
	InstallationID string

	// Document is the change the authority sends: a change document's
	// sections, and the release it names if any (RFC 0068), without the
	// envelope this command adds. It is cumulative, every value the
	// authority manages for the installation (decision 24).
	Document []byte

	// Signer signs with the authority's key.
	Signer ports.Signer

	// SetSigner signs with the authority's post-quantum key too, beside
	// the ciphertext as its `.sigs`; nil when it has none (RFC 0078 D1).
	SetSigner ports.SuiteSigner

	// Serial is the document's serial. Zero takes the time in
	// milliseconds (decision 18).
	Serial int64

	// ValidFor is how long the document stays valid. Zero takes
	// DefaultDesiredStateValidity.
	ValidFor time.Duration

	// Recipients are encrypted to as well as the machine, such as the
	// authority's own, so it can read back what it sent.
	Recipients []string
}

// StatePublishReport is what `state publish` returns, and the `--json` shape.
type StatePublishReport struct {
	Target         string      `json:"target"`
	Product        string      `json:"product"`
	InstallationID string      `json:"installation_id"`
	Serial         int64       `json:"serial"`
	IssuedAt       domain.Time `json:"issued_at"`
	ExpiresAt      domain.Time `json:"expires_at"`

	// Document and Signature are the two keys, written in that order, and
	// SignatureSet the post-quantum set written between them, when the
	// authority has a post-quantum key.
	Document     string `json:"document"`
	Signature    string `json:"signature"`
	SignatureSet string `json:"signature_set,omitempty"`

	// Recipient is the machine's, from its verified row.
	Recipient      string `json:"recipient"`
	AuthorityKeyID string `json:"authority_key_id,omitempty"`
	Bytes          int    `json:"bytes"`

	// FleetSchema is the newest fleet row schema the document states this
	// manager reads, absent when the row shows a manager that would refuse
	// the field (#551).
	FleetSchema int `json:"fleet_schema,omitempty"`

	// Pruned are the serials removed behind the new pair, and
	// PruneProblem why the prune stopped, when it did. A prune that fails
	// fails nothing: the document is published, and the next publish
	// prunes again.
	Pruned       []int64 `json:"pruned,omitempty"`
	PruneProblem string  `json:"prune_problem,omitempty"`

	DryRun bool `json:"dry_run,omitempty"`
}

// fleetSchemaDesiredState is the first fleet row schema whose manager reads
// desired state and publishes the recipient it is encrypted to (RFC 0057).
const fleetSchemaDesiredState = 2

// fleetSchemaIntervals is the first fleet row schema whose manager reads a
// document's sync and fleet sections (RFC 0070 decision 21).
const fleetSchemaIntervals = 7

// lastManagerWithoutFleetSchema is the last release whose parser refuses an
// envelope stating fleet_schema, as it refuses any key it does not know.
var lastManagerWithoutFleetSchema = domain.MustParseVersion("0.22.0")

// readsFleetSchema reports whether a row's manager reads fleet_schema. A
// version that does not parse, or a dev build's 0.0.0, is taken not to.
func readsFleetSchema(managerVersion string) bool {
	v, err := domain.ParseVersion(managerVersion)
	return err == nil && v.GreaterThan(lastManagerWithoutFleetSchema)
}

// firstManagerReadingCompressed is the first release that reads a document
// compressed before it was encrypted (#748).
var firstManagerReadingCompressed = domain.MustParseVersion("0.26.0")

// readsCompressedDocuments reports whether a row's manager reads a compressed
// document. A version that does not parse, a dev build's 0.0.0, and a
// prerelease of 0.26.0 are taken not to: a plain document reads everywhere.
func readsCompressedDocuments(managerVersion string) bool {
	v, err := domain.ParseVersion(managerVersion)
	return err == nil && !v.LessThan(firstManagerReadingCompressed)
}

// firstManagerReadingManager is the first release whose parser reads a
// document's `manager` section; an older one refuses the document whole.
var firstManagerReadingManager = domain.MustParseVersion("0.31.0")

// readsManager reports whether a row's manager reads `manager`. A version
// that does not parse, and a build before that release, are taken not to.
func readsManager(managerVersion string) bool {
	v, err := domain.ParseVersion(managerVersion)
	return err == nil && !v.LessThan(firstManagerReadingManager)
}

// StatePublish encrypts a document to one installation and writes it, with its
// signature, where that installation looks.
func StatePublish(ctx context.Context, d *Deps, opts StatePublishOptions) (StatePublishReport, error) {
	report := StatePublishReport{Product: opts.Product, InstallationID: opts.InstallationID, DryRun: opts.DryRun}
	if d.Objects == nil || opts.Signer == nil {
		return report, domain.Internal(nil, "state publish needs a target registry and a signer")
	}
	if opts.URL == "" {
		return report, domain.Usage("state publish needs --target").
			WithHint("the target the machines publish their fleet rows to")
	}
	entry, ok := opts.Roster.Entry(opts.Product, opts.InstallationID)
	switch {
	case !opts.Roster.Given():
		return report, domain.Usage("state publish needs --expect, the roster").
			WithHint("a document is encrypted only to a machine whose row verifies against the key the roster lists")
	case !ok:
		return report, domain.Usage("the roster does not list %s %s", opts.Product, opts.InstallationID).
			WithHint("add it with the key its row signs with; a machine that is not in the roster is refused")
	case entry.MinisignKey() == "":
		return report, domain.Usage("the roster lists %s %s without a key", opts.Product, opts.InstallationID).
			WithHint("add the key its row signs with: `morzer fleet publish --dry-run --json` on that machine prints it")
	}
	// A desired-state body, which may name the release (RFC 0068) and set
	// the intervals (RFC 0070): the machine judges them against
	// sync.allow_release and sync.allow_intervals, and the authority cannot
	// know those settings from here.
	body, _, err := ParseDesiredStateBody(opts.Document)
	if err != nil {
		return report, err
	}
	for _, r := range opts.Recipients {
		if err := agecrypt.ValidateRecipient(r); err != nil {
			return report, recipientUsage(err)
		}
	}

	now := d.now()
	serial := opts.Serial
	if serial == 0 {
		serial = now.UnixMilli()
	}
	if serial < 0 {
		return report, domain.Usage("--serial must be a positive whole number")
	}
	validFor := opts.ValidFor
	if validFor == 0 {
		validFor = DefaultDesiredStateValidity
	}
	if validFor < time.Minute {
		// The envelope's times are whole seconds, and a document that
		// expires as it is issued is refused by every machine.
		return report, domain.Usage("--valid-for must be at least 1m")
	}
	report.Serial = serial
	report.IssuedAt = domain.NewTime(now)
	report.ExpiresAt = domain.NewTime(now.Add(validFor))

	// The target may be a git repository (RFC 0069 decision 1).
	opts.Sync = true
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return report, err
	}
	target := targets[0]
	report.Target = target.String()

	// The serial against what the authority has published: a pair is
	// written once, and one not newer than the newest the machine already
	// has would be refused there as a replay. Only pairs this key signed
	// count. A name is anybody's who can write to the bucket, and a
	// planted pair at a high serial must not stop the authority
	// publishing.
	pub, err := opts.Signer.PublicKey(ctx)
	if err != nil {
		return report, err
	}
	signed, others, err := d.authorityPairs(ctx, target, opts.Product, opts.InstallationID, pub.Line)
	if err != nil {
		return report, err
	}
	if len(signed) > 0 && serial <= signed[0] {
		return report, domain.Usage("serial %d is not newer than document %d already published", serial, signed[0]).
			WithHint("leave --serial out to take the time in milliseconds")
	}
	report.Document, report.Signature = domain.DesiredStateKeys(opts.Product, opts.InstallationID, serial)

	row, err := d.verifiedRow(ctx, target, opts.Roster, opts.Product, opts.InstallationID)
	if err != nil {
		return report, err
	}
	if row.AgeRecipient == "" || agecrypt.ValidateRecipient(row.AgeRecipient) != nil {
		refusal := domain.Usage("the row of %s %s carries no age recipient", opts.Product, opts.InstallationID)
		if row.Schema < fleetSchemaDesiredState {
			return report, refusal.WithHint("it was published by a manager older than desired state; upgrade that machine")
		}
		// A manager that reads desired state leaves the key out when its
		// secret store could not say, and a 0.24 manager when it is hybrid
		// (RFC 0077 decision 19).
		return report, refusal.WithHint("its manager reads desired state but published no key to encrypt " +
			"to: its secret store could not read the machine's key, or a 0.24 manager left a hybrid one " +
			"off the row; run `morzer doctor` on that machine, and upgrade a 0.24 manager")
	}
	// A manager that publishes a row below schema 7 refuses a document
	// carrying either section whole, as invalid: they go only to one
	// whose row shows it reads them (RFC 0070 decision 13).
	if body.Intervals != nil && row.Schema < fleetSchemaIntervals {
		return report, domain.Usage("the row of %s %s is schema %d, from a manager that refuses the sync and fleet sections",
			opts.Product, opts.InstallationID, row.Schema).
			WithHint("upgrade that machine, or leave the sections out of this document")
	}
	if body.Manager != nil && !readsManager(row.ManagerVersion) {
		running := row.ManagerVersion
		if running == "" {
			running = "unknown"
		}
		return report, domain.Usage("the row of %s %s is from morzer %s, which refuses the manager section",
			opts.Product, opts.InstallationID, running).
			WithHint("update morzer on that machine to %s or later by hand once, or leave manager out of this document",
				firstManagerReadingManager)
	}
	report.Recipient = row.AgeRecipient
	// The schema it reads, so the machine writes its row in it (#551): only
	// to a manager whose row shows it reads the field, as a release is
	// named only to one that reads release (RFC 0068 decision 36).
	if readsFleetSchema(row.ManagerVersion) {
		report.FleetSchema = d.fleetSchema()
	}

	plain := desiredStateDocument(opts.Product, opts.InstallationID, serial, now, now.Add(validFor),
		report.FleetSchema, opts.Document)
	if _, _, err := ParseDesiredState(plain); err != nil {
		return report, err
	}
	// Compressed only for a manager whose row shows it reads it, a release
	// after the one that shipped the reader (RFC 0076 decision 2, #726).
	if readsCompressedDocuments(row.ManagerVersion) {
		if plain, err = compressedDocument(plain); err != nil {
			return report, err
		}
	}
	var sealed bytes.Buffer
	if err := agecrypt.Encrypt(&sealed, bytes.NewReader(plain), append([]string{row.AgeRecipient}, opts.Recipients...)); err != nil {
		return report, err
	}
	report.Bytes = sealed.Len()
	if sealed.Len() > ports.MaxObjectBytes {
		// The machine reads a document back through GetObject, which
		// refuses more (decision 20).
		return report, domain.Usage("the encrypted document is %d bytes, over the %d a machine reads",
			sealed.Len(), ports.MaxObjectBytes)
	}
	sig, err := opts.Signer.Sign(ctx, sealed.Bytes(), domain.DesiredStateComment(opts.Product, opts.InstallationID, serial))
	if err != nil {
		return report, err
	}
	report.AuthorityKeyID = sig.KeyID
	var set []byte
	if opts.SetSigner != nil {
		report.SignatureSet = report.Document + ports.SignaturesExt
		entries, err := opts.SetSigner.SignSet(ctx, sealed.Bytes(), domain.PurposeDesiredState)
		if err != nil {
			return report, err
		}
		set, err = domain.FormatSignatureFile(path.Base(report.SignatureSet), domain.PurposeDesiredState, entries)
		if err != nil {
			return report, err
		}
	}
	if opts.DryRun {
		return report, nil
	}

	if domain.IsGitScheme(target.Scheme) {
		// One commit holding the newest pairs, the new one among them,
		// pushed with a lease on the ref as it was read: a moved ref is
		// refused, never merged (RFC 0069 decisions 4 and 13).
		remove, err := d.prunePlan(ctx, target, opts.Product, opts.InstallationID, serial,
			append([]int64{serial}, signed...), others, true)
		if err != nil {
			return report, err
		}
		changes := []ports.ObjectChange{{Key: report.Document, Data: sealed.Bytes()}}
		if set != nil {
			changes = append(changes, ports.ObjectChange{Key: report.SignatureSet, Data: set})
		}
		changes = append(changes, ports.ObjectChange{Key: report.Signature, Data: sig.Encoded})
		for _, old := range remove {
			doc, sigKey := domain.DesiredStateKeys(opts.Product, opts.InstallationID, old)
			changes = append(changes, ports.ObjectChange{Key: sigKey},
				ports.ObjectChange{Key: doc + ports.SignaturesExt}, ports.ObjectChange{Key: doc})
		}
		if err := d.Objects.PutObjects(ctx, target, changes); err != nil {
			return report, err
		}
		report.Pruned = remove
		return report, nil
	}

	// The ciphertext first and its signature last: until the signature is
	// there, the pair is not a document, so a publish cut off part way
	// leaves the previous one in force (decision 26). The post-quantum set
	// between them, so a document is never there without it.
	if err := d.Objects.PutObject(ctx, target, report.Document, sealed.Bytes()); err != nil {
		return report, err
	}
	if set != nil {
		if err := d.Objects.PutObject(ctx, target, report.SignatureSet, set); err != nil {
			return report, err
		}
	}
	if err := d.Objects.PutObject(ctx, target, report.Signature, sig.Encoded); err != nil {
		return report, err
	}
	report.Pruned, report.PruneProblem = d.pruneDesiredState(ctx, target, opts.Product, opts.InstallationID, pub.Line, serial)
	return report, nil
}

// verifiedRow is an installation's row, only when it verifies against the key
// the roster lists for it.
func (d *Deps) verifiedRow(
	ctx context.Context, target ports.TargetRef, roster domain.FleetRoster, product, id string,
) (domain.FleetRow, error) {
	key, err := domain.FleetKey(product, id)
	if err != nil {
		return domain.FleetRow{}, err
	}
	listed, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(key, "/"+domain.FleetFileName))
	if err != nil {
		return domain.FleetRow{}, err
	}
	present := map[string]bool{}
	for _, k := range listed {
		present[k] = true
	}
	if !present[key] {
		return domain.FleetRow{}, domain.Usage("no fleet row is published for %s %s on %s", product, id, target).
			WithHint("the machine publishes one with `morzer fleet publish`, to a target it backs up to")
	}
	status := d.fleetRowAt(ctx, target, key, fleetReading{now: d.now(), stale: -1, roster: roster}, present)
	if status.Signature != FleetVerified || status.Row == nil {
		problem := status.Problem
		if problem == "" {
			problem = string(status.Signature)
		}
		return domain.FleetRow{}, domain.Usage("the row of %s %s does not verify against the roster's key: %s",
			product, id, problem).
			WithHint("a document is encrypted only to a machine whose row the roster's key signed")
	}
	return *status.Row, nil
}

// desiredStateDocument is the envelope around the authority's change, with
// fleet_schema when it is not zero.
func desiredStateDocument(product, id string, serial int64, issued, expires time.Time, fleetSchema int, change []byte) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "api_version: %s\nkind: %s\nproduct: %s\ninstallation: %s\nserial: %d\n",
		domain.APIVersionV1Alpha1, domain.DesiredStateKind, product, id, serial)
	fmt.Fprintf(&b, "issued_at: %s\nexpires_at: %s\n",
		issued.UTC().Format(time.RFC3339), expires.UTC().Format(time.RFC3339))
	if fleetSchema != 0 {
		fmt.Fprintf(&b, "fleet_schema: %d\n", fleetSchema)
	}
	b.Write(change)
	return b.Bytes()
}

// authorityPairs sorts what is under an installation's documents prefix into
// the complete pairs the authority's key signed, whose trusted comment names
// them, newest first, and every other serial there.
func (d *Deps) authorityPairs(
	ctx context.Context, target ports.TargetRef, product, id, key string,
) (signed, others []int64, err error) {
	checker, ok := d.Checker.(ports.CommentChecker)
	if !ok {
		return nil, nil, domain.Internal(nil, "state publish needs a signature checker")
	}
	prefix := domain.DesiredStatePrefix(product, id)
	listed, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, nil, err
	}
	seen, docs, sigs := map[int64]bool{}, map[int64]bool{}, map[int64]bool{}
	for _, k := range listed {
		if serial, sig, ok := domain.ParseDesiredStateKey(prefix, k); ok {
			seen[serial] = true
			if sig {
				sigs[serial] = true
			} else {
				docs[serial] = true
			}
		}
	}
	serials := slices.Sorted(maps.Keys(seen))
	slices.Reverse(serials)
	for _, serial := range serials {
		if !docs[serial] || !sigs[serial] {
			others = append(others, serial)
			continue
		}
		docKey, sigKey := domain.DesiredStateKeys(product, id, serial)
		sig, err := d.Objects.GetObject(ctx, target, sigKey)
		var body []byte
		if err == nil {
			body, err = d.Objects.GetObject(ctx, target, docKey)
		}
		switch {
		case errors.Is(err, fs.ErrNotExist), errors.Is(err, ports.ErrObjectTooLarge):
			// Gone since the listing, or too large to be a document:
			// not the authority's, and removed by the prune. Any other
			// read failure stops the publish, so a target that answers
			// badly never makes the prune remove a pair it could not
			// check.
			others = append(others, serial)
			continue
		case err != nil:
			return nil, nil, err
		}
		comment, verified := checker.CheckComment(body, sig, key)
		p, i, s, named := domain.ParseDesiredStateComment(comment)
		if verified && named && p == product && i == id && s == serial {
			signed = append(signed, serial)
		} else {
			others = append(others, serial)
		}
	}
	return signed, others, nil
}

// pruneDesiredState keeps the newest desiredStateKept pairs the authority
// signed and removes the rest: older pairs of its own, and every complete
// pair it did not sign, whatever its serial, such as one planted to block a
// publish or one an earlier key signed. A lone object is removed only below
// the serial just published, since one above it may be another publish in
// flight. Each pair loses its signature first, so a pair half removed is not
// a document, then its post-quantum set, then its ciphertext.
func (d *Deps) pruneDesiredState(
	ctx context.Context, target ports.TargetRef, product, id, key string, published int64,
) ([]int64, string) {
	signed, others, err := d.authorityPairs(ctx, target, product, id, key)
	if err != nil {
		return nil, domain.AsError(err).Message
	}
	remove, err := d.prunePlan(ctx, target, product, id, published, signed, others, false)
	if err != nil {
		return nil, domain.AsError(err).Message
	}

	var pruned []int64
	for _, serial := range remove {
		doc, sig := domain.DesiredStateKeys(product, id, serial)
		for _, k := range []string{sig, doc + ports.SignaturesExt, doc} {
			if err := d.Objects.DeleteObject(ctx, target, k); err != nil {
				return pruned, domain.AsError(err).Message
			}
		}
		pruned = append(pruned, serial)
	}
	return pruned, ""
}

// prunePlan is which pairs pruneDesiredState removes, given the pairs the
// authority signed, newest first, and the rest. A lone object above the
// serial just published is kept, since it may be another publish in flight,
// unless the write is atomic: a git ref is replaced whole under a lease, so
// no publish is ever half there (RFC 0069 decision 13).
func (d *Deps) prunePlan(
	ctx context.Context, target ports.TargetRef, product, id string, published int64, signed, others []int64,
	atomic bool,
) ([]int64, error) {
	prefix := domain.DesiredStatePrefix(product, id)
	listed, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(prefix, "/"))
	if err != nil {
		return nil, err
	}
	complete := map[int64]bool{}
	docs, sigs := map[int64]bool{}, map[int64]bool{}
	for _, k := range listed {
		if serial, sig, ok := domain.ParseDesiredStateKey(prefix, k); ok {
			if sig {
				sigs[serial] = true
			} else {
				docs[serial] = true
			}
		}
	}
	for serial := range docs {
		complete[serial] = sigs[serial]
	}

	var remove []int64
	if len(signed) > desiredStateKept {
		remove = append(remove, signed[desiredStateKept:]...)
	}
	for _, serial := range others {
		if serial != published && (complete[serial] || serial < published || atomic) {
			remove = append(remove, serial)
		}
	}
	slices.Sort(remove)
	return remove, nil
}

// StateListOptions are `state ls`'s.
type StateListOptions struct {
	TargetOptions

	// Roster is the expected population and the trust anchor, as for
	// `fleet ls`: a row's sync outcome is the machine's only when the row
	// verifies against the key the roster lists.
	Roster domain.FleetRoster
}

// StateReport is what `state ls` answers, and the `--json` shape.
type StateReport struct {
	Targets []string   `json:"targets"`
	Rows    []StateRow `json:"rows"`

	// Expected is how many installations the roster named.
	Expected    int      `json:"expected,omitempty"`
	Limitations []string `json:"limitations"`
}

// StateRow is one installation: the newest document published for it, and
// what its row says it did with documents.
type StateRow struct {
	Target         string         `json:"target,omitempty"`
	Product        string         `json:"product,omitempty"`
	InstallationID string         `json:"installation_id,omitempty"`
	Signature      FleetSignature `json:"signature,omitempty"`

	// Expected and Absent are `fleet ls`'s: the roster names it, and no
	// target holds its row. A row the roster does not name is shown as
	// unexpected rather than dropped.
	Expected bool `json:"expected,omitempty"`
	Absent   bool `json:"absent,omitempty"`

	// Published is the newest complete pair on the target, zero when none.
	Published int64 `json:"published,omitempty"`

	// Sync is the row's block, present only on a row this run read.
	Sync *domain.FleetSync `json:"sync,omitempty"`

	Problem string `json:"problem,omitempty"`
}

// StateList reads every row on a target, with the newest document published
// for each installation.
func StateList(ctx context.Context, d *Deps, opts StateListOptions) (StateReport, error) {
	fleet, err := FleetList(ctx, d, FleetListOptions{TargetOptions: opts.TargetOptions, Roster: opts.Roster, StaleAfter: -1})
	if err != nil {
		return StateReport{}, err
	}
	// The target may be a git repository (RFC 0069 decision 1).
	opts.Sync = true
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return StateReport{}, err
	}
	byName := map[string]ports.TargetRef{}
	for _, t := range targets {
		byName[t.String()] = t
		if domain.IsGitScheme(t.Scheme) {
			// Every state ref at once, in batches, rather than a fetch
			// per row (RFC 0069 decision 17); each row then reads its own.
			_, _ = d.Objects.ObjectKeys(ctx, t, "state")
		}
	}

	report := StateReport{Targets: fleet.Targets, Expected: fleet.Expected, Limitations: fleet.Limitations}
	for _, f := range fleet.Rows {
		row := StateRow{
			Target: f.Target, Product: f.Product, InstallationID: f.InstallationID,
			Signature: f.Signature, Expected: f.Expected, Absent: f.Absent, Problem: f.Problem,
		}
		if f.Row != nil {
			row.Sync = f.Row.Sync
		}
		if target, ok := byName[f.Target]; ok && f.Product != "" && f.InstallationID != "" {
			prefix := domain.DesiredStatePrefix(f.Product, f.InstallationID)
			if listed, err := d.Objects.ObjectKeys(ctx, target, strings.TrimSuffix(prefix, "/")); err == nil {
				row.Published, _ = newestCompletePair(prefix, listed)
			} else if row.Problem == "" {
				row.Problem = domain.BoundedText(domain.AsError(err).Message)
			}
		}
		report.Rows = append(report.Rows, row)
	}
	return report, nil
}

// StateFactsOptions are `state facts`'s.
type StateFactsOptions struct {
	TargetOptions

	Roster         domain.FleetRoster
	Product        string
	InstallationID string

	// Identity is the authority's age identity, which the facts are
	// encrypted to.
	Identity string
}

// StateFactsReport is an installation's facts, after every check decision 28
// asks, and the `--json` shape.
type StateFactsReport struct {
	Target         string `json:"target"`
	Product        string `json:"product"`
	InstallationID string `json:"installation_id"`
	Digest         string `json:"digest"`
	Facts          string `json:"facts"`

	// RowPublishedAt is when the row the facts were checked against was
	// published, and Stale says it is older than a day. A bucket writer can
	// put back an older row with the facts it named, which every check
	// passes; its age is what shows it.
	RowPublishedAt domain.Time `json:"row_published_at"`
	Stale          bool        `json:"stale,omitempty"`
}

// factsReads is how many times `state facts` reads a row and the facts pair
// beside it before it believes they disagree, and factsBackoff the wait before
// the second read, doubled before each after it. An authority reads every
// machine on a round, so a pair that is really wrong costs it 300ms, no more.
const (
	factsReads   = 3
	factsBackoff = 100 * time.Millisecond
)

// StateFacts reads an installation's facts (RFC 0057 §5.11). They are used
// only when their digest is the one the newest verified row names, their
// signature verifies against the key the roster lists, and its trusted
// comment names the installation (decision 28): an older pair a bucket writer
// put back, and facts somebody encrypted to the authority's recipient, are
// both refused before anything is decrypted, and nothing is printed.
//
// The machine writes the pair and then its row as separate objects, so a read
// that lands part way through a publish sees them torn, and read again they
// are whole (#561). A refusal is reported only when it holds on every read.
func StateFacts(ctx context.Context, d *Deps, opts StateFactsOptions) (StateFactsReport, error) {
	report := StateFactsReport{Product: opts.Product, InstallationID: opts.InstallationID}
	checker, ok := d.Checker.(ports.CommentChecker)
	if d.Objects == nil || !ok {
		return report, domain.Internal(nil, "state facts needs a target registry and a signature checker")
	}
	entry, listed := opts.Roster.Entry(opts.Product, opts.InstallationID)
	switch {
	case opts.URL == "":
		return report, domain.Usage("state facts needs --target")
	case !opts.Roster.Given():
		return report, domain.Usage("state facts needs --expect, the roster").
			WithHint("facts are read only from a machine whose row verifies against the key the roster lists")
	case !listed:
		return report, domain.Usage("the roster does not list %s %s", opts.Product, opts.InstallationID)
	case entry.MinisignKey() == "":
		return report, domain.Usage("the roster lists %s %s without a key", opts.Product, opts.InstallationID)
	case opts.Identity == "":
		return report, domain.Usage("state facts needs --identity, the authority's age identity")
	}
	// The target may be a git repository (RFC 0069 decision 1).
	opts.Sync = true
	targets, err := d.targetsFor(ctx, opts.TargetOptions)
	if err != nil {
		return report, err
	}
	target := targets[0]
	report.Target = target.String()

	var (
		row    domain.FleetRow
		sealed []byte
		torn   bool
	)
	for read, wait := 1, factsBackoff; ; read, wait = read+1, wait*2 {
		row, sealed, torn, err = d.readFacts(ctx, target, checker, entry, opts, torn)
		if !torn || read == factsReads {
			break
		}
		if err := d.sleep(ctx, wait); err != nil {
			return report, err
		}
	}
	if err != nil {
		return report, err
	}
	report.RowPublishedAt = row.PublishedAt
	report.Stale = row.Stale(d.now(), DefaultFleetStaleAfter)
	report.Digest = row.FactsDigest

	var plain bytes.Buffer
	if err := agecrypt.Decrypt(&plain, bytes.NewReader(sealed), opts.Identity); err != nil {
		return report, err
	}
	report.Facts = plain.String()
	return report, nil
}

// readFacts reads an installation's verified row and the facts pair beside
// it, once. torn says the pair does not check out against the row, which is
// also how a publish part way looks; any other error is final.
//
// publishing says the read before this one was torn, so a publish may be
// under way. It writes the row and then the row's signature, so a row that
// does not verify is then torn the same way.
//
// The digest is checked first. Ciphertext that is not the one the row names
// is out of step with it, and its signature says nothing either way: the
// signature read beside it may be the one before or after it. Only the
// ciphertext the row names, failing its signature, is a signature problem.
//
// The post-quantum set beside the facts is judged against the roster entry's
// keys, as the row's is. It carries no installation of its own: the row the
// roster verified names the facts' digest, and that binds them (RFC 0078
// decision 19, D2).
func (d *Deps) readFacts(
	ctx context.Context, target ports.TargetRef, checker ports.CommentChecker, entry domain.FleetRosterEntry,
	opts StateFactsOptions, publishing bool,
) (row domain.FleetRow, sealed []byte, torn bool, err error) {
	row, err = d.verifiedRow(ctx, target, opts.Roster, opts.Product, opts.InstallationID)
	if err != nil {
		return row, nil, publishing, err
	}
	if row.FactsDigest == "" {
		hint := "its machine sets no sync.recipient, or its release publishes no facts"
		if row.FactsProblem != "" {
			hint = "its latest facts run: " + row.FactsProblem
		}
		return row, nil, false, domain.Usage("the row of %s %s names no facts", opts.Product, opts.InstallationID).
			WithHint("%s", hint)
	}

	docKey, sigKey, err := domain.FactsKeys(opts.Product, opts.InstallationID)
	if err != nil {
		return row, nil, false, err
	}
	sig, err := d.Objects.GetObject(ctx, target, sigKey)
	if err == nil {
		sealed, err = d.Objects.GetObject(ctx, target, docKey)
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return row, nil, false, domain.Usage("no facts are published beside the row of %s %s",
			opts.Product, opts.InstallationID)
	case err != nil:
		return row, nil, false, err
	}
	if sum := sha256.Sum256(sealed); "sha256:"+hex.EncodeToString(sum[:]) != row.FactsDigest {
		return row, nil, true, domain.Usage("the facts beside the row of %s %s are not the ones its row names",
			opts.Product, opts.InstallationID).
			WithHint("an older pair was put back, or somebody other than the machine wrote them, " +
				"as anyone who knows the authority's recipient can; the machine's next publish writes both")
	}
	comment, verified := checker.CheckComment(sealed, sig, entry.MinisignKey())
	if !verified || comment != domain.FactsComment(opts.Product, opts.InstallationID) {
		return row, nil, true, domain.Usage("the facts beside the row of %s %s are not signed by the key the roster lists for it",
			opts.Product, opts.InstallationID).
			WithHint("they are the ones its row names, and their signature is not the machine's for this installation")
	}

	set, err := d.Objects.GetObject(ctx, target, docKey+ports.SignaturesExt)
	present := err == nil
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return row, nil, false, err
	}
	if _, refused, why := d.judgeRosterSet(domain.FactsFileName+ports.SignaturesExt, domain.PurposeFacts,
		sealed, set, present, entry); refused != "" {
		return row, nil, true, domain.Usage("the facts beside the row of %s %s are refused: %s",
			opts.Product, opts.InstallationID, why).
			WithHint("they are the ones its row names, and their post-quantum signatures are not " +
				"by the keys the roster lists for it")
	}
	return row, sealed, false, nil
}

// recipientUsage turns a recipient the validator refused into a usage error,
// in the validator's own words: they never quote a private key, and the
// operator's input may be one.
func recipientUsage(err error) error {
	refused := domain.AsError(err)
	return domain.Usage("%s", refused.Message).WithHint("%s", refused.Hint)
}
