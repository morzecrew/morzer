package ops

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/engine"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// A setting is an installation-level knob, as opposed to a release parameter.
//
// The two are different things wearing similar words. A parameter is declared by
// the vendor, resolved into the deployment and re-created when it changes; a
// setting is the operator's arrangement with the manager -- whether it may
// contact a registry, which reference it watches -- and changes nothing that is
// running.
//
// They share `morzer config` because that is where an operator looks for "change
// a value", and they cannot collide: a parameter name is
// [a-z][a-z0-9_]* (domain.ValidateParameters), so a dotted name is never one.
//
// Until this existed, `update.check` was settable by nothing at all. It shipped
// with an error message telling operators to enable it with `morzer config`,
// which read and wrote release parameters exclusively -- so the feature had an
// off switch, a documented name, and no way to turn it on.
type setting struct {
	Description string

	// Type is what Apply takes, a string where it says none, and Values the
	// permitted ones of an enum: what the console says of it (RFC 0087 row 32).
	Type   domain.ParameterType
	Values []string

	// Trust says it decides whom this machine trusts, so the console only
	// copies its command (RFC 0085 row 2, RFC 0087 row 25).
	Trust bool

	// Read renders the current value, for `config get`.
	Read func(domain.Installation) string

	// Stored renders what the installation records, where Read renders a
	// default in its place. Change detection compares it, so a value equal
	// to the default is still recorded when set and removed when unset.
	Stored func(domain.Installation) string

	// Apply validates the raw text and records it. It takes a pointer
	// because a setting may touch more than the field it names.
	Apply func(context.Context, *Deps, *domain.Installation, string) error

	// Clear returns the setting to its absent state, which is the
	// conservative one for every setting but `release.require_signature`:
	// nothing here defaults to "on", and that one is safe only when on.
	Clear func(*domain.Installation)
}

