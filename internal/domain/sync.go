package domain

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// SyncConfig is how this installation follows desired-state documents an
// authority publishes for it (RFC 0057), and what it last did with one.
//
// Set locally and root-only, never by a document (decision 4): a document
// that could change the authority, the target or the switch would let a
// compromised authority hand the machine to somebody else.
type SyncConfig struct {
	// Target is where the documents are, as a backup target URL.
	Target string `yaml:"target,omitempty" json:"target,omitempty"`

	// Credentials names the secret holding Target's credential document, as
	// a backup target's does.
	Credentials string `yaml:"credentials,omitempty" json:"credentials,omitempty"`

	// Proxy and ProxyCredentials are Target's proxies and their logins, as
	// a backup target's are (RFC 0066 decision 2).
	Proxy            []string `yaml:"proxy,omitempty" json:"proxy,omitempty"`
	ProxyCredentials []string `yaml:"proxy_credentials,omitempty" json:"proxy_credentials,omitempty"`

	// Authority is the authority's public keys a document must be signed
	// with, one per suite, a minisign key among them (RFC 0078 D1).
	Authority AuthorityKeys `yaml:"authority,omitempty" json:"authority,omitempty"`

	// Recipient is the authority's age recipient, which this machine's
	// published facts are encrypted to (RFC 0057 §5.10). Without one,
	// nothing is published.
	Recipient string `yaml:"recipient,omitempty" json:"recipient,omitempty"`

	// Interval is how often the timer fetches, as a Go duration. Empty is
	// DefaultSyncInterval.
	Interval string `yaml:"interval,omitempty" json:"interval,omitempty"`

	Enabled bool `yaml:"enabled,omitempty" json:"enabled,omitempty"`

	// Applied and Refused are the watermark: the last document applied and
	// the last refused. Each carries the key id that signed it, so a
	// re-pinned authority starts a watermark of its own (decision 27).
	Applied *SyncDocument `yaml:"applied,omitempty" json:"applied,omitempty"`
	Refused *SyncDocument `yaml:"refused,omitempty" json:"refused,omitempty"`

	// LastFetch is the last cycle's outcome, and LastReached when the
	// target last answered, which `doctor` compares with Interval.
	LastFetch   *SyncFetch `yaml:"last_fetch,omitempty" json:"last_fetch,omitempty"`
	LastReached Time       `yaml:"last_reached,omitempty" json:"last_reached,omitzero"`

	// Facts is the facts this machine last produced for the authority, and
	// whether the latest run produced them.
	Facts *SyncFacts `yaml:"facts,omitempty" json:"facts,omitempty"`

	// Hint is a DNS name whose TXT strings the publisher changes after each
	// publish (#482). With one, the timer ticks every HintInterval, or
	// Interval when that is shorter, and lists the target only when the set
	// changed, or once the last listing is older than Interval. HintInterval
	// and HintSpread are Go durations; empty is the default.
	Hint         string `yaml:"hint,omitempty" json:"hint,omitempty"`
	HintInterval string `yaml:"hint_interval,omitempty" json:"hint_interval,omitempty"`
	HintSpread   string `yaml:"hint_spread,omitempty" json:"hint_spread,omitempty"`

	// HintResolver is a DNS over HTTPS resolver the hint is read through
	// (#484), an https URL with no login; empty is the system resolver. With
	// Proxy set, it is reached through those proxies alone.
	HintResolver string `yaml:"hint_resolver,omitempty" json:"hint_resolver,omitempty"`

	// HintSeen is what the hint last said, written only when it changes.
	HintSeen *SyncHint `yaml:"hint_seen,omitempty" json:"hint_seen,omitempty"`

	// AllowRelease is whether a document may name this machine's release
	// (RFC 0068 §5.2): off, gated, where a named release passes the update
	// timer's gate, or ungated. Empty is off.
	AllowRelease string `yaml:"allow_release,omitempty" json:"allow_release,omitempty"`

	// Release is what the applied document said of the release and what
	// became of it (decision 18), nil when it said nothing.
	Release *SyncRelease `yaml:"release,omitempty" json:"release,omitempty"`

	// RefSeen is a git target's state ref as the last read that concluded
	// found it (RFC 0069 decision 6). A tick whose ref is still at Tip reads
	// nothing.
	RefSeen *SyncRef `yaml:"ref_seen,omitempty" json:"ref_seen,omitempty"`

	// AllowIntervals is whether a document may set this machine's sync and
	// fleet intervals (RFC 0070 §5.3): off or bounded. Empty is off.
	AllowIntervals string `yaml:"allow_intervals,omitempty" json:"allow_intervals,omitempty"`

	// IntervalMin, IntervalMax, HintIntervalMin and HintIntervalMax hold a
	// document's sync.interval and sync.hint_interval (§5.4), as Go
	// durations; empty is the default. They never bound the operator's own.
	IntervalMin     string `yaml:"interval_min,omitempty" json:"interval_min,omitempty"`
	IntervalMax     string `yaml:"interval_max,omitempty" json:"interval_max,omitempty"`
	HintIntervalMin string `yaml:"hint_interval_min,omitempty" json:"hint_interval_min,omitempty"`
	HintIntervalMax string `yaml:"hint_interval_max,omitempty" json:"hint_interval_max,omitempty"`

	// Intervals is what the applied document asked of the timers, and
	// whether it was taken (decision 9), nil when it said nothing. What is
	// in force is computed from it and the bounds wherever it is read, so a
	// bound changed later re-clamps at once (decision 23).
	Intervals *SyncIntervals `yaml:"intervals,omitempty" json:"intervals,omitempty"`

	// UnitsPending is set when a document's intervals changed a timer and
	// cleared once the units are rewritten (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md,
	// U2): every cycle rewrites them while it is set, and doctor says so.
	UnitsPending bool `yaml:"units_pending,omitempty" json:"units_pending,omitempty"`

	// AllowManager is whether a document may name the least morzer this
	// machine runs (spec 0089 §5.2): off or on. Empty is off. One binary
	// serves every installation, so each on the machine must have it on.
	AllowManager string `yaml:"allow_manager,omitempty" json:"allow_manager,omitempty"`

	// Manager is what became of the morzer the newest document that carries
	// `manager` named, applied or not, nil when the applied one names none.
	Manager *SyncManager `yaml:"manager,omitempty" json:"manager,omitempty"`
}

