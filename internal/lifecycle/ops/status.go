package ops

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
)

// Status is the answer to "what is deployed and is it working".
//
// It is a plain struct rather than an operation with steps: it mutates
// nothing, takes no lock, and must work even when the installation is broken.
// A status command that fails because the system is unhealthy is a status
// command that is useless exactly when it is needed.
type Status struct {
	Product        string `json:"product"`
	InstallationID string `json:"installation_id"`

	// Mode is empty on a production machine.
	//
	// Shown permanently and prominently rather than as a first-run notice,
	// because the failure mode is a machine nobody remembers the provenance
	// of -- and the moment that matters is months later, when somebody is
	// deciding whether the data on it is real.
	Mode string `json:"mode,omitempty"`

	// Profile is the selection as `installation.profile` takes it,
	// comma-joined; Profiles is the same names as a list (RFC 0053
	// decision 9).
	Profile   string   `json:"profile,omitempty"`
	Profiles  []string `json:"profiles,omitempty"`
	PublicURL string   `json:"public_url,omitempty"`

	// SupportURL is the release's own "where do I get help". Shown here
	// and on a failing doctor check, and nowhere else: appending it to
	// every error hint would put a vendor URL in every log line.
	SupportURL string `json:"support_url,omitempty"`

	// Pointers, not values: encoding/json ignores omitempty on a struct, so
	// a value here emitted a zero-filled object for "no previous release".
	// null says it unambiguously.
	CurrentRelease  *domain.ReleaseRecord `json:"current_release"`
	PreviousRelease *domain.ReleaseRecord `json:"previous_release"`

	// StagedRelease is a release fetched and verified but not installed --
	// a decision waiting for a person, which is exactly the kind of thing
	// that is forgotten if it is not in front of them.
	//
	// A pointer for the same reason the two above are.
	StagedRelease *domain.UpdateCandidate `json:"staged_release,omitempty"`

	// Pending names the parameters an authority's document gave the staged
	// release, which the next update takes (RFC 0058 §5.4); `config list`
	// shows their values.
	Pending []string `json:"pending,omitempty"`

	// Following is the channel this machine watches with nobody present.
	// Absent when it follows none, which is the default.
	Following *Following `json:"following,omitempty"`

	// Notify names where outcomes are reported, never by a value read from
	// a secret. Absent when nothing is.
	Notify []string `json:"notify,omitempty"`

	Services []ports.ServiceState `json:"services"`
	Health   []ports.HealthResult `json:"health,omitempty"`

	LastBackup *BackupSummary `json:"last_backup,omitempty"`
	// BackupOverdue says the newest backup is older than the policy allows:
	// the problem below names its age, this says it to a reader that does
	// not parse prose (spec 0085 row 73).
	BackupOverdue bool                    `json:"backup_overdue,omitempty"`
	LastOperation *domain.OperationRecord `json:"last_operation,omitempty"`

	// NeedsAttention lists the operations that hold the next one back:
	// flagged requires-manual-intervention, left running by a process that
	// died, or interrupted past their point of no return (#856). They keep
	// surfacing here until their resume or an operator's
	// `--clear-intervention` clears them, which is the whole point of the
	// states existing.
	NeedsAttention []Attention `json:"needs_attention,omitempty"`

	// LockHeldBy is set when another operation is running.
	LockHeldBy *ports.LockOwner `json:"lock_held_by,omitempty"`

	// Problems are conditions worth an operator's notice that are not
	// themselves failures of this command.
	Problems []string `json:"problems,omitempty"`

	// Stopped is the operator's `morzer stop` (RFC 0040), shown above the
	// services so a product that is down on purpose does not read as broken.
	Stopped *domain.Stop `json:"stopped,omitempty"`

	// Next is the command to run when nothing has been applied yet, or when
	// an operator has the product stopped: the states where the most useful
	// thing status can say is what comes next.
	Next string `json:"next,omitempty"`
}

