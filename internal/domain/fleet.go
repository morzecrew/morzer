package domain

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

// A fleet row is what one installation says about itself, published at a stable
// key so somebody with twelve machines can read twelve rows (RFC 0026).
//
// It is deliberately a *row* and not a record. An attestation says what an
// operation did and is signed evidence for an auditor; a support bundle is
// everything about one machine for a vendor reading a ticket. This is neither:
// it is the line an operator wants on a screen -- what version, is it up, when
// did it last do anything -- and every field it does not carry is a field that
// cannot leak from twelve machines into one shared bucket.
//
// What that rules out, in the same allowlist spirit RFC 0015 established and
// 0024 applied one level up: no parameter values, no hostnames, no logs, no
// configuration content. The drift indicator is a *count* rather than a diff
// for exactly this reason -- "three targets differ" is the signal, and the
// three files are on the machine for somebody who is allowed to look.

const (
	// FleetSchemaVersion versions this payload.
	//
	// In the document rather than inferred from its shape. A reader that
	// meets a version it does not know reports a row carrying that problem
	// (RFC 0026 decision 4), and it cannot say that about a document which
	// does not state its version -- it would have to guess from the fields
	// present, which is indistinguishable from a truncated write.
	//
	// 3 added `staged` and `sync.pending` (RFC 0058), so a schema 2 reader
	// refuses a row from a manager that has them, as it should: the authority
	// reading the fleet is upgraded first. 4 added the `backup` block
	// (RFC 0061), under the same rule. 5 added `sync.last_fetch.proxy`
	// (RFC 0066), the position of the proxy that carried the last fetch,
	// and `fleet_schedule` and `sync.interval` (#470); one release's
	// fields share its bump. 6 added `sync.last_hint` and `sync.hint_state`
	// (#482), and `sync.release` (RFC 0068). 7 added `fleet_interval`,
	// `sync.hint_interval` and `sync.intervals` (RFC 0070 decision 21).
	// 8 added `backup.attestations` (RFC 0082 decision 15), which needs
	// it for nothing, and an `age_recipient` a hybrid key fills, bounded at
	// MaxAgeRecipient rather than cut to MaxAttestedText (RFC 0077 P1).
	// 9 added `signing_keys`, the machine's key of each suite (RFC 0078
	// decision 48), written only for an authority that states 9
	// (FleetSetsSchema), and `sync.authority_keys`, the suites
	// sync.authority pins, by key id (#774). 10 moved the row's keys into
	// an identity object beside it, which the row names by
	// `identity_digest` (#722), and added `heartbeat` (#723): written only
	// for an authority that states 10, whose manager reads both and leaves
	// the object out of its rows. 11 added `sync.manager` (spec 0089 row 11),
	// written only for an authority that states 11.
	//
	// From 7 on, each bump also adds its fields to fleetSchemaFields,
	// saying which need it, so a machine writes the schema before it for
	// an authority that reads no newer (#551).
	FleetSchemaVersion = 11

	// FleetReadSchema is the newest fleet row schema this manager reads,
	// and states in the documents it publishes (#551). It runs a release
	// ahead of FleetSchemaVersion when a schema's writer waits for its
	// reader to ship first (RFC 0076 decision 2), as 9 did in 0.25 and 10
	// in 0.26. 11 is that rule's one exception, read and written from 0.31
	// (spec 0089 row 24).
	FleetReadSchema = 11

	// FleetSetsSchema is the schema an authority's applied document must
	// state before a machine writes a row of it, or a set beside its row or
	// its facts (RFC 0078 decision 47): an authority that states less, or
	// nothing, may run a manager that lists a set as a broken row. Short of
	// it, a row is written in the schema before.
	FleetSetsSchema = 9

	// FleetIdentitySchema is the first schema whose row carries its keys in
	// an identity object beside it rather than in itself (#722).
	FleetIdentitySchema = 10

	// FleetPrefix is the key namespace rows live under on a target.
	//
	// Beside `attestations` and beside the backups, and invisible to both:
	// `backup list` reports a directory only when it holds a backup.json,
	// and retention removes only ids that listing produced.
	FleetPrefix = "fleet"

	// FleetFileName is the row itself, at the end of the key.
	FleetFileName = "status.json"
)

// FleetBound is what a row proves, and -- the part that matters -- what it does
// not.
//
// A field in every document, for the reason RFC 0025 made AttestationBound one:
// the reader who most needs the bound is the one who found the file without the
// documentation. Here it carries a specific warning that no other artifact in
// this project needs.
//
// **The key named in a row does not authenticate the row.** Rows from many
// machines share one bucket, and every one of those machines holds a valid
// signing key of its own. A machine that overwrites its neighbour's row
// rewrites the payload, the embedded public key and the signature together, and
// the result verifies perfectly against itself. So a verifier anchored in the
// row authenticates nothing at all against the one attacker this design has --
// which is why the anchor is a roster the reader maintains, and why the
// document says so out loud rather than leaving it to whoever wrote the reader.
const FleetBound = "This row is what one installation said about itself when it published. " +
	"The signing key named here is part of that claim, so a signature checked against it " +
	"proves only that these bytes and this key were published together -- not who published " +
	"them. Anchor verification in a roster you maintain, or treat the row as unauthenticated."