var settings = map[string]setting{
	"update.check": {
		Type:        domain.ParamBool,
		Description: "contact the vendor's registry unprompted, for `doctor` and `status`",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Update.Check) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Update.Check = v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Update.Check = false },
	},
	"manager.check": {
		Type:        domain.ParamBool,
		Description: "ask GitHub unprompted whether a newer manager is published, for `doctor`",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Update.ManagerCheck) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Update.ManagerCheck = v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Update.ManagerCheck = false },
	},
	"update.prune_releases": {
		Type:        domain.ParamBool,
		Description: "end every update that succeeds by pruning releases past retention.releases, as a sandbox does",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Update.PruneReleases) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Update.PruneReleases = v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Update.PruneReleases = false },
	},
	"update.auto_apply": {
		Type:        domain.ParamBool,
		Description: "install what the channel offers, when the release declares it is recoverable",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Update.AutoApply) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			// The refusal for an installation with no signature policy
			// lives in Installation.Validate rather than here, so it
			// fires wherever the state is written -- including a path
			// that sets the two in the other order.
			i.Update.AutoApply = v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Update.AutoApply = false },
	},
	"backup.schedule": {
		Description: "when scheduled backups run, as a systemd OnCalendar expression",
		Read:        func(i domain.Installation) string { return i.Policy.BackupSchedule },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			schedule := strings.TrimSpace(raw)
			if err := domain.ValidateBackupSchedule(schedule); err != nil {
				return err
			}
			if err := d.checkSchedule(ctx, schedule); err != nil {
				return err
			}
			i.Policy.BackupSchedule = schedule
			return nil
		},
		// Clearing returns the supervisor's default rather than an empty
		// OnCalendar, which systemd refuses to load -- so unsetting this
		// is "back to nightly", not "no backups".
		Clear: func(i *domain.Installation) { i.Policy.BackupSchedule = "" },
	},
	"update.schedule": {
		Description: "when the update timer follows the channel, as a systemd OnCalendar expression",
		Read:        func(i domain.Installation) string { return i.Update.Schedule },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			schedule := strings.TrimSpace(raw)
			if err := domain.ValidateUpdateSchedule(schedule); err != nil {
				return err
			}
			if err := d.checkSchedule(ctx, schedule); err != nil {
				return err
			}
			i.Update.Schedule = schedule
			return nil
		},
		// Back to the daily default, as `backup.schedule` goes back to
		// nightly. Whether the timer exists at all is `update.channel`
		// and `update.check`'s question, not this one's.
		Clear: func(i *domain.Installation) { i.Update.Schedule = "" },
	},
	"update.randomized_delay": {
		Type:        domain.ParamDuration,
		Description: "how long each update tick may wait at random, as a duration in whole seconds such as 30m; 0 for none",
		// The value in force rather than the stored one, because unset
		// means half an hour in production and none on a sandbox.
		Read: func(i domain.Installation) string {
			return domain.Duration(i.UpdateRandomizedDelay()).String()
		},
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			if strings.TrimSpace(raw) == "" {
				i.Update.RandomizedDelay = nil
				return nil
			}
			var delay domain.Duration
			if err := delay.UnmarshalText([]byte(raw)); err != nil {
				return err
			}
			if err := domain.ValidateUpdateRandomizedDelay(delay); err != nil {
				return err
			}
			i.Update.RandomizedDelay = &delay
			return nil
		},
		Stored: func(i domain.Installation) string {
			if i.Update.RandomizedDelay == nil {
				return ""
			}
			return i.Update.RandomizedDelay.String()
		},
		Clear: func(i *domain.Installation) { i.Update.RandomizedDelay = nil },
	},
	"retention.pre_update_backups": {
		Type:        domain.ParamInt,
		Description: "how many of the newest pre-update backups retention keeps; at least 1",
		Read: func(i domain.Installation) string {
			return strconv.Itoa(i.RetentionPreUpdateBackups())
		},
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := strconv.Atoi(strings.TrimSpace(raw))
			if err != nil || n < 1 {
				return domain.Usage("%q is not a count of at least 1", raw).
					WithHint("the newest pre-update backup is never pruned; "+
						"`config unset` returns to the default, %d",
						domain.DefaultRetentionPreUpdateBackups)
			}
			i.Policy.RetainPreUpdateBackups = n
			return nil
		},
		Stored: func(i domain.Installation) string { return strconv.Itoa(i.Policy.RetainPreUpdateBackups) },
		Clear:  func(i *domain.Installation) { i.Policy.RetainPreUpdateBackups = 0 },
	},
	"doctor.schedule": {
		Description: "when the scheduled doctor runs, as a systemd OnCalendar expression",
		Read:        func(i domain.Installation) string { return i.Policy.DoctorSchedule },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			schedule := strings.TrimSpace(raw)
			if err := domain.ValidateDoctorSchedule(schedule); err != nil {
				return err
			}
			if err := d.checkSchedule(ctx, schedule); err != nil {
				return err
			}
			i.Policy.DoctorSchedule = schedule
			return nil
		},
		// Back to the morning default. Whether the timer exists is
		// `doctor.scheduled`'s question and the notify targets'.
		Clear: func(i *domain.Installation) { i.Policy.DoctorSchedule = "" },
	},
	"fleet.schedule": {
		Description: "when the fleet row is published and its facts refreshed, as a systemd OnCalendar expression",
		Read:        func(i domain.Installation) string { return i.Policy.FleetSchedule },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			schedule := strings.TrimSpace(raw)
			if err := domain.ValidateFleetSchedule(schedule); err != nil {
				return err
			}
			if err := d.checkSchedule(ctx, schedule); err != nil {
				return err
			}
			i.Policy.FleetSchedule = schedule
			return nil
		},
		// Back to the hourly default. Whether the timer exists is whether a
		// target does.
		Clear: func(i *domain.Installation) { i.Policy.FleetSchedule = "" },
	},
	// The fleet timer on an interval rather than a calendar (RFC 0070
	// decision 4): one of the two, which checkIntervalSettings asks of the
	// whole command (decision 20).
	"fleet.interval": {
		Type: domain.ParamDuration,
		Description: "how often the fleet row is published and its facts refreshed, a duration of at least 1m, " +
			"in place of fleet.schedule",
		Read: func(i domain.Installation) string {
			if d := i.Policy.LocalFleetInterval(); d > 0 {
				return d.String()
			}
			return ""
		},
		Stored: func(i domain.Installation) string { return i.Policy.FleetInterval },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			interval, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || interval < domain.MinFleetInterval {
				return domain.Usage("%q is not a duration of at least %s", raw, domain.MinFleetInterval)
			}
			i.Policy.FleetInterval = interval.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.FleetInterval = "" },
	},
	// How long an unchanged row is left on a target (#723): the machine's
	// own, which no document sets. Its floor, the interval, is
	// checkIntervalSettings', asked of the whole command.
	"fleet.heartbeat": {
		Type: domain.ParamDuration,
		Description: "the longest an unchanged fleet row is left on a target, a duration of at least 1m and of at " +
			"least fleet.interval; while unset, every run publishes the row",
		Read: func(i domain.Installation) string { return i.Policy.FleetHeartbeat },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			beat, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || beat < domain.MinFleetInterval {
				return domain.Usage("%q is not a duration of at least %s", raw, domain.MinFleetInterval)
			}
			i.Policy.FleetHeartbeat = beat.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.FleetHeartbeat = "" },
	},
	"fleet.interval_min": intervalBoundSetting("fleet.interval", "min", domain.DefaultFleetIntervalMin,
		func(i *domain.Installation) *string { return &i.Policy.FleetIntervalMin }),
	"fleet.interval_max": intervalBoundSetting("fleet.interval", "max", domain.DefaultFleetIntervalMax,
		func(i *domain.Installation) *string { return &i.Policy.FleetIntervalMax }),
	"metrics.textfile": {
		Description: "the node exporter's textfile directory, which a timer writes this installation's metrics into",
		Read:        func(i domain.Installation) string { return i.Policy.MetricsTextfile },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			dir := strings.TrimSpace(raw)
			if dir == "" {
				return domain.Usage("metrics.textfile needs a directory").
					WithHint("to stop exporting, run `morzer config unset metrics.textfile`")
			}
			if err := domain.ValidateMetricsTextfile(dir); err != nil {
				return err
			}
			// Not created: the node exporter decides where it reads, and
			// a directory nothing reads is a quiet failure (decision 10).
			info, err := os.Stat(dir)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				return domain.ValidationError(err, "%s does not exist", dir).
					WithHint("name the directory the node exporter's --collector.textfile.directory reads")
			case err != nil:
				return domain.ValidationError(err, "cannot read %s", dir)
			case !info.IsDir():
				return domain.ValidationError(nil, "%s is not a directory", dir).
					WithHint("name the directory the node exporter's --collector.textfile.directory reads")
			}
			i.Policy.MetricsTextfile = dir
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.MetricsTextfile = "" },
	},
	"doctor.scheduled": {
		Type:        domain.ParamBool,
		Description: "whether doctor runs on a timer, while a notify target or a metrics export is configured",
		Read: func(i domain.Installation) string {
			return strconv.FormatBool(!i.Policy.SkipScheduledDoctor)
		},
		// Positive here and negative in the record, as `backup.scheduled`
		// is and for its reason: a missing field must mean the timer runs.
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Policy.SkipScheduledDoctor = !v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.SkipScheduledDoctor = false },
	},
	"backup.scheduled": {
		Type:        domain.ParamBool,
		Description: "whether this manager runs backups on a timer at all",
		Read: func(i domain.Installation) string {
			return strconv.FormatBool(!i.Policy.SkipScheduledBackups)
		},
		// Positive here, negative in the record, and the mismatch is
		// deliberate at both ends. A field missing from a hand-edited
		// state file must mean "backups happen", which makes the stored
		// name the unsafe direction; a command an operator types reads
		// better as the thing they are turning off. The two meet here
		// and nowhere else.
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Policy.SkipScheduledBackups = !v
			return nil
		},
		// Clearing means scheduled backups, which is the safe direction
		// and the same one an absent field takes.
		Clear: func(i *domain.Installation) { i.Policy.SkipScheduledBackups = false },
	},
	"backup.before_update": {
		Type:        domain.ParamBool,
		Description: "whether an update takes a backup before it changes anything; only a dev-mode installation may turn it off",
		Read: func(i domain.Installation) string {
			return strconv.FormatBool(!i.Policy.SkipBackupBeforeUpdate)
		},
		// Positive here and negative in the record, as `backup.scheduled`
		// is. Off is a sandbox's choice only (RFC 0016 decision 32): on a
		// production machine this backup is what a failed migration is
		// recovered from, and one update can still skip it with
		// `--skip-backup --force`, which the journal records.
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			if !v && !i.IsDev() {
				return domain.Usage("only a dev-mode installation may turn off the pre-update backup").
					WithHint("to skip it for one update, run `morzer update --skip-backup --force`")
			}
			i.Policy.SkipBackupBeforeUpdate = !v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.SkipBackupBeforeUpdate = false },
	},
	"secrets.allow_unencrypted_disk": {
		Type:        domain.ParamBool,
		Description: "render secrets where the disk is checked and found unencrypted: a Mac with FileVault off, or Windows with BitLocker off",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Policy.AllowUnencryptedDisk) },
		// On, which is the less safe state, so it runs as a journalled
		// operation (RFC 0055 decision 5), and `doctor` warns while the
		// disk is unencrypted, where it failed.
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Policy.AllowUnencryptedDisk = v
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.AllowUnencryptedDisk = false },
	},
	"release.require_signature": {
		Trust:       true,
		Type:        domain.ParamBool,
		Description: "refuse any release not signed by a key `morzer release trust` lists",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Policy.RequireSignature) },
		// The rules that need a trusted key and keep `update.auto_apply`
		// off without it cross into other values, so checkSignaturePolicy
		// asks them of the whole command's result rather than here.
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Policy.RequireSignature = v
			return nil
		},
		// Off, which is the less safe state, so an unset is the same
		// downgrade `=false` is: refused under `update.auto_apply` and
		// journalled.
		Clear: func(i *domain.Installation) { i.Policy.RequireSignature = false },
	},
	"installation.domains": {
		Description: "the public names the product is served under, comma-separated, the first canonical; " +
			"a change renders the configuration and re-creates every running service",
		Read: func(i domain.Installation) string { return strings.Join(i.Domains, ",") },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			domains := strings.Split(raw, ",")
			for n := range domains {
				domains[n] = strings.TrimSpace(domains[n])
			}
			if err := domain.ValidateDomains(domains); err != nil {
				return err
			}
			i.Domains = domains
			return nil
		},
		// Rendered as an installation created without a domain is.
		Clear: func(i *domain.Installation) { i.Domains = nil },
	},
	// What `apply --profile` overrides for one run, kept (#286).
	// A comma list, as installation.domains is (RFC 0053 decision 8).
	"installation.profile": {
		Description: "the deployment profiles the release is rendered and started with, comma-separated, " +
			"empty for the base files; a change applies the release under them when the product is running",
		Read: func(i domain.Installation) string { return i.ProfileSetting() },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			var profiles []string
			if raw = strings.TrimSpace(raw); raw != "" {
				profiles = strings.Split(raw, ",")
				for n := range profiles {
					profiles[n] = strings.TrimSpace(profiles[n])
				}
				var err error
				if profiles, err = d.checkProfileDeclared(ctx, *i, profiles); err != nil {
					return err
				}
			}
			i.Profiles = profiles
			return nil
		},
		Clear: func(i *domain.Installation) { i.Profiles = nil },
	},
	"retention.releases": {
		Type: domain.ParamInt,
		Description: "how many releases the store keeps beside the current, previous and staged ones; " +
			"at least 1, and unset follows the release",
		Read: func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainReleases) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				return err
			}
			i.Policy.RetainReleases = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainReleases = 0 },
	},
	"retention.backups": {
		Type:        domain.ParamInt,
		Description: "how many of the newest backups retention keeps; at least 1, and unset follows the release",
		Read:        func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainBackups) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				return err
			}
			i.Policy.RetainBackups = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainBackups = 0 },
	},
	// The installation's only, with no manifest field: how long an audit
	// record is kept is the operator's decision (RFC 0049 decision 6).
	"retention.attestations": {
		Type: domain.ParamInt,
		Description: "how many of the newest attestations this machine keeps; at least 1, and unset keeps " +
			"them all. A statement a backup target should hold and lacks is never removed",
		Read: func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainAttestations) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				// No release declares a count to return to.
				return domain.AsError(err).WithHint("`config unset` keeps every statement")
			}
			i.Policy.RetainAttestations = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainAttestations = 0 },
	},
	// The same count for each backup target: the oldest of this
	// installation's statements past it are removed there (RFC 0082
	// decisions 5 and 6). The installation's only, as above.
	"retention.attestations_remote": {
		Type: domain.ParamInt,
		Description: "how many of this installation's newest attestations each backup target keeps; at " +
			"least 1, and unset removes none. The newest that succeeded, and everything newer, stay",
		Read: func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainAttestationsRemote) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				return domain.AsError(err).WithHint("`config unset` removes nothing from a target")
			}
			i.Policy.RetainAttestationsRemote = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainAttestationsRemote = 0 },
	},
	// How many finished facts runs the journal keeps (#719). The
	// installation's only, as above: no release knows how often a machine
	// refreshes its facts.
	"retention.operations": {
		Type: domain.ParamInt,
		Description: "how many finished facts runs the operation journal keeps; at least 1, and unset keeps " +
			"1000. Every other operation, and any unfinished one, is kept",
		Read: func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainOperations) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				return domain.AsError(err).WithHint("`config unset` keeps the newest 1000")
			}
			i.Policy.RetainOperations = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainOperations = 0 },
	},
	// How many months of the journal's archive stay (#720). The
	// installation's only, as retention.operations is.
	"retention.operations_archive": {
		Type: domain.ParamInt,
		Description: "how many months back from the current one the operation journal's archive keeps; " +
			"at least 1, and unset keeps all of it",
		Read: func(i domain.Installation) string { return countOrEmpty(i.Policy.RetainOperationsArchive) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			n, err := retentionCount(raw)
			if err != nil {
				return domain.AsError(err).WithHint("`config unset` keeps the whole archive")
			}
			i.Policy.RetainOperationsArchive = n
			return nil
		},
		Clear: func(i *domain.Installation) { i.Policy.RetainOperationsArchive = 0 },
	},
	"update.channel": {
		Description: "a mutable reference to follow, e.g. oci://registry.example/demo/bundle:stable",
		Read:        func(i domain.Installation) string { return i.Update.Channel },
		Apply: func(ctx context.Context, d *Deps, i *domain.Installation, raw string) error {
			raw = strings.TrimSpace(raw)
			ref, err := ports.ParseRef(raw)
			if err != nil {
				return err
			}
			if err := d.checkChannelIsFollowable(ctx, ref); err != nil {
				return err
			}
			i.Update.Channel = raw
			return nil
		},
		Clear: func(i *domain.Installation) { i.Update.Channel = "" },
	},

	// Desired state (RFC 0057). Local and root-only: none is manageable by
	// a document (domain.ManageableSettings), so a compromised authority
	// cannot move the machine to another authority or target. Whether
	// sync.enabled has an authority and a target to follow is asked of the
	// whole command's result, by checkSyncPolicy.
	"sync.target": {
		Description: "where this installation's desired-state documents are: a backup target URL, or a git+https:// or git+ssh:// repository",
		Read:        func(i domain.Installation) string { return i.Sync.Target },
		Apply: func(_ context.Context, d *Deps, i *domain.Installation, raw string) error {
			ref, err := ports.SyncTargetURL(strings.TrimSpace(raw))
			if err != nil {
				return err
			}
			// The registry's answer, as `backup target add` gets it: which
			// transports a build has is not this layer's to list.
			if schemes := d.objectSchemes(); schemes != nil && !slices.Contains(schemes, ref.Scheme) {
				return domain.Usage("%s is not a transport this build has", ref.Scheme).
					WithHint("this build supports: %s", strings.Join(schemes, ", "))
			}
			if ref.String() != i.Sync.Target {
				// A tip is another repository's once the target moves,
				// and a document's intervals were set through the old
				// one (RFC 0070 decision 12).
				i.Sync.RefSeen, i.Sync.Intervals = nil, nil
			}
			i.Sync.Target = ref.String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Target, i.Sync.RefSeen, i.Sync.Intervals = "", nil, nil },
	},
	"sync.credentials": {
		Description: "the secret holding sync.target's credential document, as `backup target add --credentials` names one",
		Read:        func(i domain.Installation) string { return i.Sync.Credentials },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			raw = strings.TrimSpace(raw)
			if !domain.ValidSecretName(raw) {
				return domain.Usage("%q is not a secret name", raw)
			}
			i.Sync.Credentials = raw
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Credentials = "" },
	},
	"sync.proxy": {
		Description: "proxies sync.target is reached through, comma-separated, tried in order and never bypassed",
		Read:        func(i domain.Installation) string { return strings.Join(i.Sync.Proxy, ",") },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			var proxies []string
			for _, p := range strings.Split(raw, ",") {
				u, err := domain.ParseProxy(p)
				if err != nil {
					return err
				}
				proxies = append(proxies, u.String())
			}
			i.Sync.Proxy = proxies
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Proxy = nil },
	},
	"sync.proxy_credentials": {
		Description: "secrets holding user:password for the sync.proxy at the same position, comma-separated, empty for none",
		Read:        func(i domain.Installation) string { return strings.Join(i.Sync.ProxyCredentials, ",") },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			logins := strings.Split(raw, ",")
			for n, name := range logins {
				logins[n] = strings.TrimSpace(name)
				if logins[n] != "" && !domain.ValidSecretName(logins[n]) {
					return domain.Usage("%q is not a secret name", logins[n])
				}
			}
			i.Sync.ProxyCredentials = logins
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.ProxyCredentials = nil },
	},
	"sync.authority": {
		Trust: true,
		Description: "the public keys a desired-state document must be signed with, one per suite and " +
			"comma-separated: the authority's minisign key, and its mldsa65 key once it signs with one",
		Read: func(i domain.Installation) string { return i.Sync.Authority.String() },
		// A new authority starts a watermark of its own: a compromised key
		// may have published a very high serial before it was replaced,
		// and every ordinary serial from its successor would be refused
		// against it (decision 27).
		Apply: func(_ context.Context, d *Deps, i *domain.Installation, raw string) error {
			keys := domain.ParseAuthorityKeys(raw)
			if err := d.checkSigningKeys(keys); err != nil {
				return err
			}
			// One key per suite, a minisign one among them: documents
			// are still checked with it, and the post-quantum key is
			// checked beside it (RFC 0078 D1).
			if err := keys.Check(); err != nil {
				return err
			}
			for n, k := range keys {
				keys[n] = canonicalKey(k)
			}
			repinAuthority(&i.Sync, keys)
			return nil
		},
		Clear: func(i *domain.Installation) {
			if len(i.Sync.Authority) > 0 {
				i.Sync.Applied, i.Sync.Refused, i.Sync.RefSeen, i.Sync.Intervals = nil, nil, nil, nil
				i.Sync.Manager = nil
			}
			i.Sync.Authority = nil
		},
	},
	"sync.recipient": {
		Description: "the authority's age recipient, which this machine's published facts are encrypted to",
		Read:        func(i domain.Installation) string { return i.Sync.Recipient },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			raw = strings.TrimSpace(raw)
			if err := agecrypt.ValidateRecipient(raw); err != nil {
				return recipientUsage(err)
			}
			if raw != i.Sync.Recipient {
				// Facts made for another recipient are not offered to
				// this one; the run after this change makes new ones.
				i.Sync.Facts = nil
			}
			i.Sync.Recipient = raw
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Recipient, i.Sync.Facts = "", nil },
	},
	"sync.interval": {
		Type:        domain.ParamDuration,
		Description: "how often the sync timer fetches, a duration of at least 1m, or 10s with a git sync.target; 15m when unset",
		// The machine's own: a document's interval stands in for it while
		// in force, and `sync status` shows that (RFC 0070 decision 10).
		Read:   func(i domain.Installation) string { return i.Sync.LocalSyncInterval().String() },
		Stored: func(i domain.Installation) string { return i.Sync.Interval },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			// The floor for the target is checkSyncPolicy's, asked of the
			// whole command: sync.interval sorts before sync.target, which
			// may be moving to a git repository in the same command.
			interval, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || interval < domain.MinSyncIntervalGit {
				return domain.Usage("%q is not a duration of at least %s", raw, domain.MinSyncIntervalGit).
					WithHint("only a git sync.target takes under %s", domain.MinSyncInterval)
			}
			// Whole seconds, which is what a timer ticks in.
			i.Sync.Interval = interval.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Interval = "" },
	},
	"sync.hint": {
		Description: "a DNS name whose TXT strings the publisher changes after each publish; " +
			"with one, the target is listed only when they changed, or every sync.interval",
		Read: func(i domain.Installation) string { return i.Sync.Hint },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			name := strings.TrimSpace(raw)
			if err := domain.ValidateSyncHint(name); err != nil {
				return err
			}
			if name != i.Sync.Hint {
				i.Sync.Hint, i.Sync.HintSeen = name, nil
			}
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Hint, i.Sync.HintSeen = "", nil },
	},
	"sync.hint_interval": {
		Type:        domain.ParamDuration,
		Description: "how often the sync timer reads sync.hint, a duration of at least 10s; 1m when unset",
		Read:        func(i domain.Installation) string { return i.Sync.LocalSyncHintInterval().String() },
		Stored:      func(i domain.Installation) string { return i.Sync.HintInterval },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			interval, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || interval < domain.MinSyncHintInterval {
				return domain.Usage("%q is not a duration of at least %s", raw, domain.MinSyncHintInterval)
			}
			i.Sync.HintInterval = interval.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.HintInterval = "" },
	},
	"sync.hint_spread": {
		Type: domain.ParamDuration,
		Description: "the most a changed sync.hint waits before the timer lists the target, " +
			"so machines do not all list at once; 30s when unset, never more than sync.interval",
		Read:   func(i domain.Installation) string { return i.Sync.SyncHintSpread().String() },
		Stored: func(i domain.Installation) string { return i.Sync.HintSpread },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			spread, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || spread < 0 {
				return domain.Usage("%q is not a duration of at least 0s", raw)
			}
			i.Sync.HintSpread = spread.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.HintSpread = "" },
	},
	"sync.hint_resolver": {
		Description: "a DNS over HTTPS resolver sync.hint is read through, an https:// URL with no login, " +
			"reached through sync.proxy when it is set; the system resolver when unset",
		Read: func(i domain.Installation) string { return i.Sync.HintResolver },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			resolver := strings.TrimSpace(raw)
			if err := domain.ValidateSyncHintResolver(resolver); err != nil {
				return err
			}
			// What the last resolver saw is not this one's to compare.
			if resolver != i.Sync.HintResolver {
				i.Sync.HintResolver, i.Sync.HintSeen = resolver, nil
			}
			return nil
		},
		Clear: func(i *domain.Installation) {
			if i.Sync.HintResolver != "" {
				i.Sync.HintResolver, i.Sync.HintSeen = "", nil
			}
		},
	},
	"sync.enabled": {
		Type:        domain.ParamBool,
		Description: "fetch and apply desired-state documents on a timer; needs sync.authority and sync.target",
		Read:        func(i domain.Installation) string { return strconv.FormatBool(i.Sync.Enabled) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			v, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return domain.Usage("%q is not a boolean (true or false)", raw)
			}
			i.Sync.Enabled = v
			if !v {
				// Sync off hands the timers back (RFC 0070 decision 12).
				i.Sync.Intervals = nil
			}
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.Enabled, i.Sync.Intervals = false, nil },
	},
	// Whether the authority's document may name this machine's release
	// (RFC 0068 decision 4). Local, as every sync.* setting is; what it
	// needs is asked of the whole command's result, by checkSyncPolicy.
	"sync.allow_release": {
		Type: domain.ParamEnum, Values: []string{domain.AllowReleaseOff, domain.AllowReleaseGated, domain.AllowReleaseUngated},
		Description: "let the authority's document name the release this machine installs from its own channel: " +
			"off, gated (only what the update timer's gate passes) or ungated; " +
			"needs release.require_signature, update.channel and update.check",
		Read: func(i domain.Installation) string {
			if i.Sync.AllowRelease == "" {
				return domain.AllowReleaseOff
			}
			return i.Sync.AllowRelease
		},
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			switch v := strings.TrimSpace(raw); v {
			case domain.AllowReleaseOff:
				i.Sync.AllowRelease = ""
			case domain.AllowReleaseGated, domain.AllowReleaseUngated:
				i.Sync.AllowRelease = v
			default:
				return domain.Usage("%q is not off, gated or ungated", raw).
					WithHint("gated installs only what the update timer's gate would; " +
						"ungated also what is not rollback_safe")
			}
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.AllowRelease = "" },
	},
	// Whether the authority's document may set the sync and fleet intervals
	// (RFC 0070 §5.3), within the bounds below; local, as every sync.*
	// setting is. Turned off, the machine's own intervals are back at once
	// (decision 12).
	"sync.allow_intervals": {
		Type: domain.ParamEnum, Values: []string{domain.AllowIntervalsOff, domain.AllowIntervalsBounded},
		Description: "let the authority's document set sync.interval, sync.hint_interval and fleet.interval, " +
			"each held within its _min and _max: off or bounded",
		Read: func(i domain.Installation) string {
			if i.Sync.AllowIntervals == "" {
				return domain.AllowIntervalsOff
			}
			return i.Sync.AllowIntervals
		},
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			switch v := strings.TrimSpace(raw); v {
			case domain.AllowIntervalsOff:
				if i.Sync.AllowIntervals != "" {
					i.Sync.AllowIntervals, i.Sync.Intervals = "", nil
				}
			case domain.AllowIntervalsBounded:
				i.Sync.AllowIntervals = v
			default:
				return domain.Usage("%q is not off or bounded", raw).
					WithHint("bounded holds each value within the machine's sync.interval_min and _max, and so on")
			}
			return nil
		},
		Clear: func(i *domain.Installation) {
			if i.Sync.AllowIntervals != "" {
				i.Sync.AllowIntervals, i.Sync.Intervals = "", nil
			}
		},
	},
	// Whether the authority's document may name the least morzer this machine
	// runs (spec 0089 row 2); local, as every sync.* setting is. Set on an
	// installation that does not sync too: one binary serves them all.
	"sync.allow_manager": {
		Type: domain.ParamEnum, Values: []string{domain.AllowManagerOff, domain.AllowManagerOn},
		Description: "let an authority's document update morzer on this machine to the release it names: " +
			"off or on; every installation on the machine must have it on",
		Read: func(i domain.Installation) string {
			if i.Sync.AllowManager == "" {
				return domain.AllowManagerOff
			}
			return i.Sync.AllowManager
		},
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			switch v := strings.TrimSpace(raw); v {
			case domain.AllowManagerOff:
				i.Sync.AllowManager = ""
			case domain.AllowManagerOn:
				i.Sync.AllowManager = v
			default:
				return domain.Usage("%q is not off or on", raw)
			}
			return nil
		},
		Clear: func(i *domain.Installation) { i.Sync.AllowManager = "" },
	},
	"sync.interval_min": intervalBoundSetting("sync.interval", "min", domain.DefaultSyncIntervalMin,
		func(i *domain.Installation) *string { return &i.Sync.IntervalMin }),
	"sync.interval_max": intervalBoundSetting("sync.interval", "max", domain.DefaultSyncIntervalMax,
		func(i *domain.Installation) *string { return &i.Sync.IntervalMax }),
	"sync.hint_interval_min": intervalBoundSetting("sync.hint_interval", "min", domain.DefaultSyncHintIntervalMin,
		func(i *domain.Installation) *string { return &i.Sync.HintIntervalMin }),
	"sync.hint_interval_max": intervalBoundSetting("sync.hint_interval", "max", domain.DefaultSyncHintIntervalMax,
		func(i *domain.Installation) *string { return &i.Sync.HintIntervalMax }),
}