// SyncManager is a document's `manager` and its outcome, as state records it
// (spec 0089 §5.5).
type SyncManager struct {
	// Serial and AuthorityKeyID are the document that named it, and
	// ExpiresAt when that lapses: while the update is pending the document
	// is not applied, so nothing else in state says. Local, but the serial.
	Serial         int64  `yaml:"serial" json:"serial"`
	AuthorityKeyID string `yaml:"authority_key_id" json:"authority_key_id"`
	ExpiresAt      Time   `yaml:"expires_at,omitempty" json:"expires_at,omitzero"`

	// Version is the least morzer the document asks for.
	Version string `yaml:"version" json:"version"`

	// State is installed, updated, pending or refused; Class says why a
	// refused one was, and Cause what a pending one waits for.
	State string `yaml:"state" json:"state"`
	Class string `yaml:"class,omitempty" json:"class,omitempty"`
	Cause string `yaml:"cause,omitempty" json:"cause,omitempty"`
	At    Time   `yaml:"at" json:"at"`

	// RetryAt is when the timer may try a pending update again that waits
	// for a sync target: each try downloads the release (row 10). Local.
	RetryAt Time `yaml:"retry_at,omitempty" json:"retry_at,omitzero"`

	// Message is the reason's own text, redacted, for `sync status`. Local
	// only, as SyncRelease's is.
	Message string `yaml:"message,omitempty" json:"message,omitempty"`
}

// sync.allow_manager's values.
const (
	AllowManagerOff = "off"
	AllowManagerOn  = "on"
)

// A named morzer's states (spec 0089 §5.5).
const (
	ManagerInstalled = "installed"
	ManagerUpdated   = "updated"
	ManagerPending   = "pending"
	ManagerRefused   = "refused"
)

// Why a named morzer was refused.
const (
	ManagerNotAllowed   = "not-allowed"
	ManagerDevBuild     = "dev-build"
	ManagerNotWritable  = "not-writable"
	ManagerNotPublished = "not-published"
	ManagerBadSignature = "bad-signature"
	ManagerProofFailed  = "proof"
	ManagerFailed       = "failed"
)

// What a pending update of morzer waits for.
const (
	ManagerLocked      = "locked"
	ManagerUnreachable = "unreachable"
)

// AllowsManager reports whether a document may name the least morzer this
// machine runs, as far as this installation says.
func (c SyncConfig) AllowsManager() bool { return c.AllowManager == AllowManagerOn }

// ManagerWaits reports whether a document waits, unapplied, for morzer: its
// update is pending, or was swapped in and the document is the new morzer's to
// apply. The target is then read at every tick, whatever the hint or the ref
// says, until the document is applied, refused or expired (row 10).
func (c SyncConfig) ManagerWaits(now time.Time) bool {
	m, keyID := c.Manager, c.Authority.KeyID()
	if m == nil || (m.State != ManagerPending && m.State != ManagerUpdated) || m.AuthorityKeyID != keyID ||
		(!m.ExpiresAt.IsZero() && !now.Before(m.ExpiresAt.Time)) {
		return false
	}
	for _, doc := range []*SyncDocument{c.Applied, c.Refused} {
		if doc != nil && doc.AuthorityKeyID == keyID && doc.Serial >= m.Serial {
			return false
		}
	}
	return true
}

// Describe is the outcome in a few words, never the message.
func (m SyncManager) Describe() string {
	what := "morzer " + m.Version + " " + m.State
	switch {
	case m.Class != "":
		return what + " (" + m.Class + ")"
	case m.Cause != "":
		return what + " (" + m.Cause + ")"
	}
	return what
}

// SyncIntervals is a document's `sync` and `fleet` sections as state records
// them (RFC 0070 §5.5): what it asked, never clamped, and its verdict.
type SyncIntervals struct {
	// Serial and AuthorityKeyID are the document that set them.
	Serial         int64  `yaml:"serial" json:"serial"`
	AuthorityKeyID string `yaml:"authority_key_id" json:"authority_key_id"`

	// Interval, HintInterval and FleetInterval are what it asked, as Go
	// durations; empty for a key it left out. Local only: the row reports
	// the intervals in force, never a value the authority sent.
	Interval      string `yaml:"interval,omitempty" json:"interval,omitempty"`
	HintInterval  string `yaml:"hint_interval,omitempty" json:"hint_interval,omitempty"`
	FleetInterval string `yaml:"fleet_interval,omitempty" json:"fleet_interval,omitempty"`

	// State is applied or refused, and Class why a refused one was.
	State string `yaml:"state" json:"state"`
	Class string `yaml:"class,omitempty" json:"class,omitempty"`
	At    Time   `yaml:"at" json:"at"`
}

