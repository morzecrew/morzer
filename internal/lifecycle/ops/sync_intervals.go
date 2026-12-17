package ops

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
)

// A desired-state document sets how often its machine syncs and reports, within
// bounds the machine sets (RFC 0070). State keeps what the applied document
// asked (domain.SyncIntervals); what is in force is computed from it and the
// bounds wherever it is read, so the units, doctor, `sync status` and the row
// all read the same interval.

// syncJobKey marks a context as the sync timer's own tick.
type syncJobKey struct{}

// withinSyncJob is ctx inside the sync timer's own tick.
func withinSyncJob(ctx context.Context) context.Context {
	return context.WithValue(ctx, syncJobKey{}, true)
}

// unitsDeferred says the units are not rewritten from here: on launchd,
// reloading the sync job stops the tick that is reloading it, and a plist
// written without the reload reads as unchanged to the next command, which
// would then never reload it. So while a document's timer change waits to be
// written, a Mac's tick writes no unit and leaves them to the next command
// run outside the job (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U4). With none waiting,
// the sync job's plist is unchanged and the tick writes as it always has.
func (d *Deps) unitsDeferred(ctx context.Context, inst domain.Installation) bool {
	return d.platform() == "darwin" && ctx.Value(syncJobKey{}) != nil && inst.Sync.UnitsPending
}

// intervalsRecord is what the record step writes of a document's `sync` and
// `fleet` sections: what it asked, and refused as not-allowed on a machine
// whose operator did not set sync.allow_intervals (decision 16). Nil when it
// has neither, which hands the timers back (decision 7).
func intervalsRecord(asked *DesiredIntervals, serial int64, keyID string, at domain.Time, allowed bool) *domain.SyncIntervals {
	if asked == nil {
		return nil
	}
	text := func(d time.Duration) string {
		if d <= 0 {
			return ""
		}
		return d.String()
	}
	r := &domain.SyncIntervals{
		Serial: serial, AuthorityKeyID: keyID, At: at, State: domain.IntervalsApplied,
		Interval: text(asked.Interval), HintInterval: text(asked.HintInterval), FleetInterval: text(asked.FleetInterval),
	}
	if !allowed {
		r.State, r.Class = domain.IntervalsRefused, domain.IntervalsNotAllowed
	}
	return r
}

// intervalChanges names each interval whose value in force differs between
// before and after, with where it comes from after: "sync.interval
// (document)". A change here runs the cycle's operation even when no value
// does (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U1).
func intervalChanges(before, after domain.Installation) []string {
	var out []string
	was := before.IntervalsInForce()
	for n, now := range after.IntervalsInForce() {
		if now.Value == was[n].Value && now.Document == was[n].Document {
			continue
		}
		source := "local"
		if now.Document {
			source = "document"
		}
		out = append(out, now.Name+" ("+source+")")
	}
	return out
}

// intervalFlags is the journal's record of the intervals a cycle put in force
// and those it held to a bound, by name (decision 11).
func intervalFlags(changed []string, after domain.Installation) map[string]string {
	flags := map[string]string{}
	if len(changed) == 0 {
		return flags
	}
	names := make([]string, len(changed))
	for n, c := range changed {
		names[n], _, _ = strings.Cut(c, " ")
	}
	flags["intervals"] = strings.Join(names, ",")
	if v := after.IntervalsVerdict(); v != nil && after.Sync.IntervalsInForce() && len(v.Clamped) > 0 {
		clamped := make([]string, len(v.Clamped))
		for n, c := range v.Clamped {
			clamped[n] = c.Name
		}
		flags["clamped"] = strings.Join(clamped, ",")
	}
	return flags
}

// timersChanged reports whether a timer runs at another interval after than
// before: the units are rewritten for it (decision 9).
func timersChanged(before, after domain.Installation) bool {
	return before.Sync.TimerInterval() != after.Sync.TimerInterval() ||
		before.FleetIntervalInForce().Value != after.FleetIntervalInForce().Value
}

// intervalsLapsing reports whether the applied document has expired while its
// intervals are recorded (decision 19).
func intervalsLapsing(s domain.SyncConfig, now time.Time) bool {
	r, a := s.Intervals, s.Applied
	return r != nil && a != nil && a.Serial == r.Serial && a.AuthorityKeyID == r.AuthorityKeyID &&
		!a.ExpiresAt.IsZero() && !now.Before(a.ExpiresAt.Time)
}