// FleetRow is the published payload.
type FleetRow struct {
	Schema int    `json:"schema"`
	Bound  string `json:"bound"`

	Product        string `json:"product"`
	InstallationID string `json:"installation_id"`

	// Mode is empty on a production machine, and present on a sandbox --
	// which is the field somebody scanning twelve rows for "why is that one
	// weird" reads first.
	Mode Mode `json:"mode,omitempty"`

	// Version is the release currently installed, empty when none is.
	Version string `json:"version,omitempty"`

	// Staged is the release the channel staged and this installation has
	// not installed, empty when none is. It tells an authority that a
	// document naming that release's managed names will be taken (RFC 0058
	// §5.4). Schema 3.
	Staged string `json:"staged,omitempty"`

	ManagerVersion string `json:"manager_version,omitempty"`

	Health FleetHealth `json:"health"`
	Drift  FleetDrift  `json:"drift"`

	// LastOperation is what this installation last did, nil when it has
	// never finished one.
	LastOperation *FleetOperation `json:"last_operation,omitempty"`

	// SigningKey is the public half, carried so an operator reading one
	// machine's row can compare a fingerprint against what
	// `morzer installation describe` printed on the machine itself.
	//
	// Never the trust anchor. See FleetBound.
	SigningKey string `json:"signing_key,omitempty"`

	// SigningKeys is the public half of each key the machine signs with,
	// one per suite, typed, beside SigningKey's minisign line, which a
	// schema 8 reader shows. Display only, like SigningKey. Schema 9.
	SigningKeys []string `json:"signing_keys,omitempty"`

	// IdentityDigest is the sha256 of the identity object beside this row,
	// which carries SigningKey, SigningKeys and AgeRecipient in its place,
	// so a row that is re-sent unchanged does not re-send its keys (#722).
	// A reader fills those fields from the object, and reads the row only
	// with it. Schema 10.
	IdentityDigest string `json:"identity_digest,omitempty"`

	// AgeRecipient is this machine's age public key, which an authority
	// encrypts its desired-state documents to (RFC 0057 §5.4). Schema 2.
	// Trusted only as far as the row is: through the roster's key for
	// this installation, never through the row's own SigningKey. Bounded
	// at MaxAgeRecipient from schema 8, so a hybrid key is read whole.
	AgeRecipient string `json:"age_recipient,omitempty"`

	// Sync is what this installation did with an authority's documents
	// (RFC 0057 §5.9), absent when it follows none. Schema 2.
	Sync *FleetSync `json:"sync,omitempty"`

	// FactsDigest is the sha256 of the facts ciphertext published beside
	// this row, which an authority uses only when it is this digest
	// (decision 28), and FactsProblem why the latest facts run did not
	// replace them, as a class. Schema 2.
	FactsDigest  string `json:"facts_digest,omitempty"`
	FactsProblem string `json:"facts_problem,omitempty"`

	// Backup is where this installation's backups are, nil only on a row
	// from a manager before schema 4. Schema 4.
	Backup *FleetBackup `json:"backup,omitempty"`

	// FleetSchedule is the calendar expression the fleet timer runs on, the
	// default included, so an authority can tell how often this row and its
	// facts are refreshed (#470). Schema 5.
	FleetSchedule string `json:"fleet_schedule,omitempty"`

	// FleetInterval is the fleet timer's period when it runs on one, in
	// place of FleetSchedule: never both (RFC 0070 decision 21). The one in
	// force, a document's included. Schema 7.
	FleetInterval string `json:"fleet_interval,omitempty"`

	// Heartbeat is the longest the machine leaves this row unchanged on a
	// target, as a Go duration: it re-sends a row nothing in which changed
	// at the last run before the heartbeat passes (#723). A reader calls the
	// row stale only once it is older than this too. Schema 10.
	Heartbeat string `json:"heartbeat,omitempty"`

	// PublishedAt is when this row was written, and it is what stops an
	// older row from silently becoming current.
	//
	// The key is stable and the write replaces in place, so two publishers
	// racing -- a timer and an operator's `fleet publish`, or a slow
	// machine and a fast one -- would otherwise leave whichever finished
	// last in place regardless of which observed the newer state.
	PublishedAt Time `json:"published_at"`
}

// FleetSync is the row's view of an installation's sync: serials, steps,
// classes and names, and never a refusal's text, which can quote a parameter
// value (RFC 0057 decision 23).
type FleetSync struct {
	Enabled        bool               `json:"enabled"`
	AuthorityKeyID string             `json:"authority_key_id,omitempty"`
	Applied        *FleetSyncDocument `json:"applied,omitempty"`
	Refused        *FleetSyncDocument `json:"refused,omitempty"`
	LastFetch      *SyncFetch         `json:"last_fetch,omitempty"`

	// AuthorityKeys is each suite sync.authority pins, by key id and never
	// the key, so an authority that signs with several can tell which
	// machines check each (#774). Schema 9.
	AuthorityKeys []FleetAuthorityKey `json:"authority_keys,omitempty"`

	// Interval is how often the machine fetches a document, as a Go
	// duration: the effective `sync.interval`, the default included
	// (#470). Schema 5.
	Interval string `json:"interval,omitempty"`

	// Pending names the parameters a document gave the staged release that
	// wait for the update, never a value (RFC 0058 decision 9). Schema 3.
	Pending []string `json:"pending,omitempty"`

	// LastHint is when the hint's set of strings last changed, and
	// HintState whether it is read, unreadable or off (#482). Never the
	// hint's DNS name, as a proxy's address is withheld (#472), nor its
	// strings. Schema 6.
	LastHint  Time   `json:"last_hint,omitzero"`
	HintState string `json:"hint_state,omitempty"`

	// Release is what became of the release the applied document named,
	// or of its hold (RFC 0068 decision 18). Never a refusal's text nor a
	// release's notes. Schema 6.
	Release *FleetSyncRelease `json:"release,omitempty"`

	// HintInterval is how often the hint is read, the interval in force,
	// while a hint is set. Schema 7.
	HintInterval string `json:"hint_interval,omitempty"`

	// Intervals is what became of the applied document's `sync` and
	// `fleet` sections (RFC 0070 §5.7), absent when it had neither or once
	// they lapsed. Never a value the authority sent: only Interval,
	// HintInterval and the row's FleetInterval, which are in force.
	// Schema 7.
	Intervals *FleetSyncIntervals `json:"intervals,omitempty"`

	// Manager is what became of the morzer a document named (spec 0089
	// §5.5), never a refusal's text. Schema 11.
	Manager *FleetSyncManager `json:"manager,omitempty"`
}

// FleetSyncManager is a named morzer as the row reports it.
type FleetSyncManager struct {
	Version string `json:"version"`
	Serial  int64  `json:"serial"`
	State   string `json:"state"`
	Class   string `json:"class,omitempty"`
	Cause   string `json:"cause,omitempty"`
	At      Time   `json:"at"`
}

// FleetAuthorityKey is one key sync.authority pins: its suite and its id.
type FleetAuthorityKey struct {
	Suite string `json:"suite"`
	KeyID string `json:"key_id"`
}