// A document's intervals' states, and why they are refused.
const (
	IntervalsApplied    = "applied"
	IntervalsRefused    = "refused"
	IntervalsNotAllowed = "not-allowed"
)

// sync.allow_intervals's values.
const (
	AllowIntervalsOff     = "off"
	AllowIntervalsBounded = "bounded"
)

// The bounds a document's intervals are held within when the operator sets
// none (RFC 0070 decision 6), and fleet.interval's floor (decision 4).
const (
	DefaultSyncIntervalMin     = time.Minute
	DefaultSyncIntervalMax     = time.Hour
	DefaultSyncHintIntervalMin = 10 * time.Second
	DefaultSyncHintIntervalMax = 10 * time.Minute
	DefaultFleetIntervalMin    = time.Minute
	DefaultFleetIntervalMax    = time.Hour
	MinFleetInterval           = time.Minute
	// MaxTaskInterval is the longest Task Scheduler repeats a task at.
	MaxTaskInterval      = 31 * 24 * time.Hour
	syncIntervalName     = "sync.interval"
	syncHintIntervalName = "sync.hint_interval"
	fleetIntervalName    = "fleet.interval"
	intervalBoundMin     = "min"
	intervalBoundMax     = "max"
)

// AllowsIntervals reports whether a document may set this machine's intervals.
func (c SyncConfig) AllowsIntervals() bool { return c.AllowIntervals == AllowIntervalsBounded }

// AuthorityFleetSchema is the newest fleet row schema the authority reads, as
// the applied document states it, or zero: no document stated one, or the one
// applied was signed by another key than the pinned authority's. It does not
// lapse with the document: a row the authority cannot read would keep it from
// publishing the next one (#551).
func (c SyncConfig) AuthorityFleetSchema() int {
	if a := c.Applied; a != nil && a.AuthorityKeyID == c.Authority.KeyID() {
		return a.FleetSchema
	}
	return 0
}

// IntervalsInForce reports whether the applied document's intervals hold now:
// taken, on a machine that allows them, and carried by the document applied
// (decision 9). Fails safe, as ReleaseInForce does. Their expiry is a state
// write at the first tick past it (decision 19), so no reader needs a clock.
func (c SyncConfig) IntervalsInForce() bool {
	r, a := c.Intervals, c.Applied
	return r != nil && r.State == IntervalsApplied && c.AllowsIntervals() &&
		a != nil && a.Serial == r.Serial && a.AuthorityKeyID == r.AuthorityKeyID
}

// intervalBound reads a bound, or its default for one that is not a duration
// of at least floor, which Validate refuses anyway.
func intervalBound(raw string, def, floor time.Duration) time.Duration {
	if d, err := time.ParseDuration(raw); err == nil && d >= floor {
		return d
	}
	return def
}

// SyncIntervalBounds are a document's sync.interval's bounds: never below the
// target's floor, beneath them (decision 2).
func (c SyncConfig) SyncIntervalBounds() (lo, hi time.Duration) {
	lo = max(intervalBound(c.IntervalMin, DefaultSyncIntervalMin, MinSyncIntervalGit), c.MinInterval())
	return lo, intervalBound(c.IntervalMax, DefaultSyncIntervalMax, MinSyncIntervalGit)
}

// SyncHintIntervalBounds are a document's sync.hint_interval's bounds.
func (c SyncConfig) SyncHintIntervalBounds() (lo, hi time.Duration) {
	lo = max(intervalBound(c.HintIntervalMin, DefaultSyncHintIntervalMin, MinSyncHintInterval), MinSyncHintInterval)
	return lo, intervalBound(c.HintIntervalMax, DefaultSyncHintIntervalMax, MinSyncHintInterval)
}

// clampInterval holds d within lo and hi, the floor winning where the two
// cross, which only a hand edit Validate refuses can make. bound names the
// one d was held to, empty when it was within them.
func clampInterval(d, lo, hi time.Duration) (time.Duration, string) {
	switch {
	case d < lo:
		return lo, intervalBoundMin
	case d > hi:
		return max(hi, lo), intervalBoundMax
	}
	return d, ""
}

// documentInterval is the applied document's value for one field, held to
// its bounds, and whether the document sets it and is in force.
func (c SyncConfig) documentInterval(raw string, lo, hi time.Duration) (time.Duration, string, bool) {
	if !c.IntervalsInForce() {
		return 0, "", false
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return 0, "", false
	}
	d, bound := clampInterval(d, lo, hi)
	return d, bound, true
}

// IntervalInForce is one interval as it holds now, where it came from, and
// the bound a document's value was held to.
type IntervalInForce struct {
	Name     string
	Value    time.Duration
	Document bool
	Bound    string
}