// Following is what the update timer does: when it looks at the channel, and
// whether it installs what it finds there.
type Following struct {
	Channel string `json:"channel"`

	// Polled is false when `update.check` is off, and then no timer exists
	// to look: a channel set alone is followed by nothing.
	Polled bool `json:"polled"`

	// Schedule is the timer's OnCalendar expression. Empty is the
	// supervisor's default, a daily tick.
	Schedule  string `json:"schedule,omitempty"`
	AutoApply bool   `json:"auto_apply"`

	// RandomizedDelay is how late a tick may run: the timer's spread, as
	// `update.randomized_delay` resolves it. Zero is none.
	RandomizedDelay domain.Duration `json:"randomized_delay"`

	// Index is the channel's signed index as the last poll recorded it
	// (RFC 0037 decision 30). Absent when the channel never published one.
	Index *ChannelIndexView `json:"index,omitempty"`
}

// Attention is an operation that holds the next one back, with what clears
// it.
type Attention struct {
	domain.OperationRecord

	// Remedy is what clears it, as the refusal of the operation it holds
	// back says: its resume, where that continues it rather than a newer
	// record of its type (#875), or `morzer status --clear-intervention=<id>`.
	Remedy string `json:"remedy"`
}

type BackupSummary struct {
	ID   string      `json:"id"`
	At   domain.Time `json:"at"`
	Age  string      `json:"age"`
	Size int64       `json:"size,omitempty"`
}

// Healthy reports whether everything the manager can see is in order.
func (s Status) Healthy() bool {
	if len(s.NeedsAttention) > 0 {
		return false
	}
	for _, svc := range s.Services {
		if !svc.Running() {
			return false
		}
	}
	for _, h := range s.Health {
		if !h.OK {
			return false
		}
	}
	return true
}