// fleetAuthorityKeys names each key that parses by its suite and id.
func fleetAuthorityKeys(keys AuthorityKeys) []FleetAuthorityKey {
	var out []FleetAuthorityKey
	for _, line := range keys {
		if k, err := ParsePublicKey(line); err == nil && k.ID() != "" {
			out = append(out, FleetAuthorityKey{Suite: string(k.Suite), KeyID: k.ID()})
		}
	}
	return out
}

// boundedAuthorityKeys keeps the first key of each suite this manager knows,
// its id bounded, so a row read back lists no more than there are suites.
func boundedAuthorityKeys(keys []FleetAuthorityKey) []FleetAuthorityKey {
	var out []FleetAuthorityKey
	seen := map[string]bool{}
	for _, k := range keys {
		if _, known := publicKeySize[SignatureSuite(k.Suite)]; !known || seen[k.Suite] {
			continue
		}
		seen[k.Suite] = true
		out = append(out, FleetAuthorityKey{Suite: k.Suite, KeyID: boundedText(k.KeyID)})
	}
	return out
}

// FleetSyncIntervals is a document's intervals as the row reports them:
// applied or refused, why, which fields it set, and which it held to a
// bound, by name.
type FleetSyncIntervals struct {
	State   string          `json:"state"`
	Class   string          `json:"class,omitempty"`
	Names   []string        `json:"names,omitempty"`
	Clamped []IntervalClamp `json:"clamped,omitempty"`
	At      Time            `json:"at"`
}

// IntervalClamp is one field a document's value was held to a bound of.
type IntervalClamp struct {
	Name  string `json:"name"`
	Bound string `json:"bound"`
}

// IntervalsVerdict is the applied document's intervals as the row, `sync
// status` and `sync now` report them, built field by field from the record
// and the bounds as they stand, nil when the record is empty.
func (i Installation) IntervalsVerdict() *FleetSyncIntervals {
	r := i.Sync.Intervals
	if r == nil {
		return nil
	}
	out := &FleetSyncIntervals{State: r.State, Class: r.Class, At: r.At}
	for _, f := range []struct{ name, asked string }{
		{syncIntervalName, r.Interval}, {syncHintIntervalName, r.HintInterval}, {fleetIntervalName, r.FleetInterval},
	} {
		if f.asked != "" {
			out.Names = append(out.Names, f.name)
		}
	}
	for _, in := range i.IntervalsInForce() {
		if in.Document && in.Bound != "" {
			out.Clamped = append(out.Clamped, IntervalClamp{Name: in.Name, Bound: in.Bound})
		}
	}
	return out
}

// FleetSyncRelease is a named release as the row reports it.
type FleetSyncRelease struct {
	Version string `json:"version,omitempty"`
	Hold    bool   `json:"hold,omitempty"`
	State   string `json:"state"`
	Class   string `json:"class,omitempty"`
	Cause   string `json:"cause,omitempty"`
	At      Time   `json:"at"`
}

// FleetSyncDocument is one document as the row reports it.
type FleetSyncDocument struct {
	Serial    int64    `json:"serial"`
	At        Time     `json:"at"`
	ExpiresAt Time     `json:"expires_at,omitzero"`
	Step      string   `json:"step,omitempty"`
	Class     string   `json:"class,omitempty"`
	Names     []string `json:"names,omitempty"`
}

// maxFleetSyncNames bounds the names a refusal lists in a row. A document is
// the authority's, and the row is read in a terminal.
const maxFleetSyncNames = 32

// maxIntervalNames is how many fields a document's intervals name at most.
const maxIntervalNames = 3

// fleetSync is the block built field by field from what state records, so a
// field added there reaches the row only by being named here.
func fleetSync(inst Installation) *FleetSync {
	c, pending := inst.Sync, inst.Pending
	if c.Target == "" && len(c.Authority) == 0 {
		return nil
	}
	doc := func(d *SyncDocument) *FleetSyncDocument {
		if d == nil {
			return nil
		}
		return &FleetSyncDocument{
			Serial: d.Serial, At: d.At, ExpiresAt: d.ExpiresAt,
			Step: d.Step, Class: d.Class, Names: d.Names,
		}
	}
	out := &FleetSync{
		Enabled: c.Enabled, AuthorityKeyID: c.Authority.KeyID(), AuthorityKeys: fleetAuthorityKeys(c.Authority),
		Applied: doc(c.Applied), Refused: doc(c.Refused),
		// As the timer runs it: both back ends render whole seconds (#473).
		Interval:  c.SyncInterval().Truncate(time.Second).String(),
		HintState: HintOff,
	}
	if c.Hint != "" {
		out.HintState = ""
		out.HintInterval = c.SyncHintInterval().Truncate(time.Second).String()
		if c.HintSeen != nil {
			out.LastHint, out.HintState = c.HintSeen.Changed, c.HintSeen.State
		}
	}
	if c.LastFetch != nil {
		fetch := *c.LastFetch
		out.LastFetch = &fetch
	}
	if pending != nil {
		out.Pending = slices.Sorted(maps.Keys(pending.Parameters))
	}
	if r := c.Release; r != nil {
		out.Release = &FleetSyncRelease{
			Version: r.Version, Hold: r.Hold, State: r.State, Class: r.Class, Cause: r.Cause, At: r.At,
		}
	}
	if m := c.Manager; m != nil {
		out.Manager = &FleetSyncManager{
			Version: m.Version, Serial: m.Serial, State: m.State, Class: m.Class, Cause: m.Cause, At: m.At,
		}
	}
	out.Intervals = inst.IntervalsVerdict()
	return out.bounded()
}