// SyncIntervalInForce is sync.interval as it holds now.
func (c SyncConfig) SyncIntervalInForce() IntervalInForce {
	lo, hi := c.SyncIntervalBounds()
	if d, bound, ok := c.documentInterval(c.recorded().Interval, lo, hi); ok {
		return IntervalInForce{Name: syncIntervalName, Value: d, Document: true, Bound: bound}
	}
	return IntervalInForce{Name: syncIntervalName, Value: c.LocalSyncInterval()}
}

// SyncHintIntervalInForce is sync.hint_interval as it holds now.
func (c SyncConfig) SyncHintIntervalInForce() IntervalInForce {
	lo, hi := c.SyncHintIntervalBounds()
	if d, bound, ok := c.documentInterval(c.recorded().HintInterval, lo, hi); ok {
		return IntervalInForce{Name: syncHintIntervalName, Value: d, Document: true, Bound: bound}
	}
	return IntervalInForce{Name: syncHintIntervalName, Value: c.LocalSyncHintInterval()}
}

func (c SyncConfig) recorded() SyncIntervals {
	if c.Intervals == nil {
		return SyncIntervals{}
	}
	return *c.Intervals
}

// SyncRef is a git state ref's tip, and when a read that concluded saw it.
type SyncRef struct {
	Tip string `yaml:"tip" json:"tip"`
	At  Time   `yaml:"at" json:"at"`
}

// Git reports whether Target is a git repository (RFC 0069). The scheme is
// compared as the URL parser reads it, whatever case it was written in.
func (c SyncConfig) Git() bool {
	scheme, _, ok := strings.Cut(strings.TrimSpace(c.Target), "://")
	return ok && IsGitScheme(strings.ToLower(scheme))
}

// HintsSet names the hint settings this configuration sets, which a git
// target refuses (RFC 0069 decision 7): one list for every place that asks.
func (c SyncConfig) HintsSet() []string {
	var out []string
	for _, h := range []struct {
		key string
		set bool
	}{
		{"sync.hint", c.Hint != ""}, {"sync.hint_interval", c.HintInterval != ""},
		{"sync.hint_spread", c.HintSpread != ""}, {"sync.hint_resolver", c.HintResolver != ""},
	} {
		if h.set {
			out = append(out, h.key)
		}
	}
	return out
}

// MinInterval is the shortest sync.interval this target allows: a git
// target's tick asks for one ref and reads nothing more while it has not
// moved, so it may tick every 10s (RFC 0069 decision 7).
func (c SyncConfig) MinInterval() time.Duration {
	if c.Git() {
		return MinSyncIntervalGit
	}
	return MinSyncInterval
}

// sync.allow_release's values.
const (
	AllowReleaseOff     = "off"
	AllowReleaseGated   = "gated"
	AllowReleaseUngated = "ungated"
)

// AllowsRelease reports whether a document may name this machine's release.
func (c SyncConfig) AllowsRelease() bool {
	return c.AllowRelease == AllowReleaseGated || c.AllowRelease == AllowReleaseUngated
}

// ReleaseInForce reports whether the authority owns this machine's release
// now: the applied document names a version or holds, on a machine that
// allows it, and has not expired (decisions 15 and 21). The update timer
// then installs nothing; a quiet authority hands the machine back to it.
func (c SyncConfig) ReleaseInForce(now time.Time) bool {
	r, a := c.Release, c.Applied
	return r != nil && c.AllowsRelease() && r.Class != ReleaseNotAllowed &&
		a != nil && a.Serial == r.Serial && a.AuthorityKeyID == r.AuthorityKeyID &&
		(a.ExpiresAt.IsZero() || now.Before(a.ExpiresAt.Time))
}

// SyncRelease is a document's `release` and its outcome, as state records
// it and the fleet row reports it (RFC 0068 §5.7).
type SyncRelease struct {
	// Serial and AuthorityKeyID are the document that named it.
	Serial         int64  `yaml:"serial" json:"serial"`
	AuthorityKeyID string `yaml:"authority_key_id" json:"authority_key_id"`

	// Digest is the document's, which the update's statement names
	// (decision 19). Local: the row reports the serial alone.
	Digest string `yaml:"digest,omitempty" json:"digest,omitempty"`

	// Version or Hold is what the document said.
	Version string `yaml:"version,omitempty" json:"version,omitempty"`
	Hold    bool   `yaml:"hold,omitempty" json:"hold,omitempty"`

	// State is installed, pending, held or refused; Class says why a
	// refused one was, and Cause what holds a pending one back. Pending
	// with no cause is accepted, and installed at the cycle's next step.
	State string `yaml:"state" json:"state"`
	Class string `yaml:"class,omitempty" json:"class,omitempty"`
	Cause string `yaml:"cause,omitempty" json:"cause,omitempty"`
	At    Time   `yaml:"at" json:"at"`

	// OperationID is the update that installed it or failed, when one ran.
	OperationID string `yaml:"operation_id,omitempty" json:"operation_id,omitempty"`

	// Message is the refusal's own text, redacted, for `sync status`.
	// Local only, as SyncDocument's is: the row never carries it.
	Message string `yaml:"message,omitempty" json:"message,omitempty"`
}

// A named release's states (RFC 0068 §5.7).
const (
	ReleaseInstalled = "installed"
	ReleasePending   = "pending"
	ReleaseHeld      = "held"
	ReleaseRefused   = "refused"
)