// GetStatus assembles the status report.
//
// Every section degrades independently: a failure to reach Docker records a
// problem and leaves Services empty rather than aborting, so an operator whose
// daemon is down still learns which release is installed and when the last
// backup ran.
func GetStatus(ctx context.Context, d *Deps) (Status, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Status{}, err
	}

	out := Status{
		Product:        inst.Product,
		InstallationID: inst.ID,
		Mode:           string(inst.Mode),
		Profile:        inst.ProfileSetting(),
		Profiles:       inst.Profiles,
		PublicURL:      inst.PublicURL(),
		Stopped:        inst.Stopped,
		Pending:        slices.Sorted(maps.Keys(inst.PendingParameters())),
	}
	if inst.Update.FollowsChannel() {
		out.Following = &Following{
			// Without its password, as every recorded release source
			// is: this is the output an operator pastes into a ticket.
			Channel:   ports.RedactRefCredentials(inst.Update.Channel),
			Polled:    inst.Update.Check,
			Schedule:  inst.Update.Schedule,
			AutoApply: inst.Update.AutoApply,

			RandomizedDelay: domain.Duration(inst.UpdateRandomizedDelay()),
		}
		records, err := d.channelIndexRecords()
		if err != nil {
			out.Problems = append(out.Problems,
				"cannot read the channel indexes: "+domain.AsError(err).Message)
		} else {
			out.Following.Index = channelIndexView(records[out.Following.Channel], d.now())
			out.Problems = append(out.Problems, out.Following.Index.Lines(d.now())...)
		}
	}

	for _, t := range notifyTargets(inst) {
		out.Notify = append(out.Notify, t.Target)
	}

	current, err := d.State.CurrentRelease(ctx)
	switch {
	case err != nil:
		out.Problems = append(out.Problems, "cannot read the current release: "+domain.AsError(err).Message)
	case !current.IsZero():
		out.CurrentRelease = &current
	}

	previous, err := d.State.PreviousRelease(ctx)
	switch {
	case err != nil:
		out.Problems = append(out.Problems, "cannot read the previous release: "+domain.AsError(err).Message)
	case !previous.IsZero():
		out.PreviousRelease = &previous
	}

	candidate, err := d.State.UpdateCandidate(ctx)
	switch {
	case err != nil:
		// Reported like the two release pointers above rather than
		// dropped. This record is what `release prune` consults before
		// removing a staged release, so a corrupt one that `status` did
		// not mention would leave an operator with a refusing prune and
		// no diagnosis.
		out.Problems = append(out.Problems,
			"cannot read the update candidate: "+domain.AsError(err).Message)
	case candidate.IsStaged():
		out.StagedRelease = &candidate
		if candidate.Failed != "" {
			// The timer has stopped trying, and that is a decision
			// waiting for a person exactly as the staged line is.
			out.Problems = append(out.Problems, fmt.Sprintf(
				"%s did not install unattended (%s); the timer leaves it alone "+
					"until the channel moves, and `morzer update --to %s` tries again",
				candidate.Version, candidate.Failed, candidate.Version))
		}
	case candidate.Refused != "" && !refusedWhatRuns(candidate.Refused):
		// A refused candidate is a problem rather than a section: the
		// operator needs to know their channel produced something
		// unusable, and giving it the same line as a staged release
		// would read as "there is an update waiting" when there is not.
		out.Problems = append(out.Problems,
			"the update channel offered something that was refused: "+candidate.Refused)
	}

	// Read before the journal, as needingAttention asks.
	lock := d.deploymentLock(ctx)
	if lock.held {
		owner := lock.owner
		out.LockHeldBy = &owner
	}

	// One read of the journal for all status shows from it: each read
	// costs what the journal holds, which grows with every operation but
	// the facts runs a trim drops (#573, #719). One that cannot be read shows none of it, as before.
	// In the order operations last ran, since a resume keeps its first run's
	// start time and the last operation is the one that ran last (#604).
	recs, err := d.State.Operations(ctx, ports.Filter{LastRun: true})
	if err != nil {
		recs = nil
	}
	if len(recs) > 0 {
		last := recs[0]
		out.LastOperation = &last
	}
	held := d.needingAttention(ctx, recs, lock)
	// From the read above, which serves every field (#573).
	next := d.resumes(ctx, recs, held)
	for _, rec := range held {
		remedy := preflight.NoUnfinishedOperation([]domain.OperationRecord{rec}, next).Run(ctx).Remedy
		out.NeedsAttention = append(out.NeedsAttention, Attention{OperationRecord: rec, Remedy: remedy})
	}

	// Service and health state need a release to know what to look at.
	if out.CurrentRelease != nil {
		rel, relErr := d.resolveCurrentRelease(ctx, *out.CurrentRelease)
		if relErr != nil {
			out.Problems = append(out.Problems, domain.AsError(relErr).Message)
		} else {
			out.SupportURL = rel.Manifest.Metadata.SupportURL
			// Not asked before the first apply: the runtime has no rendered
			// project to describe, and "cannot read service status" was all an
			// operator who had just run `init` got back.
			if neverAppliedIn(recs) {
				out.Next = fmt.Sprintf("`morzer --product %[1]s apply --dry-run` shows what would happen, "+
					"`morzer --product %[1]s apply` starts it", inst.Product)
			} else {
				d.fillRuntimeStatus(ctx, &out, inst, rel)
			}
		}
	} else {
		// `apply` refuses with nothing installed; this is what installs one.
		out.Next = fmt.Sprintf("`morzer --product %s update <bundle>` installs a release and starts it",
			inst.Product)
	}
	if inst.Stopped != nil {
		out.Next = fmt.Sprintf("`morzer --product %s start` brings it back", inst.Product)
	}
	// An operation holding the lock may be the very one named: the first
	// apply, running.
	if out.LockHeldBy != nil {
		out.Next = ""
	}

	if d.Backup != nil {
		d.fillBackupStatus(ctx, &out, inst)
	}

	return out, nil
}

// neverApplied reports a journal that holds operations, none of them one that
// converges the deployment, in any outcome: a first apply that failed may have
// left containers behind, and they are what the operator needs to see. An empty
// or unreadable journal is not that answer, so the runtime is asked as before.
func (d *Deps) neverApplied(ctx context.Context) bool {
	recs, err := d.State.Operations(ctx, ports.Filter{})
	return err == nil && neverAppliedIn(recs)
}

// neverAppliedIn is neverApplied for a journal already read.
func neverAppliedIn(recs []domain.OperationRecord) bool {
	if len(recs) == 0 {
		return false
	}
	for _, rec := range recs {
		switch rec.Type {
		case domain.OpTypeApply, domain.OpTypeUpdate, domain.OpTypeRollback, domain.OpTypeRestore,
			domain.OpTypeStart:
			return false
		}
	}
	return true
}