// bounded is the block with its text made safe to render, detached from the
// one it was built from.
func (s *FleetSync) bounded() *FleetSync {
	if s == nil {
		return nil
	}
	out := *s
	out.AuthorityKeyID = boundedText(out.AuthorityKeyID)
	out.AuthorityKeys = boundedAuthorityKeys(out.AuthorityKeys)
	out.Interval = boundedText(out.Interval)
	out.HintState = boundedText(out.HintState)
	out.HintInterval = boundedText(out.HintInterval)
	if v := out.Intervals; v != nil {
		b := FleetSyncIntervals{State: boundedText(v.State), Class: boundedText(v.Class), At: v.At}
		// Three fields at most, and a row read from elsewhere may say more.
		for _, name := range v.Names[:min(len(v.Names), maxIntervalNames)] {
			b.Names = append(b.Names, boundedText(name))
		}
		for _, c := range v.Clamped[:min(len(v.Clamped), maxIntervalNames)] {
			b.Clamped = append(b.Clamped, IntervalClamp{Name: boundedText(c.Name), Bound: boundedText(c.Bound)})
		}
		out.Intervals = &b
	}
	if r := out.Release; r != nil {
		b := *r
		b.Version, b.State = boundedText(b.Version), boundedText(b.State)
		b.Class, b.Cause = boundedText(b.Class), boundedText(b.Cause)
		out.Release = &b
	}
	if m := out.Manager; m != nil {
		b := *m
		b.Version, b.State = boundedText(b.Version), boundedText(b.State)
		b.Class, b.Cause = boundedText(b.Class), boundedText(b.Cause)
		out.Manager = &b
	}
	doc := func(d *FleetSyncDocument) *FleetSyncDocument {
		if d == nil {
			return nil
		}
		b := *d
		b.Step, b.Class = boundedText(b.Step), boundedText(b.Class)
		b.Names = nil
		for _, name := range d.Names[:min(len(d.Names), maxFleetSyncNames)] {
			b.Names = append(b.Names, boundedText(name))
		}
		return &b
	}
	out.Applied, out.Refused = doc(s.Applied), doc(s.Refused)
	out.Pending = nil
	for _, name := range s.Pending[:min(len(s.Pending), maxFleetSyncNames)] {
		out.Pending = append(out.Pending, boundedText(name))
	}
	if s.LastFetch != nil {
		fetch := *s.LastFetch
		fetch.Result = SyncOutcome(boundedText(string(fetch.Result)))
		out.LastFetch = &fetch
	}
	return &out
}

// FleetHealth is what the runtime said, or that it did not answer.
type FleetHealth struct {
	// Services and Running are pointers, and it is the same lesson `ls`
	// learned about its unit count: a count has no way to spell "I could
	// not look", and zero is a real answer -- a deployment with nothing
	// running is exactly the machine somebody is scanning for. Reporting
	// 0 of 0 for a daemon that refused the connection would make the most
	// alarming row in a fleet indistinguishable from the most boring one.
	Services *int `json:"services"`
	Running  *int `json:"running"`

	// Attention is how many operations hold the next one back, as `status`
	// lists them: flagged requires-manual-intervention, left running by a
	// process that died, or interrupted past their point of no return. Read
	// from state files, so it is answerable on a machine whose runtime is
	// down -- which is the machine most likely to have one.
	Attention int `json:"attention"`

	// Problem is why the runtime could not be asked, when it could not.
	// **This is a feature of the row, not a defect in it**: RFC 0026
	// decision 8 turns on `ls` needing no Docker call, precisely so that a
	// publisher can report the case where the runtime is what is broken.
	Problem string `json:"problem,omitempty"`
}

// FleetBackup is the row's view of this installation's backups (RFC 0061
// §5.1), built from local state at publish time.
//
// Counts, times and booleans only (decision 5): never a target's URL, name or
// listing. A URL can carry credentials, and every machine sharing the bucket
// reads this row.
type FleetBackup struct {
	// Targets is how many backup targets the installation configures.
	Targets int `json:"targets"`

	// LastAt is when the newest backup was taken, nil when there is none or
	// the backups could not be listed.
	LastAt *Time `json:"last_at,omitempty"`

	// PushedAt is, of the newest backup each configured target took, the
	// time of the oldest, so every target holds a backup at least that new
	// (§5.2). Nil when a configured target has taken none. Equal to LastAt,
	// the newest backup is on every target; older, it says how far the
	// furthest-behind target lags.
	PushedAt *Time `json:"pushed_at,omitempty"`

	// RecoveryRecipient is whether the secret store has a recipient of kind
	// recovery, nil when the store could not be read: false would say no
	// recovery key exists when nobody looked.
	RecoveryRecipient *bool `json:"recovery_recipient,omitempty"`

	// Scheduled is set, to false, only when `backup.scheduled` is off: the
	// machine is backed up at the storage layer, and its backups have not
	// stopped (decision 6).
	Scheduled *bool `json:"scheduled,omitempty"`

	// Expected is whether the installed release declares
	// `backup.off_machine: expected` (decision 9), so an authority with
	// several products can flag a machine without reading each manifest.
	// Absent with a Problem when the release could not be read.
	Expected bool `json:"expected,omitempty"`

	// Problem is why the release, the backups, the push record or the
	// recipients could not be read, when one could not (decision 7).
	Problem string `json:"problem,omitempty"`

	// Attestations is how many statements this installation keeps, so an
	// authority can find the machines whose statements pile up (RFC 0082
	// decision 14). Absent from an older manager's row, or one written in
	// schema 7 or older.
	Attestations *FleetAttestations `json:"attestations,omitempty"`
}

// FleetAttestations is the installation's two attestation bounds: each the
// count, or null when unset, which keeps everything. Never omitted, so a
// reader tells unset from absent. Counts only, under RFC 0061 decision 5: never
// a target, and never how many statements are held.
type FleetAttestations struct {
	// Kept is retention.attestations, on this machine.
	Kept *int `json:"kept"`

	// KeptRemote is retention.attestations_remote, on each backup target.
	KeptRemote *int `json:"kept_remote"`
}

// FleetDrift says whether the files on disk still match what the release
// renders.
type FleetDrift struct {
	// Targets is how many configuration targets differ, nil when the
	// comparison could not be made -- no release installed, a template that
	// will not render, a parameter that will not resolve.
	//
	// A count and never the diff. The number is the signal an operator acts
	// on; the content is configuration, and configuration in a shared bucket
	// is the thing this payload exists not to be.
	Targets *int `json:"targets"`

	// Problem is why no comparison was made.
	Problem string `json:"problem,omitempty"`
}

// FleetOperation is the last thing this installation did.
type FleetOperation struct {
	ID      string `json:"id"`
	Kind    string `json:"kind"`
	Outcome string `json:"outcome"`
	At      Time   `json:"at"`
}

// FleetRowInputs is everything a row is built from.
//
// A struct rather than a parameter list, for the reason AttestationInputs is
// one: these are almost all strings, and a mis-ordered argument would compile.
type FleetRowInputs struct {
	Installation   Installation
	Version        string
	Staged         string
	ManagerVersion string
	Health         FleetHealth
	Drift          FleetDrift
	LastOperation  *FleetOperation
	AgeRecipient   string
	FactsDigest    string
	Backup         *FleetBackup
	PublishedAt    Time
}