// Why a named release was refused.
const (
	ReleaseNotAllowed   = "not-allowed"
	ReleaseNotOffered   = "not-offered"
	ReleaseOlder        = "older"
	ReleaseIndexExpired = "index-expired"
	ReleaseGate         = "gate"
	ReleaseNoBackup     = "no-backup"
	ReleaseUpgradeFrom  = "upgrade-from"
	ReleasePreflight    = "preflight"
	ReleaseFailed       = "failed"
)

// What holds a pending release back. Unreachable is a registry the staging
// could not reach, this machine's own failure, retried as the rest are.
const (
	ReleaseStopped     = "stopped"
	ReleaseDrift       = "drift"
	ReleaseWaiting     = "waiting"
	ReleaseUnreachable = "unreachable"
)

// Describe is the outcome in a few words, never the message.
func (r SyncRelease) Describe() string {
	what := "release " + r.Version
	if r.Hold {
		what = "hold"
	}
	switch {
	case r.Hold && r.State == ReleaseHeld:
		return "hold in force"
	case r.Class != "":
		return what + " " + r.State + " (" + r.Class + ")"
	case r.Cause != "":
		return what + " " + r.State + " (" + r.Cause + ")"
	}
	return what + " " + r.State
}

// SyncHint is the hint as last read: a digest of its set of strings, never
// the strings, when that set last changed, and whether it could be read and
// since when (#482).
type SyncHint struct {
	Digest  string `yaml:"digest,omitempty" json:"digest,omitempty"`
	Changed Time   `yaml:"changed,omitempty" json:"changed,omitzero"`
	State   string `yaml:"state" json:"state"`
	Since   Time   `yaml:"since,omitempty" json:"since,omitzero"`
}

// A hint's states, as the fleet row reports them.
const (
	HintOK         = "ok"
	HintUnreadable = "unreadable"
	HintOff        = "off"
)

// A hint's bounds, its timer's defaults and floor, and how long a changed
// hint is spread over.
const (
	MaxHintStrings          = 8
	MaxHintStringLen        = 255
	DefaultSyncHintInterval = time.Minute
	MinSyncHintInterval     = 10 * time.Second
	DefaultSyncHintSpread   = 30 * time.Second
)

// SyncHintInterval is how often the hint is read: the applied document's,
// held to its bounds, while it is in force, and the machine's own otherwise
// (RFC 0070 decision 10).
func (c SyncConfig) SyncHintInterval() time.Duration { return c.SyncHintIntervalInForce().Value }

// LocalSyncHintInterval is the machine's own sync.hint_interval, or the
// default, which `config get` reads: a document never changes it.
func (c SyncConfig) LocalSyncHintInterval() time.Duration {
	if d, err := time.ParseDuration(c.HintInterval); err == nil && d >= MinSyncHintInterval {
		return d
	}
	return DefaultSyncHintInterval
}

// SyncHintSpread is the most a changed hint waits before the target is
// listed, or the default, and never longer than SyncInterval, which would
// delay the safety poll by more than an interval.
func (c SyncConfig) SyncHintSpread() time.Duration {
	spread := DefaultSyncHintSpread
	if d, err := time.ParseDuration(c.HintSpread); err == nil && d >= 0 {
		spread = d
	}
	return min(spread, c.SyncInterval())
}

// TimerInterval is how often the sync timer ticks: with a hint, the shorter
// of its interval and SyncInterval, so the safety poll holds whichever is
// set first, and the hint decides whether a tick lists; SyncInterval without.
func (c SyncConfig) TimerInterval() time.Duration {
	if c.Hint != "" {
		return min(c.SyncHintInterval(), c.SyncInterval())
	}
	return c.SyncInterval()
}

// HintDigest is the digest a hint's set of strings is compared by, the same
// whatever their order. A set past the bounds is not read.
func HintDigest(values []string) (string, error) {
	// A set: each string once, in any order, and the bound on the set.
	sorted := slices.Compact(slices.Sorted(slices.Values(values)))
	if len(sorted) > MaxHintStrings {
		return "", Usage("the hint holds %d TXT strings, more than %d", len(sorted), MaxHintStrings)
	}
	sum := sha256.New()
	for _, v := range sorted {
		if len(v) > MaxHintStringLen {
			return "", Usage("a TXT string of the hint is %d bytes, more than %d", len(v), MaxHintStringLen)
		}
		// Length-prefixed, so a string holding a separator is not two.
		sum.Write(binary.BigEndian.AppendUint32(nil, uint32(len(v)))) //nolint:gosec // bounded by MaxHintStringLen
		sum.Write([]byte(v))
	}
	return hex.EncodeToString(sum.Sum(nil)), nil
}

// ValidateSyncHintResolver checks a DNS over HTTPS resolver's URL: https, a
// host, and no login, which would sit in the state and cross every proxy.
// The URL is never echoed, so a login typed into it is not printed either.
func ValidateSyncHintResolver(raw string) error {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || !validPort(u.Port()):
		return Usage("sync.hint_resolver is not an https:// URL with a host").
			WithHint("a DNS over HTTPS resolver, e.g. https://cloudflare-dns.com/dns-query")
	case u.User != nil:
		return Usage("sync.hint_resolver carries a login, which is not taken").
			WithHint("name a resolver that needs none; the URL is stored as given")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#"):
		// The GET adds its own query; a token in one would be printed.
		return Usage("sync.hint_resolver carries a query or a fragment, which is not taken").
			WithHint("the resolver's address up to its path, e.g. https://cloudflare-dns.com/dns-query")
	}
	return nil
}