// repinAuthority pins keys, as `config set sync.authority` and `init --repair`
// both do. A new minisign key is a new authority: its serials, the ref's tip a
// read under the old key refused (RFC 0069 decision 6) and the intervals the
// old key set (RFC 0070 decision 12) all go. The same authority with a key
// added or taken away keeps its watermark, and its next read is judged afresh
// (.telltale/specs/0078-post-quantum-signatures-beside-minisign-for-releases-updates-and-attestations/logs/rfc-0078.md, PR 6).
func repinAuthority(s *domain.SyncConfig, keys domain.AuthorityKeys) {
	switch {
	case keys.KeyID() != s.Authority.KeyID():
		s.Applied, s.Refused, s.RefSeen, s.Intervals = nil, nil, nil, nil
		s.Manager = nil
	case !slices.Equal(keys, s.Authority):
		s.RefSeen = nil
	}
	s.Authority = keys
}

// intervalBoundSetting is one bound a document's interval for field is held
// within (RFC 0070 §5.4). Its floor for the target kind, and its order
// against the other bound, are checkIntervalSettings', asked of the whole
// command: a bound and a target may move together.
func intervalBoundSetting(field, which string, def time.Duration, at func(*domain.Installation) *string) setting {
	word := map[string]string{"min": "shortest", "max": "longest"}[which]
	return setting{
		Type: domain.ParamDuration,
		Description: fmt.Sprintf("the %s %s the authority's document may set, a duration; %s when unset",
			word, field, def),
		Read: func(i domain.Installation) string {
			if raw := *at(&i); raw != "" {
				return raw
			}
			return def.String()
		},
		Stored: func(i domain.Installation) string { return *at(&i) },
		Apply: func(_ context.Context, _ *Deps, i *domain.Installation, raw string) error {
			d, err := time.ParseDuration(strings.TrimSpace(raw))
			if err != nil || d < time.Second {
				return domain.Usage("%q is not a duration of at least 1s", raw)
			}
			// Whole seconds, which is what a timer ticks in.
			*at(i) = d.Round(time.Second).String()
			return nil
		},
		Clear: func(i *domain.Installation) { *at(i) = "" },
	}
}