// NewFleetRow builds the payload.
//
// Pure, like Attest: it takes values and returns one, so the shape of the
// document is testable without a machine, a key or a target -- and the signing,
// which needs all three, sits outside it.
//
// Every free-text field is bounded on the way in. The last operation's kind and
// outcome are the manager's own words today, and "today" is the whole argument
// against trusting that: this document goes to a bucket several machines write
// to, and a reader meets it in a terminal or a web view.
func NewFleetRow(in FleetRowInputs) FleetRow {
	row := FleetRow{
		Schema:         FleetSchemaVersion,
		Bound:          FleetBound,
		Product:        in.Installation.Product,
		InstallationID: in.Installation.ID,
		Mode:           in.Installation.Mode,
		Version:        boundedText(in.Version),
		Staged:         boundedText(in.Staged),
		ManagerVersion: boundedText(in.ManagerVersion),
		// Bounded like the rest, and it is not the manager's own words
		// either: the public key is copied out of installation.yaml,
		// which an operator can hand-edit, and nothing between that file
		// and this row checks its shape -- FleetKey validates the product
		// and the id, and Validate only checks fields are non-empty.
		SigningKey:   boundedText(in.Installation.Signing.PublicKey),
		SigningKeys:  boundedSigningKeys([]string{in.Installation.Signing.PublicKey, in.Installation.Signing.PQKey}),
		AgeRecipient: boundedTextN(in.AgeRecipient, MaxAgeRecipient),
		Sync:         fleetSync(in.Installation),
		FactsDigest:  boundedText(in.FactsDigest),
		PublishedAt:  in.PublishedAt,
	}
	// Only while the fleet timer is installed, which a configured target,
	// or a git sync.target (RFC 0069 decision 8), decides: a row published by
	// hand claims no cadence (#473). Bounded: it comes from
	// installation.yaml, which an operator can hand-edit.
	// The one the timer runs on, never both (RFC 0070 decision 21): an
	// interval in force, a document's included, or the calendar.
	if in.Installation.FleetTimerExists() {
		if every := in.Installation.FleetIntervalInForce().Value; every > 0 {
			row.FleetInterval = every.String()
			if beat := in.Installation.FleetHeartbeatInForce(); beat > 0 {
				row.Heartbeat = beat.String()
			}
		} else {
			row.FleetSchedule = boundedText(in.Installation.Policy.EffectiveFleetSchedule())
		}
	}
	if f := in.Installation.Sync.Facts; f != nil {
		row.FactsProblem = boundedText(f.Problem)
	}

	row.Health = FleetHealth{
		Services:  copyCount(in.Health.Services),
		Running:   copyCount(in.Health.Running),
		Attention: in.Health.Attention,
		Problem:   boundedText(in.Health.Problem),
	}
	row.Drift = FleetDrift{
		Targets: copyCount(in.Drift.Targets),
		Problem: boundedText(in.Drift.Problem),
	}
	row.Backup = in.Backup.copied()

	if op := in.LastOperation; op != nil {
		row.LastOperation = &FleetOperation{
			ID:      boundedText(op.ID),
			Kind:    boundedText(op.Kind),
			Outcome: boundedText(op.Outcome),
			At:      op.At,
		}
	}
	// In the schema the authority reads, when nothing here needs a newer
	// one (#551), and never FleetSetsSchema or later for an authority that
	// does not state it.
	stated := in.Installation.Sync.AuthorityFleetSchema()
	if stated < FleetSetsSchema {
		row, _ = row.InSchema(FleetSetsSchema - 1)
	}
	row, _ = row.InSchema(stated)
	return row
}

// fleetSchemaField is one field a fleet row schema added.
type fleetSchemaField struct {
	name string

	// needs is whether a value in the field keeps the row at its schema.
	// A field that does not is left out of an older row, as the manager
	// that wrote that schema left it out.
	needs bool

	// clear removes the field from a row and reports whether it held a
	// value.
	clear func(*FleetRow) bool
}

// fleetSchemaFields is what each schema from 7 on added, so a machine can
// write its row in the older schema its authority reads (#551). Every bump
// adds its entry. A field that needs its schema must be built from the
// installation or the machine's age recipient: `sync status` and `doctor`
// judge the row built from those alone, and report what a publish writes only
// while that holds. A machine writes no schema older than the one before the
// first entry.
var fleetSchemaFields = map[int][]fleetSchemaField{
	7: {
		// No schema 6 field says the timer runs on an interval, and a row
		// without either says nothing about its cadence (#473).
		{name: "fleet_interval", needs: true, clear: func(r *FleetRow) bool {
			had := r.FleetInterval != ""
			r.FleetInterval = ""
			return had
		}},
		{name: "sync.intervals", needs: true, clear: func(r *FleetRow) bool {
			if r.Sync == nil || r.Sync.Intervals == nil {
				return false
			}
			r.Sync.Intervals = nil
			return true
		}},
		// sync.hint_interval was a setting before the row reported it,
		// and a document's in force sets sync.intervals.
		{name: "sync.hint_interval", clear: func(r *FleetRow) bool {
			if r.Sync == nil || r.Sync.HintInterval == "" {
				return false
			}
			r.Sync.HintInterval = ""
			return true
		}},
	},
	8: {
		// Reported, never relied on: an authority reading 7 finds the
		// machines whose statements pile up some other way.
		{name: "backup.attestations", clear: func(r *FleetRow) bool {
			if r.Backup == nil || r.Backup.Attestations == nil {
				return false
			}
			r.Backup.Attestations = nil
			return true
		}},
		// A recipient longer than schema 7 reads whole, which a hybrid key
		// is and an X25519 key is not: an authority reading 7 would cut it
		// to a key nobody can encrypt to, so the row stays at 8 and is
		// refused by version (RFC 0077 decision 23). Judged by length, since
		// the domain tells no suites apart (decision 24).
		{name: "age_recipient", needs: true, clear: func(r *FleetRow) bool {
			if len(r.AgeRecipient) <= MaxAttestedText {
				return false
			}
			r.AgeRecipient = ""
			return true
		}},
	},
	9: {
		// Display only: signing_key still carries the minisign line a
		// schema 8 reader shows.
		{name: "signing_keys", clear: func(r *FleetRow) bool {
			had := len(r.SigningKeys) > 0
			r.SigningKeys = nil
			return had
		}},
		// Display only: authority_key_id still names the minisign key.
		{name: "sync.authority_keys", clear: func(r *FleetRow) bool {
			if r.Sync == nil || len(r.Sync.AuthorityKeys) == 0 {
				return false
			}
			r.Sync.AuthorityKeys = nil
			return true
		}},
	},
	10: {
		// A row of 9 or older is written at every run, as its readers
		// judge it by the interval. Its keys stay in it: the identity
		// object is there from schema 10 on (FleetRow.WithIdentity).
		{name: "heartbeat", clear: func(r *FleetRow) bool {
			had := r.Heartbeat != ""
			r.Heartbeat = ""
			return had
		}},
	},
	11: {
		// Reported, never relied on: manager_version still says which
		// morzer the machine runs.
		{name: "sync.manager", clear: func(r *FleetRow) bool {
			if r.Sync == nil || r.Sync.Manager == nil {
				return false
			}
			r.Sync.Manager = nil
			return true
		}},
	},
}