// hintLabel is a DNS label as TXT names use them, underscores included.
var hintLabel = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?$`)

// ValidateSyncHint checks a hint's DNS name, a trailing dot allowed. Two
// labels at least: a single one is relative, and the resolver would append
// its search domains.
func ValidateSyncHint(name string) error {
	host := strings.TrimSuffix(name, ".")
	ok := strings.Contains(host, ".") && len(host) <= 253
	for label := range strings.SplitSeq(host, ".") {
		ok = ok && hintLabel.MatchString(label)
	}
	if !ok {
		return Usage("%q is not a DNS name with at least two labels", name).
			WithHint("the name whose TXT strings the publisher changes, e.g. x7k2q.hints.example.org")
	}
	return nil
}

// SyncFacts records the facts kept for the next row publish: the digest of
// their ciphertext, which the row names (decision 28), when they were made,
// and why the latest run did not replace them, when it did not.
type SyncFacts struct {
	Digest string `yaml:"digest,omitempty" json:"digest,omitempty"`
	At     Time   `yaml:"at,omitempty" json:"at,omitzero"`

	// Checked is when a run last printed these facts, making them or
	// finding them unchanged: what a release's published.refresh_every
	// counts from (#647). A run that failed leaves it as it was.
	Checked Time `yaml:"checked,omitempty" json:"checked,omitzero"`

	// Recipient is the one the facts were encrypted to. They are offered
	// only while it is still sync.recipient: cleared or changed, the
	// facts are not published.
	Recipient string `yaml:"recipient,omitempty" json:"recipient,omitempty"`

	// Problem is a class and never the task's output: the exit status, an
	// output over the bound, or a run that did not start.
	Problem string `yaml:"problem,omitempty" json:"problem,omitempty"`
}

// DefaultSyncInterval is how often a machine fetches when it is not told, and
// MinSyncInterval the shortest interval it is ever told.
const (
	DefaultSyncInterval = 15 * time.Minute
	MinSyncInterval     = time.Minute
	MinSyncIntervalGit  = 10 * time.Second
)

// SyncInterval is how often the machine lists its target whatever its hint
// says: the applied document's, held to its bounds, while it is in force, and
// the machine's own otherwise (RFC 0070 decision 10).
func (c SyncConfig) SyncInterval() time.Duration { return c.SyncIntervalInForce().Value }

// LocalSyncInterval is the configured interval, or the default for one that
// is not a duration of at least MinInterval, which Validate refuses anyway.
// `config get` reads it: a document never changes it.
func (c SyncConfig) LocalSyncInterval() time.Duration {
	if d, err := time.ParseDuration(c.Interval); err == nil && d >= c.MinInterval() {
		return d
	}
	return DefaultSyncInterval
}

// SyncDocument is one document's serial and what became of it.
type SyncDocument struct {
	Serial         int64  `yaml:"serial" json:"serial"`
	AuthorityKeyID string `yaml:"authority_key_id" json:"authority_key_id"`
	At             Time   `yaml:"at" json:"at"`

	// ExpiresAt is the document's own expiry, for an applied one, so that
	// `doctor` can say the authority has gone quiet.
	ExpiresAt Time `yaml:"expires_at,omitempty" json:"expires_at,omitzero"`

	// FleetSchema is the newest fleet row schema an applied document says
	// its authority reads, zero when it says nothing (#551). Local: the
	// row is written in it, and never carries it.
	FleetSchema int `yaml:"fleet_schema,omitempty" json:"fleet_schema,omitempty"`

	// Step, Class and Names say where and why a refused one stopped, and
	// which names it involved. Never the error's text, which can quote a
	// parameter value (decision 23).
	Step  string   `yaml:"step,omitempty" json:"step,omitempty"`
	Class string   `yaml:"class,omitempty" json:"class,omitempty"`
	Names []string `yaml:"names,omitempty" json:"names,omitempty"`

	// OperationID is the operation that applied or refused it, when one
	// ran, whose journal record holds the full account.
	OperationID string `yaml:"operation_id,omitempty" json:"operation_id,omitempty"`

	// Message is the refusal's own text, redacted of secret values, for
	// `sync status`. Local only: it can quote a parameter value, so the
	// fleet row's block is built field by field and never carries it.
	Message string `yaml:"message,omitempty" json:"message,omitempty"`
}

// SyncFetch is what one cycle found at the target.
type SyncFetch struct {
	At     Time        `yaml:"at" json:"at"`
	Result SyncOutcome `yaml:"result" json:"result"`

	// Proxy is the 1-based position, in sync.proxy, of the proxy that
	// carried the fetch, absent when none did (RFC 0066 decision 17). Never
	// its address: this is published in the fleet row, plaintext on the
	// target.
	Proxy int `yaml:"proxy,omitempty" json:"proxy,omitempty"`
}

// SyncOutcome is a cycle's result, as §5.9 names them.
type SyncOutcome string

const (
	SyncOK            SyncOutcome = "ok"
	SyncAbsent        SyncOutcome = "absent"
	SyncUnreachable   SyncOutcome = "unreachable"
	SyncBadSignature  SyncOutcome = "bad-signature"
	SyncUndecryptable SyncOutcome = "undecryptable"
	SyncExpired       SyncOutcome = "expired"
	SyncReplay        SyncOutcome = "replay"
	SyncUnmanageable  SyncOutcome = "unmanageable"
	SyncInvalid       SyncOutcome = "invalid"
	SyncFailed        SyncOutcome = "failed"
	SyncCurrent       SyncOutcome = "current"

	// SyncManagerFirst is a cycle that ended at the document's `manager`:
	// morzer was updated, or its update waits, and nothing else of the
	// document was applied (spec 0089 §5.3). In the cycle's own report only,
	// never in LastFetch, which older managers read in the row.
	SyncManagerFirst SyncOutcome = "manager"
)

// ManageableSettings are the only settings a document may touch, whatever a
// release declares (decision 5, decision 21). Trust, update, sync, policy,
// recipients and targets are never among them.
var ManageableSettings = []string{"installation.domains", "installation.profile"}

// IsManageableSetting reports whether a release may list name in managed.
func IsManageableSetting(name string) bool { return slices.Contains(ManageableSettings, name) }

// DesiredStateKind is a document's kind, which the envelope states.
const DesiredStateKind = "desired-state"

// DesiredStatePrefix is where an installation's documents are, under a
// target's root: one pair per serial (decision 26).
func DesiredStatePrefix(product, installationID string) string {
	return "state/" + product + "/" + installationID + "/"
}

// DesiredStateKeys are the two objects of the document with serial.
func DesiredStateKeys(product, installationID string, serial int64) (doc, sig string) {
	doc = DesiredStatePrefix(product, installationID) + strconv.FormatInt(serial, 10) + ".age"
	return doc, doc + ".minisig"
}

// DesiredStateComment is the signature's trusted comment, which names the
// document in the clear so a machine can drop one meant for another before
// it decrypts anything (RFC 0057 §5.3).
func DesiredStateComment(product, installationID string, serial int64) string {
	return "morzer desired-state product=" + product + " installation=" + installationID +
		" serial=" + strconv.FormatInt(serial, 10)
}

// ParseDesiredStateComment reads DesiredStateComment back. It is read only
// from a trusted comment that verified, so the text is the authority's.
func ParseDesiredStateComment(comment string) (product, installationID string, serial int64, ok bool) {
	fields := strings.Fields(strings.TrimSpace(comment))
	if len(fields) != 5 || fields[0] != "morzer" || fields[1] != "desired-state" {
		return "", "", 0, false
	}
	values := map[string]string{}
	for _, f := range fields[2:] {
		k, v, found := strings.Cut(f, "=")
		if !found {
			return "", "", 0, false
		}
		values[k] = v
	}
	n, err := parseSerial(values["serial"])
	if err != nil || values["product"] == "" || values["installation"] == "" {
		return "", "", 0, false
	}
	return values["product"], values["installation"], n, true
}

// parseSerial reads a serial: a positive whole number in its one decimal
// spelling. `+5` and `05x` are refused rather than read as five, and so are
// `007` and `0`: the pair for a serial is fetched by the name DesiredStateKeys
// spells, so a listing must not take another spelling for it, and zero is
// below every serial an envelope may carry.
func parseSerial(s string) (int64, error) {
	if s == "" || strings.TrimLeft(s, "0123456789") != "" {
		return 0, ValidationError(nil, "serial %q is not a whole number", s)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, ValidationError(err, "serial %q is out of range", s)
	}
	if n <= 0 || strconv.FormatInt(n, 10) != s {
		return 0, ValidationError(nil, "serial %q is not a positive number in its decimal form", s)
	}
	return n, nil
}

// ParseDesiredStateKey reads the serial out of a document's object key, or
// reports that the key is not one.
func ParseDesiredStateKey(prefix, key string) (serial int64, sig bool, ok bool) {
	name, found := strings.CutPrefix(key, prefix)
	if !found || strings.Contains(name, "/") {
		return 0, false, false
	}
	if base, isSig := strings.CutSuffix(name, ".age.minisig"); isSig {
		n, err := parseSerial(base)
		return n, true, err == nil
	}
	if base, isDoc := strings.CutSuffix(name, ".age"); isDoc {
		n, err := parseSerial(base)
		return n, false, err == nil
	}
	return 0, false, false
}

// MinisignKeyID is the id of a minisign public key as minisign prints it: the
// eight id bytes read as a little-endian integer, in uppercase hex. Empty when
// key is not an Ed25519 minisign key, an ML-DSA key included.
func MinisignKeyID(key string) string {
	k, err := ParsePublicKey(key)
	if err != nil || k.Suite != SuiteMinisign || k.Bytes[0] != 'E' || k.Bytes[1] != 'd' {
		return ""
	}
	return k.ID()
}

// AuthorityKeys is `sync.authority`: the authority's public key of each suite
// it signs with, a minisign key among them (RFC 0078 D1). A bare line is one
// key, as every installation before it wrote the setting, and one key is
// written back as that line.
type AuthorityKeys []string

// ParseAuthorityKeys reads the keys `config set sync.authority` and `init
// --sync-authority` take, comma-separated as `sync.proxy`'s list is.
func ParseAuthorityKeys(raw string) AuthorityKeys {
	var out AuthorityKeys
	for k := range strings.SplitSeq(raw, ",") {
		if k = strings.TrimSpace(k); k != "" {
			out = append(out, k)
		}
	}
	return out
}