// checkSyncPolicy refuses following documents with no key to check them
// against or nowhere to fetch them from, as `update.auto_apply` is refused
// without a signature requirement (RFC 0057 §5.5), and a document naming the
// release without a pinned key, a channel, or the operator's consent to
// contact it (RFC 0068 decision 4). Asked of the whole command's result, as
// checkSignaturePolicy is: settings apply in name order, and `sync.enabled`
// sorts before `sync.target`.
func checkSyncPolicy(before, after domain.Installation) error {
	if err := checkReleasePolicy(before, after); err != nil {
		return err
	}
	if err := checkSyncTargetKind(after); err != nil {
		return err
	}
	if err := checkIntervalSettings(before, after); err != nil {
		return err
	}
	if !after.Sync.Enabled {
		return nil
	}
	switch {
	case len(after.Sync.Authority) == 0:
		return domain.Usage("sync.enabled needs sync.authority, the key a document must be signed with").
			WithHint("set it with `morzer config set sync.authority=<minisign public key>`")
	case after.Sync.Target == "":
		return domain.Usage("sync.enabled needs sync.target, where the documents are").
			WithHint("set it with `morzer config set sync.target=<url> sync.credentials=<secret>`")
	}
	return nil
}

// checkSyncTargetKind holds the interval to its target's floor, and refuses
// a hint beside a git target, whose tick asks the repository whether its ref
// moved (RFC 0069 decision 7).
func checkSyncTargetKind(after domain.Installation) error {
	if after.Sync.Interval != "" {
		if d, err := time.ParseDuration(after.Sync.Interval); err == nil && d < after.Sync.MinInterval() {
			return domain.Usage("sync.interval %s is shorter than %s, the floor for %s", d, after.Sync.MinInterval(), after.Sync.Target).
				WithHint("only a git+https:// or git+ssh:// sync.target ticks more often than every %s", domain.MinSyncInterval)
		}
	}
	if !after.Sync.Git() {
		return nil
	}
	if set := after.Sync.HintsSet(); len(set) > 0 {
		return domain.Usage("%s is not used with a git sync.target", set[0]).
			WithHint("a git target's timer asks the repository whether its ref moved; unset %s", strings.Join(set, ", "))
	}
	return nil
}