// FleetSchemaNeed is a field that keeps a row newer than its authority reads:
// Field needs Schema. Without a Field, this manager writes no schema older
// than Schema.
type FleetSchemaNeed struct {
	Field  string `json:"field,omitempty"`
	Schema int    `json:"schema"`
}

// InSchema is the row as an older schema writes it, when nothing in it needs a
// newer one; otherwise the row as it is, with what does. A schema of zero, or
// one no older than the row's, is the row as it is.
func (r FleetRow) InSchema(schema int) (FleetRow, []FleetSchemaNeed) {
	if schema <= 0 || schema >= r.Schema {
		return r, nil
	}
	out := r
	if r.Sync != nil {
		s := *r.Sync
		out.Sync = &s
	}
	if r.Backup != nil {
		b := *r.Backup
		out.Backup = &b
	}
	var needs []FleetSchemaNeed
	for v := r.Schema; v > schema; v-- {
		fields, known := fleetSchemaFields[v]
		if !known {
			needs = append(needs, FleetSchemaNeed{Schema: v})
			break
		}
		for _, f := range fields {
			if f.clear(&out) && f.needs {
				needs = append(needs, FleetSchemaNeed{Field: f.name, Schema: v})
			}
		}
	}
	if len(needs) > 0 {
		return r, needs
	}
	out.Schema = schema
	return out, nil
}

// FleetRowSchema is the schema an installation's row is written in for its
// authority, as `sync status` and `doctor` report it (#551).
type FleetRowSchema struct {
	// Authority is the newest schema the applied document says its
	// authority reads, zero when it says none.
	Authority int `json:"authority,omitempty"`
	Written   int `json:"written"`

	// Needs is what keeps the row newer than the authority reads.
	Needs []FleetSchemaNeed `json:"needs,omitempty"`
}

// FleetRowSchema judges the row built from the installation and the machine's
// age recipient, as a publish writes them: the recipient comes from the secret
// store, and a hybrid one needs schema 8.
func (i Installation) FleetRowSchema(ageRecipient string) FleetRowSchema {
	stated := i.Sync.AuthorityFleetSchema()
	row := NewFleetRow(FleetRowInputs{Installation: i, AgeRecipient: ageRecipient})
	_, needs := row.InSchema(stated)
	return FleetRowSchema{Authority: stated, Written: row.Schema, Needs: needs}
}

// Describe is the schema written, and why when the authority does not read it.
func (s FleetRowSchema) Describe() string {
	lines := s.Lines()
	if len(lines) == 1 {
		return lines[0]
	}
	return lines[0] + ": " + strings.Join(lines[1:], "; ")
}

// Lines is Describe a reason to a line, each short enough for the console's
// narrowest panel, which cuts what does not fit.
func (s FleetRowSchema) Lines() []string {
	switch {
	case s.Authority == 0:
		return []string{fmt.Sprintf("schema %d; no document says which schema the authority reads", s.Written)}
	case len(s.Needs) == 0:
		return []string{fmt.Sprintf("schema %d, which the authority reads", s.Written)}
	}
	lines := []string{fmt.Sprintf("schema %d; the authority reads %d and must update", s.Written, s.Authority)}
	for _, n := range s.Needs {
		if n.Field == "" {
			lines = append(lines, fmt.Sprintf("this manager writes no schema older than %d", n.Schema))
		} else {
			lines = append(lines, fmt.Sprintf("schema %d is needed for %s", n.Schema, n.Field))
		}
	}
	return lines
}

// copied detaches the block from the one it was built from and bounds its one
// free-text field, which carries an error's words.
func (b *FleetBackup) copied() *FleetBackup {
	if b == nil {
		return nil
	}
	out := *b
	out.LastAt = copyTime(b.LastAt)
	out.PushedAt = copyTime(b.PushedAt)
	out.RecoveryRecipient = copyBool(b.RecoveryRecipient)
	out.Scheduled = copyBool(b.Scheduled)
	out.Problem = boundedText(b.Problem)
	if a := b.Attestations; a != nil {
		out.Attestations = &FleetAttestations{Kept: copyCount(a.Kept), KeptRemote: copyCount(a.KeptRemote)}
	}
	return &out
}

func copyTime(t *Time) *Time {
	if t == nil {
		return nil
	}
	out := *t
	return &out
}

func copyBool(b *bool) *bool {
	if b == nil {
		return nil
	}
	out := *b
	return &out
}

// copyCount detaches a count so the row cannot share a pointer with whatever
// computed it.
//
// The same promise copyRetiredKeys makes about the slice: these constructors
// are value-to-value, and a caller mutating its own struct afterwards must not
// reach into the document that was built from it.
func copyCount(n *int) *int {
	if n == nil {
		return nil
	}
	out := *n
	return &out
}