func (d *Deps) fillRuntimeStatus(ctx context.Context, out *Status, inst domain.Installation, rel domain.Release) {
	read := d.readRuntime(ctx, inst, rel)
	if read.err != nil {
		out.Problems = append(out.Problems, domain.AsError(read.err).Message)
		return
	}
	out.Services = read.services
	out.Health = read.health
	if read.healthErr != nil {
		out.Problems = append(out.Problems, domain.AsError(read.healthErr).Message)
	}
}

// runtimeRead is what the runtime said about a release, kept apart from
// "could not ask": `status` lists both as problems, and the metrics export
// tells them apart (RFC 0047 decision 9).
type runtimeRead struct {
	cfg      ports.RuntimeConfig
	services []ports.ServiceState
	health   []ports.HealthResult

	// err is the runtime's configuration that could not be built, or a
	// runtime that did not answer. healthErr is probes that could not be
	// specified; probes that ran and failed are results.
	err       error
	healthErr error
}

func (d *Deps) readRuntime(ctx context.Context, inst domain.Installation, rel domain.Release) runtimeRead {
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return runtimeRead{err: err}
	}

	services, err := d.Runtime.Status(ctx, cfg)
	if err != nil {
		// The adapter's message already names what failed; prefixing it
		// again produced "cannot read service status: cannot read
		// service status".
		return runtimeRead{cfg: cfg, err: err}
	}
	out := runtimeRead{cfg: cfg, services: services}

	// Health probes are only meaningful once something is running.
	// Probing a stopped deployment would report a wall of connection
	// refusals that say nothing the service list has not already said.
	if len(rel.Manifest.HealthChecksOn(d.platform())) == 0 || !anyRunning(services) || inst.Stopped != nil {
		return out
	}

	// A short bound: status reports the current state, it does not wait
	// for a desired one.
	probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	specs, err := d.checkSpecs(inst, rel, nil, "", domain.OpTypeApply)
	if err != nil {
		out.healthErr = err
		return out
	}
	if results, err := d.Health.CheckOnce(probeCtx, specs); err == nil {
		out.health = results
	}
	return out
}

// isUp reports whether a container is running, healthy or not. An unhealthy
// one is up: it answers a probe, holds its ports and reads the secrets, and
// counting it as down skipped the probe that would have said why (#292).
// ServiceState.Running, which an unhealthy container fails, is the question
// whether a service is well.
func isUp(s ports.ServiceState) bool { return s.State == "running" }

// anyRunning reports whether a container is up. A one-off run still going
// counts: it reads the rendered secrets, and may hold a port (#704).
func anyRunning(services []ports.ServiceState) bool {
	return slices.ContainsFunc(services, isUp)
}

func (d *Deps) fillBackupStatus(ctx context.Context, out *Status, inst domain.Installation) {
	backups, err := d.Backup.List(ctx)
	if err != nil || len(backups) == 0 {
		return
	}

	latest := backups[0]
	age := d.now().Sub(latest.At.Time)
	out.LastBackup = &BackupSummary{
		ID:   latest.ID,
		At:   latest.At,
		Age:  age.Round(time.Minute).String(),
		Size: latest.Size,
	}

	// The same declaration `doctor`'s backup.freshness honours (RFC 0030
	// row 5), read here too because `status` is the command run far more
	// often: a problem printed on every status of a machine whose backups
	// are somebody else's job is the permanent warning, in the louder place.
	//
	// LastBackup above is still reported. The age is a fact; calling it a
	// problem is the judgement this declines to make.
	// Resolved the way `doctor` resolves it, through the same constant.
	//
	// This read the field directly and skipped the problem when it was zero,
	// which is the state of every installation that predates the field --
	// migrations do not fill defaults in. So `doctor` warned after 48 hours
	// and `status` said nothing, about the same backup, on the same machine.
	// And not on a product stopped since the backup was taken, as doctor.
	if stale := inst.Policy.StaleBackupAfter.Or(domain.DefaultStaleBackupAfter); age > stale &&
		!inst.Policy.SkipScheduledBackups && !d.backupHoldsStop(ctx, inst, latest) {
		out.BackupOverdue = true
		out.Problems = append(out.Problems,
			"the most recent backup is "+age.Round(time.Hour).String()+" old")
	}
}