// String is the keys as `config get` shows them and `config set` takes them.
func (a AuthorityKeys) String() string { return strings.Join(a, ",") }

// Minisign is the minisign key, which a document's trusted comment is checked
// with; empty when there is none.
func (a AuthorityKeys) Minisign() string {
	for _, k := range a {
		if KeySuite(k) == SuiteMinisign {
			return k
		}
	}
	return ""
}

// KeyID is the minisign key's id, which the watermark is kept under: the
// authority is the same one while it is (RFC 0057 decision 27).
func (a AuthorityKeys) KeyID() string { return MinisignKeyID(a.Minisign()) }

// PostQuantum is the keys of every other suite, each of which a document must
// carry a signature by (RFC 0078 §5.4, the authority row).
func (a AuthorityKeys) PostQuantum() []string {
	var out []string
	for _, k := range a {
		if KeySuite(k) != SuiteMinisign {
			out = append(out, k)
		}
	}
	return out
}

// Check holds the keys to the shape a machine can follow: one per suite, and a
// minisign key among them, since until P4 a required signature is minisign's
// (RFC 0078 decision 25). Shape only, as the rest of Validate is: the
// verifier judges each key where one is set.
func (a AuthorityKeys) Check() error {
	seen := map[SignatureSuite]bool{}
	for _, k := range a {
		if strings.TrimSpace(k) == "" {
			// KeySuite reads a blank line as minisign's, so it would stand
			// in for the key every document is checked with.
			return ValidationError(nil, "sync.authority holds a blank key").
				WithHint("pin the authority's keys, comma-separated: `morzer state key generate` prints them")
		}
		suite := KeySuite(k)
		if suite != SuiteMinisign && suite != PurposeDesiredState.suite() {
			// An authority signs with ML-DSA-65 (RFC 0078 §5.3): a key of
			// another suite would refuse every document it publishes.
			return ValidationError(nil, "sync.authority holds a %s key, and an authority signs with %s",
				suite.label(), PurposeDesiredState.suite()).
				WithHint("pin the key `morzer state key generate` printed for the authority")
		}
		if seen[suite] {
			return ValidationError(nil, "sync.authority holds two %s keys, and holds one key per suite", suite.label()).
				WithHint("pin the authority's current key of each suite")
		}
		seen[suite] = true
	}
	if len(a) > 0 && !seen[SuiteMinisign] {
		return ValidationError(nil, "sync.authority holds no minisign key, which every document is still signed with").
			WithHint("pin the authority's minisign key beside its post-quantum one: `morzer state key generate` prints it")
	}
	return nil
}