// FleetKey is where this installation's row lives on a target.
//
// Guarded rather than formatted, and the guard is not paranoia about this
// manager's own values. The product and the id both come out of
// installation.yaml, which is a file on the operator's disk -- and the result
// is a key on a bucket several machines write to, so a product named `../..`
// would be one installation choosing what another's row is called.
//
// The same guard runs on the way back: `fleet ls` parses keys it read out of
// somebody else's listing, and a key it cannot parse is a row carrying that
// problem rather than a directory it walks into.
func FleetKey(product, installationID string) (string, error) {
	if err := ValidateProductName(product); err != nil {
		return "", ValidationError(err, "%q is not a product name", product)
	}
	if err := ValidateInstallationID(installationID); err != nil {
		return "", err
	}
	return FleetPrefix + "/" + product + "/" + installationID + "/" + FleetFileName, nil
}

// ParseFleetKey reads a product and an installation id back out of a key.
//
// It refuses anything FleetKey would not have produced, which is what makes the
// listing safe to walk: the keys come from a prefix somebody else can write to,
// so `fleet/../../etc/passwd` and `fleet/demo/x/y/status.json` both have to be
// findings rather than fetches.
func ParseFleetKey(key string) (product, installationID string, err error) {
	parts := strings.Split(key, "/")
	if len(parts) != 4 || parts[0] != FleetPrefix || parts[3] != FleetFileName {
		return "", "", ValidationError(nil,
			"%q is not a fleet row's key", key).
			WithHint("rows are at %s/<product>/<installation-id>/%s",
				FleetPrefix, FleetFileName)
	}
	// Rebuilt rather than trusted: the split above accepts a product this
	// manager would never have written, and it is the same check both ways
	// so the two cannot drift.
	if _, err := FleetKey(parts[1], parts[2]); err != nil {
		return "", "", err
	}
	return parts[1], parts[2], nil
}

// IdentityFileName is the identity object's name, beside the fleet row.
const IdentityFileName = "identity.json"

// FleetIdentity is the identity object beside a row from schema 10 on: the keys
// a row carried inline before, which change only when the machine's keys do, so a
// row re-sent unchanged no longer re-sends them (#722). Trusted as far as the
// row that names it by digest is, and no further.
type FleetIdentity struct {
	// Schema is the fleet row schema of the row that names this object.
	Schema       int      `json:"schema"`
	SigningKey   string   `json:"signing_key,omitempty"`
	SigningKeys  []string `json:"signing_keys,omitempty"`
	AgeRecipient string   `json:"age_recipient,omitempty"`
}

// WithIdentity is the row as a machine writes it, and the identity object it
// writes beside it: from FleetIdentitySchema, the row's keys move into the
// object, as its bytes are published, and the row names it by their digest
// (#722). A row of an older schema keeps its keys and has no object.
func (r FleetRow) WithIdentity() (FleetRow, []byte, error) {
	if r.Schema < FleetIdentitySchema {
		return r, nil, nil
	}
	body, err := json.Marshal(FleetIdentity{
		Schema: r.Schema, SigningKey: r.SigningKey, SigningKeys: r.SigningKeys, AgeRecipient: r.AgeRecipient,
	})
	if err != nil {
		return r, nil, Internal(err, "cannot serialise the identity object")
	}
	body = append(body, '\n')
	r.IdentityDigest = IdentityDigest(body)
	r.SigningKey, r.SigningKeys, r.AgeRecipient = "", nil, ""
	return r, body, nil
}

// FleetIdentityKey is where the identity object beside an installation's row
// is.
func FleetIdentityKey(product, installationID string) (string, error) {
	row, err := FleetKey(product, installationID)
	if err != nil {
		return "", err
	}
	return strings.TrimSuffix(row, FleetFileName) + IdentityFileName, nil
}

// IsIdentityKey reports whether key is the identity object beside an
// installation's fleet row, or a signature of it.
func IsIdentityKey(key string) bool {
	key = strings.TrimSuffix(strings.TrimSuffix(key, ".minisig"), ".sigs")
	dir, ok := strings.CutSuffix(key, IdentityFileName)
	if !ok {
		return false
	}
	_, _, err := ParseFleetKey(dir + FleetFileName)
	return err == nil
}

// IdentityDigest is the digest a row names its identity object by: of the
// object's bytes as published.
func IdentityDigest(body []byte) string {
	sum := sha256.Sum256(body)
	return "sha256:" + hex.EncodeToString(sum[:])
}

// maxFleetIDLen bounds an installation id used as a path component.
//
// Ids this manager writes are 31 characters ("inst_" and a ULID), or 29 ("op_"
// and a ULID) for an installation created before the prefix changed. This is
// about the ones it reads: an id from a hand-edited installation.yaml, or from
// a key on somebody else's bucket.
const maxFleetIDLen = 128

// ValidateInstallationID refuses an id that is not usable as one path
// component. The fleet row's rule, and since #596 every id an import keeps and
// every target key a prefix names.
func ValidateInstallationID(id string) error {
	refuse := func(why string) error {
		return ValidationError(nil, "%q is not an installation id: %s", id, why).
			WithHint("ids are generated by `morzer init` and look like " +
				"inst_01K2Z9QW8ERT6YH3VXNBM5CDFG")
	}

	switch {
	case id == "":
		return refuse("it is empty")
	case len(id) > maxFleetIDLen:
		return refuse("it is too long")
	case strings.HasPrefix(id, "."):
		// `.` and `..` above all, but every dotted name too: a key
		// beginning with a dot is a file a directory listing hides,
		// which is the wrong property for a row whose whole job is
		// being seen.
		return refuse("it begins with a dot")
	}

	// An allowlist. A denylist here would have to anticipate every
	// character that means something to a path, a URL, a shell and an S3
	// key at once, and the four disagree.
	for _, r := range id {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z',
			r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return refuse("it contains characters an id does not")
		}
	}
	return nil
}

// Validate checks a row read back off a target.
//
// A reader must not trust what it parsed. These are the properties the rest of
// the reader relies on rather than re-checking, and a row that fails one is
// displayed carrying that problem (decision 4) rather than dropped.
//
// The schema check is first and is the reason the version is in the payload: a
// row from a newer manager is refused *as a whole* rather than read
// field-by-field, which is the same rule LoadInstallation already applies to a
// future installation. Reading the fields this manager happens to recognise out
// of a document it does not understand would produce a row that looks complete
// and is not.
func (r FleetRow) Validate() error { return r.ValidateUpTo(FleetReadSchema) }