// ClearIntervention marks a requires-manual-intervention operation as
// resolved, or writes off a record a stopped process left journaled as
// running.
//
// It is deliberately explicit and deliberately manual: the flag exists to stop
// automation proceeding over a state a human has not looked at, so nothing but
// a human saying so may clear it. The resolution is journaled as a new record
// rather than by editing the old one, and it carries intervention_cleared_at:
// a trim keeps only an operation's latest record (#719), so that flag is what
// says intervention was ever needed.
func ClearIntervention(ctx context.Context, d *Deps, opID string) (Result, error) {
	// The whole acknowledgement runs under the deployment lock. Anything
	// weaker is a snapshot: a probe can say the target's process is dead,
	// a queued `--resume` can then take the lock, finish the operation,
	// and the acknowledgement lands as a stale terminal record over a
	// success. Holding the lock is the only thing that stops a resume,
	// because a resume needs it too. A refused acquisition names whatever
	// actually holds it -- the target if it is genuinely live, an
	// unrelated operation if one is in flight (re-run after it finishes).
	//
	// It asks for no abandoned holder, as withLock does: a task a killed
	// process left running is the person's to write off here, by the name
	// they gave or as the only one.
	release, err := d.Locker.Acquire(ctx, "deployment", ports.LockOptions{
		Owner: ports.LockOwner{
			PID:       os.Getpid(),
			Type:      "clear-intervention",
			StartedAt: domain.NewTime(d.now()),
		},
	})
	if err != nil {
		return Result{}, domain.AsError(err).
			WithHint("an operation is in flight; let it finish (or stop its process), then re-run")
	}
	// Logged like withLock's release: a lock that failed to release blocks
	// every later operation, and silence would make that undiagnosable.
	defer func() {
		if err := release(); err != nil {
			logging.FromContext(ctx).Error("cannot release the deployment lock", "error", err)
		}
	}()

	// Selected under the lock, so the record acknowledged is the record
	// that exists now -- not one that finished while this command started.
	unfinished, err := d.State.UnfinishedOperations(ctx)
	if err != nil {
		return Result{}, err
	}

	// Every record that holds the next operation back can be acknowledged:
	// one flagged for manual intervention, one a dead process left journaled
	// as running, and one interrupted past its point of no return (#810).
	// The last two, when the step they stopped in is not safe to repeat,
	// `--resume` rightly refuses, leaving this as the only road back. A
	// *live* running operation cannot appear here: it holds the lock this
	// command just acquired.
	var target *domain.OperationRecord
	for i := range unfinished {
		if opID == "" || unfinished[i].ID == opID {
			target = &unfinished[i]
			break
		}
	}
	if target == nil {
		if opID != "" {
			return Result{}, domain.Usage(
				"operation %s is not flagged for manual intervention, nor abandoned mid-run, "+
					"nor interrupted past its point of no return", opID)
		}
		return Result{Summary: "no operations require attention"}, nil
	}

	resolved := *target
	resolved.Status = domain.StatusFailed
	resolved.FinishedAt = domain.NewTime(d.now())
	if resolved.Flags == nil {
		resolved.Flags = map[string]string{}
	}
	resolved.Flags["intervention_cleared_at"] = d.now().UTC().Format(time.RFC3339)

	if err := d.State.AppendOperation(ctx, resolved); err != nil {
		return Result{}, err
	}

	// The two acknowledgements are different acts and the operator should
	// be able to tell which one happened: a flag was cleared, or an
	// abandoned run was written off.
	summary := "cleared the manual-intervention flag on operation " + resolved.ID
	switch target.Status {
	case domain.StatusRunning:
		summary = "acknowledged operation " + resolved.ID +
			", which a stopped process left journaled as still running"
	case domain.StatusInterrupted:
		summary = "acknowledged operation " + resolved.ID +
			", which was interrupted past its point of no return"
	}
	return Result{Record: resolved, Summary: summary}, nil
}