// UnmarshalYAML reads a bare line as one key, and a sequence as the list.
func (a *AuthorityKeys) UnmarshalYAML(unmarshal func(any) error) error {
	var shape any
	if err := unmarshal(&shape); err != nil {
		return err
	}
	var keys []string
	if _, isList := shape.([]any); isList {
		if err := unmarshal(&keys); err != nil {
			return err
		}
	} else {
		var one string
		if err := unmarshal(&one); err != nil {
			return err
		}
		keys = ParseAuthorityKeys(one)
	}
	*a = keys
	return nil
}

// MarshalYAML writes one key as the bare line it always was.
func (a AuthorityKeys) MarshalYAML() (any, error) {
	if len(a) == 1 {
		return a[0], nil
	}
	return []string(a), nil
}

// UnmarshalJSON reads a string as one key, and an array as the list.
func (a *AuthorityKeys) UnmarshalJSON(data []byte) error {
	var keys []string
	if err := json.Unmarshal(data, &keys); err == nil {
		*a = keys
		return nil
	}
	var one string
	if err := json.Unmarshal(data, &one); err != nil {
		return err
	}
	*a = ParseAuthorityKeys(one)
	return nil
}

// MarshalJSON writes one key as the string it always was.
func (a AuthorityKeys) MarshalJSON() ([]byte, error) {
	if len(a) == 1 {
		return json.Marshal(a[0])
	}
	return json.Marshal([]string(a))
}

// FactsLimit bounds a facts task's output (RFC 0057 §5.10).
const FactsLimit = 64 << 10

// FactsKeys are the facts pair beside an installation's fleet row (decision
// 14): the ciphertext, and its signature by the machine key.
func FactsKeys(product, installationID string) (doc, sig string, err error) {
	row, err := FleetKey(product, installationID)
	if err != nil {
		return "", "", err
	}
	doc = strings.TrimSuffix(row, FleetFileName) + FactsFileName
	return doc, doc + ".minisig", nil
}

// FactsFileName is the facts document's name, beside the fleet row.
const FactsFileName = "facts.age"

// IsFactsKey reports whether key is the facts document beside an
// installation's fleet row, or its signature.
func IsFactsKey(key string) bool {
	dir, ok := strings.CutSuffix(strings.TrimSuffix(key, ".minisig"), FactsFileName)
	if !ok {
		return false
	}
	_, _, err := ParseFleetKey(dir + FleetFileName)
	return err == nil
}

// FactsComment is the facts signature's trusted comment, which names the
// installation, so facts copied beside another installation's row are not
// read as that one's (decision 28).
func FactsComment(product, installationID string) string {
	return "morzer facts product=" + product + " installation=" + installationID
}