// checkIntervalSettings refuses a fleet timer told to run on both a calendar
// and an interval (RFC 0070 decision 20), and a bound below its floor for the
// target kind or above the other bound, a target moved off git under a low
// sync.interval_min included (decision 6), and a fleet.heartbeat shorter than
// the fleet interval (#723).
func checkIntervalSettings(before, after domain.Installation) error {
	if p := after.Policy; p.FleetInterval != "" && p.FleetSchedule != "" {
		return domain.Usage("fleet.interval and fleet.schedule are both set; the fleet timer runs on one").
			WithHint("unset one first, or in the same `morzer config apply` change")
	}
	// Asked only of a command that moves either, so a document's interval
	// past the heartbeat, which leaves it out of force, refuses no other
	// setting.
	if p, was := after.Policy, before.Policy; p.FleetHeartbeat != was.FleetHeartbeat || p.FleetInterval != was.FleetInterval {
		every := after.FleetIntervalInForce().Value
		if beat, err := time.ParseDuration(p.FleetHeartbeat); err == nil && beat < every {
			return domain.Usage("fleet.heartbeat %s is shorter than the fleet interval, %s", beat, every).
				WithHint("set fleet.heartbeat to at least the interval, or unset it, in the same command")
		}
	}
	problems := domain.ValidateIntervalBounds(after)
	if len(problems) == 0 {
		return nil
	}
	// The first by name, so two runs refuse with the same one.
	name := slices.Sorted(maps.Keys(problems))[0]
	err := domain.Usage("%s %s", name, problems[name])
	if name == "sync.interval_min" && !after.Sync.Git() {
		err = err.WithHint("only a git+https:// or git+ssh:// sync.target takes a bound under %s", domain.MinSyncInterval)
	}
	return err
}

// checkReleasePolicy is checkSyncPolicy's half for sync.allow_release: a
// release moved from elsewhere is only one a pinned key signed, from the
// channel the operator follows and consented to contact.
func checkReleasePolicy(before, after domain.Installation) error {
	if !after.Sync.AllowsRelease() {
		return nil
	}
	var missing string
	switch {
	case !after.Policy.RequireSignature || !domain.HasMinisignKey(after.Policy.SigningKeys):
		missing = "release.require_signature"
	case after.Update.Channel == "":
		missing = "update.channel"
	case !after.Update.Check:
		missing = "update.check"
	default:
		return nil
	}
	if before.Sync.AllowsRelease() {
		return domain.Usage("%s cannot be turned off while sync.allow_release is %s", missing, after.Sync.AllowRelease).
			WithHint("turn sync.allow_release off first, or in the same command: "+
				"`morzer config set sync.allow_release=off %s=...`", missing)
	}
	return domain.Usage("sync.allow_release needs %s: a release the authority names is only one "+
		"a pinned vendor key signed, staged from the channel this machine follows", missing).
		WithHint("set release.require_signature=true with a trusted key, update.channel and update.check=true first")
}

// retentionCount reads a retention override. The release's own count is what
// an absent one takes, and the manifest is not loaded to show it, so a value
// is read back as recorded and empty when unset, as `backup.schedule` is.
func retentionCount(raw string) (int, error) {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n < 1 {
		return 0, domain.Usage("%q is not a count of at least 1", raw).
			WithHint("`config unset` returns to the count the release declares")
	}
	return n, nil
}

func countOrEmpty(n int) string {
	if n == 0 {
		return ""
	}
	return strconv.Itoa(n)
}

// checkSignaturePolicy refuses what Installation.Validate would refuse at the
// write, before the lock and with the command that makes it possible
// (RFC 0042 decision 3).
//
// Asked of the installation the whole command produces, not inside one
// setting's Apply: settings apply in name order, so `update.auto_apply=false
// release.require_signature=false` would meet the signature first and be
// refused for a state the same command ends.
func checkSignaturePolicy(before, after domain.Installation) error {
	if after.Policy.RequireSignature && !domain.HasMinisignKey(after.Policy.SigningKeys) {
		// A required signature is a minisign one until RFC 0078's P4.
		return domain.Usage("release.require_signature needs a trusted minisign signing key, and this installation trusts none").
			WithHint("trust the vendor's minisign key first with `morzer release trust add <key>`")
	}
	if !after.Update.AutoApply || after.Policy.RequireSignature {
		return nil
	}
	if before.Policy.RequireSignature {
		return domain.Usage("release.require_signature cannot be turned off while update.auto_apply is on").
			WithHint("turn update.auto_apply off first, or in the same command: " +
				"`morzer config set update.auto_apply=false release.require_signature=false`")
	}
	return domain.Usage("update.auto_apply needs release.require_signature, " +
		"because it hands the vendor unattended root on this machine").
		WithHint("require a signature with `morzer config set release.require_signature=true`, " +
			"after `morzer release trust add <key>` if no key is trusted")
}

// checkSchedule asks the supervisor whether it can run a schedule, before the
// schedule is stored.
//
// The domain bounds the shape -- one line, a sane length -- and stops there on
// purpose; whether `every 5m` is a calendar is systemd's to say. Without this a
// schedule systemd cannot parse was stored, rendered, and left a timer that
// does not load: no scheduled backups, or no unattended updates, from a
// command that exited 0. Refused here, at the door, for the reason
// checkChannelIsFollowable refuses an unwatchable channel.
func (d *Deps) checkSchedule(ctx context.Context, schedule string) error {
	if d.Supervisor == nil {
		return nil
	}
	return d.Supervisor.ValidateSchedule(ctx, schedule)
}

// checkProfileDeclared refuses a selection the installed release cannot deploy
// for this installation's runtime, with the error the render would give, and
// returns it in that release's layering order. `init --profile` refuses the
// same selection against the release it stages.
func (d *Deps) checkProfileDeclared(ctx context.Context, inst domain.Installation, profiles []string) ([]string, error) {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil {
		return nil, err
	}
	if current.IsZero() {
		return nil, domain.InstallationError(nil,
			"no release is installed, so no profile is declared to choose from").
			WithHint("`morzer config unset installation.profile` returns to the base files")
	}
	rel, err := release.Load(current.Root)
	if err != nil {
		return nil, err
	}
	selection, err := rel.Selection(inst.RuntimeName(), profiles, d.platform())
	if err != nil {
		return nil, err
	}
	return selection, d.refuseUnrunnableBootSteps(rel, selection)
}

// checkChannelIsFollowable refuses a reference this manager could never watch.
//
// At configuration time rather than at the first tick, which is the same shape
// as `--skip-backup` requiring `--force`: a machine that accepts a setting and
// then silently does nothing with it is worse than one that refuses the setting.
//
// Only a *capability* answer refuses. A registry that is unreachable right now
// says nothing about whether the reference is followable, and refusing on it
// would make configuring a channel depend on the network being up at that
// moment -- which is exactly the situation an operator is often configuring
// their way out of.
func (d *Deps) checkChannelIsFollowable(ctx context.Context, ref ports.Ref) error {
	peeker, ok := d.Source.(ports.ChannelPeeker)
	if !ok {
		return nil
	}
	if _, err := peeker.Peek(ctx, ref); err != nil && errors.Is(err, domain.ErrUnsupported) {
		return err
	}
	return nil
}

// SettingNames lists what may be set, sorted.
func SettingNames() []string {
	out := slices.Sorted(maps.Keys(settings))
	return out
}

// IsSetting reports whether a name addresses an installation setting rather
// than a release parameter.
func IsSetting(name string) bool {
	_, ok := settings[name]
	return ok
}

// LooksLikeSetting reports whether a name was *meant* as one.
//
// A dotted name can never be a parameter, so `update.chanel` is a typo in a
// setting rather than an unknown parameter -- and telling an operator "the
// release declares no parameter update.chanel" would send them to the manifest
// to look for something that was never going to be there.
func LooksLikeSetting(name string) bool { return strings.Contains(name, ".") }

// IsSettingName is the routing question `config` asks: does this name belong to
// the settings side at all, known or mistyped.
//
// One predicate rather than the pair spelled out at each of `get`, `set` and
// `unset`. They must route a name identically -- an operator who sets
// `update.chanel` and then unsets it has to reach the same refusal both times --
// and three copies of a two-term condition is how that stops being true.
func IsSettingName(name string) bool { return IsSetting(name) || LooksLikeSetting(name) }

// SettingsReport is every installation setting and its current value.
type SettingsReport struct {
	Settings []SettingEntry `json:"settings"`
}