// settleIntervals is every cycle's first step, a dry run's excepted: the
// applied document's intervals lapse at its expiry, with a warning line and no
// operation (U5), and units a document's timer change left unwritten are
// written (U2). Before the fetch, so a tick the hint or an unchanged ref skips,
// and one whose target does not answer, settle them too. Nothing here fails
// the cycle: a lock another operation holds leaves it to the next one.
func (d *Deps) settleIntervals(ctx context.Context, opts SyncOptions) {
	if opts.DryRun {
		return
	}
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return
	}
	retry := func(i domain.Installation) bool { return i.Sync.UnitsPending && !d.unitsDeferred(ctx, i) }
	if !intervalsLapsing(inst.Sync, d.now()) && !retry(inst) {
		return
	}
	err = d.withLock(ctx, d.newOpID(), domain.OpTypeConfig, opts.Options, func(ctx context.Context) error {
		inst, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		if intervalsLapsing(inst.Sync, d.now()) {
			before := inst
			inst.Sync.Intervals = nil
			if timersChanged(before, inst) {
				inst.Sync.UnitsPending = true
			}
			if err := d.saveInstallation(ctx, inst); err != nil {
				return err
			}
			d.warnf("the intervals desired-state document %d set lapsed with it at %s; this machine's own are in force",
				before.Sync.Intervals.Serial, before.Sync.Applied.ExpiresAt.Format(time.RFC3339))
		}
		if retry(inst) {
			if err := d.refreshUnits(ctx, inst); err != nil {
				d.warnf("the timers were not rewritten: %s; the next sync tick tries again", domain.AsError(err).Message)
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, domain.ErrLocked) {
		d.warnf("cannot settle the intervals the authority set: %s", domain.AsError(err).Message)
	}
}

// unitsWritten clears the mark once the units are rewritten. Under the lock,
// as every caller of refreshUnits is.
// syncNowCommand is the command that rewrites units left waiting: with sudo on
// a Mac, where only root reaches launchd's jobs, and as administrator on
// Windows, where only an administrator reaches the scheduled tasks.
func (d *Deps) syncNowCommand() string {
	if d.platform() == "darwin" || d.platform() == "windows" {
		return d.asAdministrator("morzer sync now")
	}
	return "`morzer sync now`"
}

func (d *Deps) unitsWritten(ctx context.Context) error {
	inst, err := d.loadInstallation(ctx)
	if err != nil || !inst.Sync.UnitsPending {
		return err
	}
	inst.Sync.UnitsPending = false
	return d.saveInstallation(ctx, inst)
}

// IntervalStatus is one interval in force and where it came from, as `sync
// status` prints it (decision 10).
type IntervalStatus struct {
	Name  string `json:"name"`
	Value string `json:"value"`

	// Source is local or document; Serial the document, and Bound the one
	// its value was held to.
	Source string `json:"source"`
	Serial int64  `json:"serial,omitempty"`
	Bound  string `json:"bound,omitempty"`
}

// Describe is the value and its source, as one line says it.
func (s IntervalStatus) Describe() string {
	if s.Source != "document" {
		return s.Value + " (local)"
	}
	line := s.Value + " (document " + strconv.FormatInt(s.Serial, 10)
	if s.Bound != "" {
		line += ", held to " + s.Name + "_" + s.Bound
	}
	return line + ")"
}

// intervalStatuses are the intervals in force a timer reads: the hint's only
// while a hint is set, the fleet's only while the fleet timer runs on one.
func intervalStatuses(inst domain.Installation) []IntervalStatus {
	var out []IntervalStatus
	serial := int64(0)
	if inst.Sync.Intervals != nil {
		serial = inst.Sync.Intervals.Serial
	}
	for _, in := range inst.IntervalsInForce() {
		switch {
		case in.Name == "sync.hint_interval" && inst.Sync.Hint == "",
			in.Name == "fleet.interval" && (in.Value <= 0 || !inst.FleetTimerExists()):
			continue
		}
		s := IntervalStatus{Name: in.Name, Value: in.Value.String(), Source: "local"}
		if in.Document {
			s.Source, s.Serial, s.Bound = "document", serial, in.Bound
		}
		out = append(out, s)
	}
	return out
}

// intervalsSummary is what a cycle did with the document's intervals, in a
// few words, for its one line.
func intervalsSummary(v *domain.FleetSyncIntervals, dryRun bool) string {
	switch {
	case v == nil:
		return ""
	case v.State == domain.IntervalsRefused:
		return "; its intervals refused (" + v.Class + ")"
	}
	line := "; " + strings.Join(v.Names, ", ") + " from the document"
	if dryRun {
		line = "; would put " + strings.Join(v.Names, ", ") + " from the document in force"
	}
	for _, c := range v.Clamped {
		line += ", " + c.Name + " held to its " + c.Bound
	}
	return line
}