// ValidateUpTo is Validate for a reader whose newest schema is newest.
func (r FleetRow) ValidateUpTo(newest int) error {
	switch {
	case r.Schema == 0:
		return ValidationError(nil, "it states no schema version").
			WithHint("this is not a fleet row, or it was written by something else")
	case r.Schema > newest:
		return ValidationError(nil,
			"it was written by a newer manager (schema %d, this manager reads %d)",
			r.Schema, newest).
			WithHint("upgrade the manager reading the fleet")
	case r.Product == "":
		return ValidationError(nil, "it names no product")
	case r.InstallationID == "":
		return ValidationError(nil, "it names no installation")
	case r.PublishedAt.IsZero():
		// Without this the row has no age, so staleness cannot be
		// computed and the reader would show it as fresh -- reporting
		// the least trustworthy row in the fleet as the most current.
		return ValidationError(nil, "it says when nothing was published")
	}
	return nil
}

// Bounded returns the row with every free-text field made safe to render.
//
// **The rule that governs writing a row governs reading one, and only the
// writing half was wired.** `NewFleetRow` bounds what this machine publishes,
// on the argument that the text is not all the manager's own words. A row read
// back is worse in every respect: the bytes are chosen by whoever can write to
// a target several machines share, the reader is a laptop in the middle of an
// incident, and the output goes to a terminal.
//
// `encoding/json` refuses a raw control character in a string literal, which
// makes this look safe from the outside and is not the check: `\u001b` is
// perfectly legal JSON and decodes to an escape. A row carrying
// `"version": "1.0.0\u001b[2J\u001b[1;1HALL SYSTEMS NOMINAL"` clears the
// screen of whoever lists the fleet and writes its own line in place of the
// table.
//
// Applied after Validate rather than inside it, because Validate answers a
// question and this changes a value -- and because a caller that only wants the
// verdict must not silently get a different document back.
//
// Product and InstallationID are bounded too, even though the reader overwrites
// them from the key it parsed: they are published fields, a `--json` consumer
// reads them, and a field that is sanitised only because something downstream
// happens to replace it is one refactor from being unsanitised.
func (r FleetRow) Bounded() FleetRow {
	// The bound is the one field a legitimate row fills past
	// MaxAttestedText -- FleetBound is 330 characters, and truncating it
	// would mangle the single sentence that tells a reader what the row
	// proves, on every honest row in the fleet. Replaced rather than
	// trimmed: whatever a remote row claims here, the only text worth
	// showing a reader is the one this manager can vouch for, and a row
	// that disagrees is telling the reader something about its own bound
	// that the reader must not act on anyway.
	r.Bound = FleetBound

	r.Product = boundedText(r.Product)
	r.InstallationID = boundedText(r.InstallationID)
	r.Mode = Mode(boundedText(string(r.Mode)))
	r.Version = boundedText(r.Version)
	r.Staged = boundedText(r.Staged)
	r.ManagerVersion = boundedText(r.ManagerVersion)
	r.SigningKey = boundedText(r.SigningKey)
	r.SigningKeys = boundedSigningKeys(r.SigningKeys)
	r.AgeRecipient = boundedTextN(r.AgeRecipient, MaxAgeRecipient)
	r.FactsDigest = boundedText(r.FactsDigest)
	r.FactsProblem = boundedText(r.FactsProblem)
	r.IdentityDigest = boundedText(r.IdentityDigest)
	// Read before it is bounded, so removing a control character cannot turn
	// text that is no duration into one; kept as the duration it read as.
	beat := r.StatedHeartbeat()
	r.Heartbeat = ""
	if beat > 0 {
		r.Heartbeat = beat.String()
	}
	r.FleetSchedule = boundedText(r.FleetSchedule)
	r.FleetInterval = boundedText(r.FleetInterval)
	r.Sync = r.Sync.bounded()
	r.Health.Problem = boundedText(r.Health.Problem)
	r.Drift.Problem = boundedText(r.Drift.Problem)
	r.Backup = r.Backup.copied()

	if r.LastOperation != nil {
		op := *r.LastOperation
		op.ID = boundedText(op.ID)
		op.Kind = boundedText(op.Kind)
		op.Outcome = boundedText(op.Outcome)
		r.LastOperation = &op
	}

	// Detached, so bounding a row cannot reach into the one it was built
	// from -- the same promise copyCount makes on the way out.
	r.Health.Services = copyCount(r.Health.Services)
	r.Health.Running = copyCount(r.Health.Running)
	r.Drift.Targets = copyCount(r.Drift.Targets)
	return r
}

// boundedSigningKeys keeps each key that parses, the first of its suite, in
// its canonical text, which bounds it at its suite's exact length (RFC 0078
// §5.4). A key that does not parse is dropped: the field is display only, and
// showing what a row's writer chose to put there unparsed would be showing
// remote text for no reason.
func boundedSigningKeys(keys []string) []string {
	var out []string
	seen := map[SignatureSuite]bool{}
	for _, line := range keys {
		key, err := ParsePublicKey(line)
		if err != nil || seen[key.Suite] {
			continue
		}
		seen[key.Suite] = true
		out = append(out, key.String())
	}
	return out
}

// Age is how long ago this row was published, as of now.
//
// Negative when the row is stamped in the future, and deliberately not clamped:
// a row from a machine whose clock is wrong is a finding, and flattening it to
// zero would present it as having been published this instant.
func (r FleetRow) Age(now time.Time) time.Duration {
	return now.Sub(r.PublishedAt.Time)
}

// Stale reports whether this row is older than the threshold.
//
// A row exactly at the threshold is not yet stale: a publisher on an hourly
// timer read against a one-hour threshold would otherwise alternate between
// stale and fresh depending on scheduler jitter.
//
// A row that states a heartbeat is stale only once it is older than the
// heartbeat too: its machine re-sends a row nothing in which changed only that
// often (#723).
func (r FleetRow) Stale(now time.Time, after time.Duration) bool {
	return after > 0 && r.Age(now) > max(after, r.StatedHeartbeat())
}

// StatedHeartbeat is the row's Heartbeat, zero when it is not a duration of at
// least MinFleetInterval.
func (r FleetRow) StatedHeartbeat() time.Duration {
	d, err := time.ParseDuration(r.Heartbeat)
	if err != nil || d < MinFleetInterval {
		return 0
	}
	return d
}