// SettingEntry is one setting as an operator sees it.
type SettingEntry struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`

	// What the console draws beside them, and no JSON output has (RFC 0087 row
	// 32): whether this installation records it, what it is where it does not,
	// what it takes, and whether it decides whom this machine trusts.
	Set     bool                 `json:"-"`
	Default string               `json:"-"`
	Type    domain.ParameterType `json:"-"`
	Values  []string             `json:"-"`
	Trust   bool                 `json:"-"`
}

func (s setting) entry(name string, inst domain.Installation) SettingEntry {
	unset := zeroFor(inst, s)
	return SettingEntry{
		Name: name, Value: s.Read(inst), Description: s.Description,
		Set: s.stored(inst) != s.stored(unset), Default: s.Read(unset),
		Type: cmp.Or(s.Type, domain.ParamString), Values: s.Values, Trust: s.Trust,
	}
}

// profileChoices is how many selections of profiles are listed one by one.
const profileChoices = 12

// withProfiles is installation.profile's entry with what the release installed takes on
// this machine: every selection it accepts, the empty one among them, or past
// profileChoices the names a selection is made of, its type a string's still. Where the
// release cannot be read, the entry is as it was: there are the settings without one.
func (d *Deps) withProfiles(ctx context.Context, inst domain.Installation, e SettingEntry) SettingEntry {
	if e.Name != "installation.profile" {
		return e
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return e
	}
	manifest, err := release.ManifestAt(current.Root)
	if err != nil {
		return e
	}
	decl, ok := manifest.DeclaredRuntimes()[inst.RuntimeName()]
	if !ok {
		return e
	}
	selections, _, all := decl.Selections(d.platform(), profileChoices)
	if !all {
		for _, name := range slices.Sorted(maps.Keys(decl.Profiles)) {
			if runs, _ := decl.ProfileRunsOn(name, d.platform()); runs {
				e.Values = append(e.Values, name)
			}
		}
		return e
	}
	e.Type = domain.ParamEnum
	for _, s := range selections {
		e.Values = append(e.Values, strings.Join(s, ","))
	}
	return e
}

// ListSettings reads them all. Read-only: no lock, no journal.
func ListSettings(ctx context.Context, d *Deps) (SettingsReport, error) {
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return SettingsReport{}, err
	}

	out := SettingsReport{}
	for _, name := range SettingNames() {
		out.Settings = append(out.Settings, d.withProfiles(ctx, inst, settings[name].entry(name, inst)))
	}
	return out, nil
}

// GetSetting reads one.
func GetSetting(ctx context.Context, d *Deps, name string) (SettingEntry, error) {
	s, ok := settings[name]
	if !ok {
		return SettingEntry{}, unknownSetting(name)
	}
	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return SettingEntry{}, err
	}
	return d.withProfiles(ctx, inst, s.entry(name, inst)), nil
}

// SetSettingsOptions is a change to the installation's own knobs.
type SetSettingsOptions struct {
	Options

	Set   map[string]string
	Unset []string
}

// refuseManagedSettings is decision 6 of RFC 0057 for settings, which reads
// the release only when a changed setting could be managed at all.
func (d *Deps) refuseManagedSettings(ctx context.Context, inst domain.Installation, changed []string, force bool) error {
	if force || !inst.Sync.Enabled || !slices.ContainsFunc(changed, domain.IsManageableSetting) {
		return nil
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return err
	}
	rel, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return err
	}
	change := ConfigChange{Settings: map[string]string{}}
	for _, name := range changed {
		change.Settings[name] = ""
	}
	return refuseManagedLocally(inst, rel, true, change, force)
}

// SetSettings records installation settings.
//
// Not an engine operation, and the difference from ConfigSet is the reason: a
// parameter change alters what the containers are running, so it plans, renders,
// re-creates and unwinds. A setting changes what the *manager* does next time.
// There is nothing to converge and nothing to compensate, so wrapping it in a
// six-step pipeline would be ceremony that makes the journal harder to read
// rather than the change safer.
//
// It still takes the deployment lock: two writers of installation state at once
// is how one of them loses their change silently.
//
// Two changes are the exception, and run as a journalled `config` operation
// (RFC 0042 decisions 5 and 9). A domain change reaches the deployment, so it
// renders and re-creates as a parameter change does. The signature requirement
// turned off is a downgrade, and an incident review has to be able to find it.
func SetSettings(ctx context.Context, d *Deps, opts SetSettingsOptions) (Result, error) {
	if len(opts.Set) == 0 && len(opts.Unset) == 0 {
		return Result{}, domain.Usage("nothing to change")
	}

	inst, err := d.loadInstallation(ctx)
	if err != nil {
		return Result{}, err
	}

	next := inst
	var changed []string

	for _, name := range opts.Unset {
		s, ok := settings[name]
		if !ok {
			return Result{}, unknownSetting(name)
		}
		if s.stored(next) == s.stored(zeroFor(next, s)) {
			continue
		}
		s.Clear(&next)
		changed = append(changed, name)
	}

	for _, name := range sortedSettingNames(opts.Set) {
		s, ok := settings[name]
		if !ok {
			return Result{}, unknownSetting(name)
		}
		before := s.stored(next)
		if err := s.Apply(ctx, d, &next, opts.Set[name]); err != nil {
			return Result{}, err
		}
		if s.stored(next) == before {
			continue
		}
		changed = append(changed, name)
	}

	// This pass exists to refuse an unknown name, to reject a value before
	// anything is locked, and to answer a plan. It is *not* the authority on
	// what changed: a plan is the only caller that can be, because it takes
	// no lock and so has nothing fresher to compare against. The real run
	// recomputes the list under the lock.
	slices.Sort(changed)
	if err := checkSignaturePolicy(inst, next); err != nil {
		return Result{}, err
	}
	if err := checkSyncPolicy(inst, next); err != nil {
		return Result{}, err
	}
	if err := d.refuseManagedSettings(ctx, inst, changed, opts.Force); err != nil {
		return Result{}, err
	}

	if opts.DryRun && !journalled(inst, next) {
		if len(changed) == 0 {
			return Result{Summary: "no change: every value already matches"}, nil
		}
		return Result{Summary: "would set " + strings.Join(changed, ", ")}, nil
	}

	// A run that changes no value still reconciles the units, and that is
	// the only reason it does any work at all. Unit installation is the half
	// of a setting change that can fail after the state has been written --
	// leaving a machine whose state says it follows a channel and whose
	// supervisor has no timer -- and without this, repeating the command
	// that failed would match every value, report "no change", and never
	// reach the step that did not finish. Reconciliation is idempotent, so
	// the cost of the ordinary no-op case is one unit comparison.

	opID := d.newOpID()
	var (
		prior  domain.Installation
		plan   settingsPlan
		result engine.Result
		ran    bool
	)
	err = d.withLock(ctx, opID, domain.OpTypeConfig, opts.Options, func(ctx context.Context) error {
		// Re-read under the lock and re-apply, so a concurrent writer's
		// change to a *different* setting is not reverted by this one's
		// copy of the state -- the same reason every other operation
		// re-checks after taking the lock.
		fresh, err := d.loadInstallation(ctx)
		if err != nil {
			return err
		}
		prior = fresh
		// Recomputed against the reloaded state, and it is this answer
		// that decides both the write and the summary. The pre-lock list
		// was computed from a copy another operation may have changed
		// since: `update.check=false` that read false, was set to true
		// by somebody else, and is being set back to false here would
		// look like "no change", skip the write, and leave the operator
		// told their value was already in place while the file says
		// otherwise.
		changed = changed[:0]
		for _, name := range opts.Unset {
			s := settings[name]
			before := s.stored(fresh)
			s.Clear(&fresh)
			if s.stored(fresh) != before {
				changed = append(changed, name)
			}
		}
		for _, name := range sortedSettingNames(opts.Set) {
			s := settings[name]
			before := s.stored(fresh)
			if err := s.Apply(ctx, d, &fresh, opts.Set[name]); err != nil {
				return err
			}
			if s.stored(fresh) != before {
				changed = append(changed, name)
			}
		}
		slices.Sort(changed)
		if err := checkSignaturePolicy(prior, fresh); err != nil {
			return err
		}
		if err := checkSyncPolicy(prior, fresh); err != nil {
			return err
		}
		// Again under the lock: sync turned on while this waited is
		// sync on for this change.
		if err := d.refuseManagedSettings(ctx, prior, changed, opts.Force); err != nil {
			return err
		}

		switch {
		case len(changed) > 0 && journalled(prior, fresh):
			if plan, err = d.planSettings(ctx, prior, fresh); err != nil {
				return err
			}
			ran = true
			result, err = d.Engine.Run(ctx, engine.Operation{
				ID:          opID,
				Type:        domain.OpTypeConfig,
				Description: "set " + strings.Join(changed, ", "),
				Steps:       plan.steps,
				Flags:       settingsFlags(prior, fresh),
			}, d.engineOptions(opts.Options, fresh.ID, nil))
			if err != nil {
				return err
			}
		case opts.DryRun:
		case len(changed) > 0:
			if err := d.saveInstallation(ctx, fresh); err != nil {
				return err
			}
		}
		if opts.DryRun {
			return nil
		}
		// After the state, not before: the units are derived from it,
		// and a crash between the two leaves a timer that the next
		// setting change reconciles rather than a state nothing polls.
		if err := d.refreshUnits(ctx, fresh); err != nil {
			return err
		}
		d.retireMetricsFiles(ctx, prior, fresh)
		return nil
	})
	if ran {
		d.notifyFinished(ctx, opID, domain.OpTypeConfig, result.Record, err)
		if plan.render && !opts.DryRun {
			attestConfig(ctx, d, result.Record, prior, plan.rel, result.State, nil)
		}
	}
	if err != nil {
		return Result{Record: result.Record}, err
	}

	if len(changed) == 0 {
		return Result{Summary: "no change: every value already matches"}, nil
	}
	out := Result{Record: result.Record, Summary: settingsSummary(changed, plan, opts.DryRun)}
	if !opts.DryRun {
		out.Facts = d.refreshFacts(ctx, false)
	}
	return out, nil
}

// journalled reports whether a change runs as an operation rather than a
// write: see SetSettings.
func journalled(before, after domain.Installation) bool {
	return !slices.Equal(before.Domains, after.Domains) || !sameProfiles(before.Profiles, after.Profiles) ||
		signatureDropped(before, after) || unencryptedDiskAllowed(before, after) ||
		!slices.Equal(before.Sync.Authority, after.Sync.Authority) || intervalsDropped(before, after)
}

// intervalsDropped is a change that hands the timers back from the
// authority's document to the machine (RFC 0070 decision 12).
func intervalsDropped(before, after domain.Installation) bool {
	return before.Sync.IntervalsInForce() && after.Sync.Intervals == nil
}

func unencryptedDiskAllowed(before, after domain.Installation) bool {
	return !before.Policy.AllowUnencryptedDisk && after.Policy.AllowUnencryptedDisk
}

func signatureDropped(before, after domain.Installation) bool {
	return before.Policy.RequireSignature && !after.Policy.RequireSignature
}

// settingsFlags is the journal's record of a downgrade (RFC 0042 decision 5).
// It records a change of the sync authority too, which hands the machine to
// whoever holds the new key (RFC 0057 decision 4).
func settingsFlags(before, after domain.Installation) map[string]string {
	flags := map[string]string{}
	if signatureDropped(before, after) {
		flags["release.require_signature"] = "false"
	}
	if unencryptedDiskAllowed(before, after) {
		flags["secrets.allow_unencrypted_disk"] = "true"
	}
	if !slices.Equal(before.Sync.Authority, after.Sync.Authority) {
		flags["sync.authority"] = after.Sync.Authority.String()
	}
	if intervalsDropped(before, after) {
		flags["sync.intervals"] = "dropped"
	}
	if len(flags) == 0 {
		return nil
	}
	return flags
}

// settingsPlan is what a journalled setting change runs, and what its summary
// may claim.
type settingsPlan struct {
	steps []engine.Step

	// domains is whether the domain list changed, profile whether the
	// profile did. render is whether a release is installed to render them
	// for, rel that release.
	domains bool
	profile bool
	render  bool
	rel     domain.Release

	stopped  bool
	services []string

	// converged is whether a profile change applies the release, under the
	// profile named.
	converged bool
	under     string
}

// planSettings is RFC 0042 §5.2's three steps: record the installation, render
// the configuration, re-create every running service. The last two only for a
// domain change, and the last is left out when nothing runs to re-create: under
// a stop, `start` runs `apply`, which starts every service with the new value.
//
// Forced, because no release declares which services read the domain, and a
// plain `up` re-creates only those whose Compose definition changed. One that
// reads the domain from a rendered file would keep the old value.
//
// A profile change on a running product is apply's steps under the new profile
// instead, since it adds and removes services, which re-creating the running
// ones cannot (#286). Every container is re-created, for the reason above. The
// restore point before them brings the old profile's services back if a step
// fails, after the configuration compensator has put its files back.
func (d *Deps) planSettings(ctx context.Context, before, after domain.Installation) (settingsPlan, error) {
	plan := settingsPlan{steps: []engine.Step{stepRecordSettings(d, before, after)}}
	plan.domains = !slices.Equal(before.Domains, after.Domains)
	plan.profile = !sameProfiles(before.Profiles, after.Profiles)
	if !plan.domains && !plan.profile {
		return plan, nil
	}
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return plan, err
	}
	if plan.rel, err = release.Load(current.Root); err != nil {
		return plan, err
	}
	plan.render = true
	if plan.stopped = after.Stopped != nil; !plan.stopped {
		// The deployment as it stands, under the profile it runs. A
		// runtime that cannot answer refuses a profile change, which
		// counted as nothing running would record a topology it never
		// deployed.
		var err error
		if plan.services, err = d.runningServices(ctx, before, plan.rel); err != nil && plan.profile {
			return plan, err
		}
	}
	if plan.profile && len(plan.services) > 0 {
		plan.converged, plan.under = true, profileName(after.Profiles)
		plan.steps = append(plan.steps, convergeUnderProfiles(d, before, after, current, plan.rel)...)
		return plan, nil
	}
	plan.steps = append(plan.steps, stepRenderConfiguration(d, after, plan.rel, Options{}))
	if !plan.profile && len(plan.services) > 0 {
		plan.steps = append(plan.steps, stepRecreateServices(d, before, after, plan.rel, plan.services))
	}
	return plan, nil
}

// convergeUnderProfiles is a profile change on a running product: a restore
// point that brings the old profiles' services back on failure, then apply's
// steps under the new profiles. staged runs between the two, so that its undo
// comes before the restore point's: `config apply` puts its secrets back there,
// before the restore point renders them for the old services (RFC 0056 §5.4).
func convergeUnderProfiles(
	d *Deps, before, after domain.Installation, current domain.ReleaseRecord, rel domain.Release,
	staged ...engine.Step,
) []engine.Step {
	keep := stepRestorePoint(d, func(context.Context) (domain.Installation, error) { return before, nil }, current, true, "")
	keep.Description = "keep " + profileName(before.Profiles) + " to bring back on failure"
	steps := append([]engine.Step{keep}, staged...)
	// Apply's checks abort, since in `apply` nothing before them needs
	// undoing. Here the profile is already recorded. Not record-state, which
	// fails with the new profile's services up under the new profile's
	// record.
	for _, step := range applySteps(d, after, rel, Options{ForceRecreate: true}) {
		if step.OnFailure == engine.Abort && step.ID != "record-state" {
			step.OnFailure = engine.Compensate
		}
		steps = append(steps, step)
	}
	return steps
}

// runningServices names each service with a running container, once however
// many replicas it has, an unhealthy one included: it reads the domain too. A runtime that cannot answer is the error, which a
// domain change takes as nothing running, as `config set` does: nothing is
// re-created.
func (d *Deps) runningServices(
	ctx context.Context, inst domain.Installation, rel domain.Release,
) ([]string, error) {
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return nil, err
	}
	states, err := d.Runtime.Status(ctx, cfg)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, st := range states {
		if !st.OneOff && isUp(st) && !slices.Contains(out, st.Name) {
			out = append(out, st.Name)
		}
	}
	slices.Sort(out)
	return out, nil
}

// settingsSummary says what a change did, in the tense it happened in, and for
// a domain or profile change what it reached.
func settingsSummary(changed []string, plan settingsPlan, dryRun bool) string {
	names := strings.Join(changed, ", ")
	tense := func(done, planned string) string {
		if dryRun {
			return planned
		}
		return done
	}
	switch {
	case !plan.domains && !plan.profile:
		return tense("set ", "would set ") + names
	case !plan.render:
		return tense("set ", "would set ") + names + "; no release is installed, so there is nothing to render"
	case plan.stopped:
		return tense("set ", "would set ") + names + tense(" and rendered", " and render") +
			" the configuration; the product is stopped, so its services " +
			tense("see", "would see") + " it on `morzer start`"
	case plan.converged:
		return tense("set ", "would set ") + names + tense(" and applied ", " and apply ") +
			plan.rel.Name() + " " + plan.rel.Version().String() + " under " + plan.under
	case len(plan.services) > 0:
		return tense("set ", "would set ") + names + tense(", rendered", ", render") +
			" the configuration and " + tense("re-created ", "re-create ") + strings.Join(plan.services, ", ")
	default:
		return tense("set ", "would set ") + names + tense(" and rendered", " and render") +
			" the configuration; nothing is running, so it " + tense("takes", "would take") +
			" effect on the next `morzer apply`"
	}
}

// unitParams is which units this installation should have.
//
// One computation, two callers, and the second is why it is a function.
// `refreshUnits` writes the set and `doctor` checks it; two spellings of "does
// this machine want a timer" would agree the day they were written and
// disagree on the day an operator ran `doctor` to find out why the timer they
// configured is missing. Worse, they disagreed in the direction that trains
// somebody to ignore the check: doctor walked the *removal* superset and
// reported the conditional pairs as "not installed" on every ordinary machine.
// checkManagerBinary refuses units that would run, as root, a manager binary
// another user could replace: whoever could would run as root at the next
// timer tick. Only in the production layout, where the units are systemd's;
// under --root they are files in a tree nothing runs.
func (d *Deps) checkManagerBinary() error {
	if !d.unitsRun() || d.ManagerPath == "" {
		return nil
	}
	uid, user := d.unitUser()
	who, err := d.replaceableByOthers(d.ManagerPath, uid)
	if err != nil || who == "" {
		return err
	}
	hint := d.managerInstallHint("run this again")
	if hint == "" {
		hint = fmt.Sprintf("install the manager where only root can replace it, then run this again with that copy: "+
			"curl -fsSL https://morzecrew.github.io/morzer/install.sh | sudo sh -s -- --version %s --dir /usr/local/bin",
			d.ManagerVersion)
	}
	return domain.Preflight(nil, "the units would run %s as %s, and %s", d.ManagerPath, user, who).WithHint("%s", hint)
}

// schedulePeriod is the supervisor's shortest period for schedule, zero when it
// has none or cannot answer: the timer then keeps its greatest delay, as it did
// before, rather than an operation failing over a spread.
func (d *Deps) schedulePeriod(ctx context.Context, schedule string) time.Duration {
	if d.Supervisor == nil {
		return 0
	}
	period, err := d.Supervisor.SchedulePeriod(ctx, schedule)
	if err != nil {
		return 0
	}
	return period
}

func (d *Deps) unitParams(ctx context.Context, inst domain.Installation) ports.UnitParams {
	return ports.UnitParams{
		Product:     inst.Product,
		ManagerPath: d.ManagerPath,
		ConfigPath:  d.Paths.InstallationFile(),

		// From the installation, which is the whole point of the field
		// existing there. It used to come from an `init` flag and be
		// stored nowhere, so every reconciliation after `init` rendered
		// the default and moved an operator's maintenance window.
		BackupSchedule: inst.Policy.BackupSchedule,

		// Each calendar timer's spread fits its schedule: no more than a
		// third of the shortest gap between runs, so a five-minute
		// schedule is not pushed fifteen minutes (.telltale/logs/timer-delay.md).
		BackupPeriod: d.schedulePeriod(ctx, inst.Policy.BackupSchedule),
		FleetPeriod:  d.schedulePeriod(ctx, inst.Policy.FleetSchedule),
		DoctorPeriod: d.schedulePeriod(ctx, inst.Policy.DoctorSchedule),

		// The one unit pair that was unconditional (RFC 0030 row 4). A
		// machine whose backups are taken at the storage layer declares
		// it, and then has no timer to disable rather than a timer it
		// must keep disabling. Same polarity as the field it comes
		// from, so neither spelling has to be read backwards.
		SkipBackupTimer: inst.Policy.SkipScheduledBackups,

		// Both, not either. A timer exists to poll, and polling is
		// gated by `update.check` (RFC 0016 §5.6) -- so a machine with a
		// channel and checking off would install a unit that fails every
		// night on a refusal, which is how an operator learns to ignore
		// the unit.
		UpdateTimer: inst.Update.FollowsChannel() && inst.Update.Check,

		// The operator's window, as the backup schedule above is
		// (RFC 0016 decision 25). It was never set here, so every
		// machine ticked at 03:30 whatever anybody wanted.
		UpdateSchedule: inst.Update.Schedule,

		// A sandbox polls its vendor's own registry, so the jitter
		// that spreads customers across that registry protects nobody
		// and turns "every five minutes" into "every five to
		// thirty-five" (RFC 0016 decision 26). An operator's
		// `update.randomized_delay` wins in either mode (decision 31).
		SkipUpdateJitter: inst.UpdateRandomizedDelay() == 0,
		UpdateJitter:     inst.UpdateRandomizedDelay(),

		// A target to publish to is the whole precondition (RFC 0026
		// P4). There is no second flag gating this the way `update.check`
		// gates the poll: a fleet row is derived entirely from what this
		// machine already computes, goes to a target the operator chose,
		// and reveals nothing to anybody who could not already read that
		// target. The phone-home question that made update checking
		// opt-in does not arise.
		// Or a git sync.target, where the row goes in place of the
		// backup targets (RFC 0069 decision 8).
		FleetTimer:    inst.FleetTimerExists(),
		FleetSchedule: inst.Policy.FleetSchedule,
		// In place of the schedule when set, a document's included
		// (RFC 0070 §5.2).
		FleetInterval: inst.FleetIntervalInForce().Value,

		// While sync is on, and only then (RFC 0057 §5.8): a timer
		// with no authority to follow would fetch nothing it could use.
		SyncTimer:    inst.Sync.Enabled,
		SyncInterval: inst.Sync.TimerInterval(),

		// Whenever someone is configured to be told or its findings are
		// exported, and not when the operator turned it off (RFC 0043
		// decision 4, RFC 0047 decision 3): a scheduled `doctor` with
		// neither writes only to the journal.
		DoctorTimer: (inst.Notify.HasTargets() || inst.Policy.MetricsTextfile != "") &&
			!inst.Policy.SkipScheduledDoctor,
		DoctorSchedule: inst.Policy.DoctorSchedule,

		// The metrics pair, carrying the directory it writes into
		// (RFC 0047 decisions 2 and 15).
		MetricsDir: inst.Policy.MetricsTextfile,

		// Whenever the runtime keeps its services' logs itself, which
		// nothing else rotates (#661).
		RotateLogs: d.rotatesLogs(),

		// Named by the runtime, so the units wait for its engine without
		// this layer saying which one it is (RFC 0023 row 14).
		EngineUnit: d.engineUnit(),
	}
}

// rotatesLogs says the runtime keeps its services' logs itself.
func (d *Deps) rotatesLogs() bool {
	_, ok := d.Runtime.(ports.LogRotator)
	return ok
}

// engineUnit is the unit the runtime's engine runs as, and empty for a runtime
// that names none.
func (d *Deps) engineUnit() string {
	if namer, ok := d.Runtime.(ports.EngineUnitNamer); ok {
		return namer.EngineUnit()
	}
	return ""
}

// refreshUnits makes the installed unit set match what the installation
// declares.
//
// It exists because the update timer is generated from a setting rather than
// from a flag at `init`: an operator who configures a channel a month later must
// get a timer, and one who clears it must stop having one. Units installed only
// at creation would make the second impossible, and a machine polling a channel
// nobody has configured any more is a phone-home with no owner.
//
// Reconciliation, not installation: the units this installation should have are
// written, and every *managed* unit not among them is removed. ManagedUnitNames
// is deliberately the superset for exactly this -- it is what lets a machine
// that once followed a channel have its timer taken away without the lifecycle
// layer knowing what a timer is called.
//
// A host with no supervisor is not an error. That is the same host that gets no
// units at `init`, and a container deployment is a legitimate one.
// reconcileUnitsAfterConverge rewrites the units to what this manager writes,
// after an apply, start or update succeeded. Without it a unit an older manager
// wrote keeps its contents (RFC 0040 decision 13), and one this version adds,
// such as the doctor timer, waits for an unrelated setting to change. Not at
// boot: `apply --startup` runs inside the product's own unit, and the next
// command an operator runs reconciles. A failure warns and changes nothing
// about the operation's outcome.
func (d *Deps) reconcileUnitsAfterConverge(ctx context.Context) {
	inst, err := d.State.LoadInstallation(ctx)
	if err == nil {
		err = d.refreshUnits(ctx, inst)
	}
	if err != nil {
		d.warnf("the systemd units were not reconciled: %s; `morzer doctor` reports any that differ",
			domain.AsError(err).Message)
	}
}

func (d *Deps) refreshUnits(ctx context.Context, inst domain.Installation) error {
	// A Mac's sync tick leaves a document's timer change to the next
	// command run outside it, marked pending meanwhile
	// (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U4).
	if d.unitsDeferred(ctx, inst) {
		return nil
	}
	// Only root reaches a Mac's jobs, so a command run without sudo writes
	// none and leaves the rewrite marked for one that can. On Linux a
	// systemd that cannot be reached is not in use, as doctor's
	// system.units says, and has no timers to wait for.
	if d.platform() == "darwin" && d.Supervisor != nil && !d.Supervisor.Available(ctx) {
		return nil
	}
	if err := d.writeUnits(ctx, inst); err != nil {
		return err
	}
	return d.unitsWritten(ctx)
}

func (d *Deps) writeUnits(ctx context.Context, inst domain.Installation) error {
	if d.Supervisor == nil || !d.Supervisor.Available(ctx) {
		// A tree under --root gets no units (#821), so the warning's remedy
		// would install none: doctor's system.boot-steps says it runs none
		// (#858).
		if d.unitsRun() {
			d.warnBootStepsNotInstalled(ctx, inst)
		}
		return nil
	}

	// A machine that manages no units keeps managing none. `init
	// --install-units=false` is a supported choice -- a container, a host
	// where this does not run as root -- and installing units into it now
	// would be the manager overruling a decision somebody already made.
	installed, err := d.Supervisor.InstalledUnits(ctx, inst.Product)
	if err != nil {
		return err
	}
	if len(installed) == 0 {
		d.warnBootStepsNotInstalled(ctx, inst)
		// A step unit left from when it did would run at every boot with
		// nothing reconciling it (decision 32).
		return d.removeAllStepUnits(ctx)
	}

	if err := d.checkManagerBinary(); err != nil {
		return err
	}

	// EnableNew, and this is the line RFC 0030 row 1 is about.
	//
	// A reconciliation runs because a *setting* changed -- a channel, a
	// schedule, a backup target -- and it is here to make unit contents and
	// unit existence match that. Enablement travelled on the same call, so
	// `systemctl disable demo-backup.timer` held until the next unrelated
	// `config set` and was then undone with no message. A unit this call
	// creates is still enabled, because a timer nobody has seen yet is not
	// a decision anybody has made.
	// It removes the step units the applied state no longer declares too.
	units, err := d.installUnits(ctx, inst, ports.EnableNew)
	if err != nil {
		return err
	}

	wanted := make(map[string]bool, len(units))
	for _, unit := range units {
		wanted[unit.Name] = true
	}
	var stale []string
	for _, name := range d.Supervisor.ManagedUnitNames(inst.Product) {
		if !wanted[name] {
			stale = append(stale, name)
		}
	}
	if len(stale) > 0 {
		return d.Supervisor.RemoveUnits(ctx, stale)
	}
	return nil
}

func (s setting) stored(inst domain.Installation) string {
	if s.Stored != nil {
		return s.Stored(inst)
	}
	return s.Read(inst)
}

// zeroFor returns the installation with one setting cleared, so "already at its
// absent value" can be asked without a second Read function per setting.
func zeroFor(inst domain.Installation, s setting) domain.Installation {
	s.Clear(&inst)
	return inst
}

// sortedSettingNames orders a change so two runs report the same list, and so
// a failure part-way through fails on the same setting each time.
func sortedSettingNames(m map[string]string) []string {
	out := slices.Sorted(maps.Keys(m))
	return out
}

func unknownSetting(name string) error {
	return domain.Usage("no installation setting named %q", name).
		WithHint("settable: %s", strings.Join(SettingNames(), ", "))
}
