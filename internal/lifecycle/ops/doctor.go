package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/logging"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/preflight"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// DoctorReport is the result of a diagnostic run. `doctor --json` is a
// supported monitoring contract, so this shape is stable.
type DoctorReport struct {
	Results []events.CheckResult `json:"results"`
	Worst   events.CheckStatus   `json:"worst"`

	Summary struct {
		OK   int `json:"ok"`
		Warn int `json:"warn"`
		Fail int `json:"fail"`
	} `json:"summary"`

	// SupportURL is the release's own "where do I get help", present only
	// when something actually failed.
	//
	// Conditional on purpose. An operator whose system is fine does not
	// need a support link, and a link printed on every clean run is a link
	// nobody reads on the one run that mattered. It is also why this is
	// not appended to every error hint: that would be a vendor URL in
	// every log line.
	SupportURL string `json:"support_url,omitempty"`

	// NotRun names the checks LocalDoctor left out. `doctor` runs them all
	// and never sets it.
	NotRun []string `json:"not_run,omitempty"`
}

// ExitCode maps the worst result onto the process exit status.
//
// A warning exits zero: warnings are advisory, and a monitoring system that
// paged on every "the release was tested on a different Ubuntu" would be
// turned off within a week.
func (r DoctorReport) ExitCode() int {
	if r.Worst == events.CheckFail {
		return domain.ExitPreflight
	}
	return domain.ExitSuccess
}

// Doctor runs read-only diagnostics.
//
// Nothing here mutates and nothing takes the lock: doctor must work while an
// operation is running, and must work when the installation is too broken for
// any other command to load it. Every check that cannot run reports itself as
// a failed check rather than aborting the run.
func Doctor(ctx context.Context, d *Deps) (DoctorReport, error) {
	return doctor(ctx, d, nil)
}

// offMachine are the checks that reach off this machine through a port the
// operator console never calls -- the release source, a backup target, the
// object store backup targets and the sync target are read through, the
// manager feed -- or that write a probe (RFC 0073 decisions 4 and 24).
var offMachine = map[string]bool{
	"release.update-available":     true, // the release source
	"manager.version":              true, // the manager feed
	"backup.target-reachable":      true, // a backup target
	"backup.target-freshness":      true,
	"backup.attestations-pushed":   true, // the object store
	"backup.attestations-retained": true,
	"network.sync_repository":      true,
	"runtime.file-sharing":         true, // writes in the data directory
}

// LocalDoctor is Doctor without the checks that reach the release source, a
// backup target, the object store or the manager feed, or that write a probe,
// for the console's doctor panel. The report names the ones it left out, so
// none of them reads as passed.
func LocalDoctor(ctx context.Context, d *Deps) (DoctorReport, error) {
	return doctor(ctx, d, offMachine)
}

func doctor(ctx context.Context, d *Deps, skip map[string]bool) (DoctorReport, error) {
	// Deliberately not wired to the event bus. For `apply` the checks are
	// progress and streaming them is useful; for `doctor` they *are* the
	// result, and the command renders them grouped by category. Publishing
	// as well would print every check twice.
	runner := preflight.NewRunner(nil)
	var notRun []string
	checks := slices.DeleteFunc(d.doctorChecks(ctx), func(c preflight.Check) bool {
		if skip[c.ID] {
			notRun = append(notRun, c.ID)
		}
		return skip[c.ID]
	})

	report := runner.Run(ctx, checks)
	if err := interrupted(ctx); err != nil {
		return DoctorReport{}, err
	}

	out := DoctorReport{Results: report.Results, Worst: report.Worst, NotRun: notRun}
	if report.Worst == events.CheckFail {
		out.SupportURL = d.supportURL(ctx)
	}
	for _, res := range report.Results {
		switch res.Status {
		case events.CheckOK:
			out.Summary.OK++
		case events.CheckWarn:
			out.Summary.Warn++
		case events.CheckFail:
			out.Summary.Fail++
		}
	}
	return out, nil
}

// DoctorUnattended is the scheduled `doctor` (RFC 0043 §5.4): it sends the
// outbox, runs every check, and notifies one `doctor.finished` naming the
// checks that warn or fail. A run where every check passes notifies nothing.
func DoctorUnattended(ctx context.Context, d *Deps) (DoctorReport, error) {
	// First, so `notify.outbox` reports what is still waiting after it.
	sent, err := d.sendOutbox(ctx)
	if err != nil {
		logging.FromContext(ctx).Warn("cannot send the notification outbox", "error", err)
	} else if sent != (OutboxReport{}) {
		logging.FromContext(ctx).Info(sent.Summary())
	}
	// After the outbox, which needs no engine: a notification queued at
	// boot leaves before a login all the same.
	if err := d.scheduledRun(ctx, domain.StampDoctor, false); err != nil {
		return DoctorReport{}, err
	}

	report, err := Doctor(ctx, d)
	if err != nil {
		return report, err
	}
	product := ""
	if inst, err := d.loadInstallation(ctx); err == nil {
		product = inst.Product
	}
	if ev, ok := doctorFinished(product, report.Results); ok {
		d.notify(ctx, ev)
	}
	// Only the scheduled run writes the doctor file (RFC 0047 decision 11).
	if inst, err := d.loadInstallation(ctx); err == nil {
		d.writeDoctorMetrics(ctx, inst, report.Results)
	}
	return report, nil
}

// doctorFinished is the run's one event, naming the checks that are not ok, or
// none when every check passed (RFC 0043 decision 6).
func doctorFinished(product string, results []events.CheckResult) (events.Event, bool) {
	var notOK []events.CheckResult
	for _, res := range results {
		if res.Status != events.CheckOK {
			notOK = append(notOK, res)
		}
	}
	if len(notOK) == 0 {
		return events.Event{}, false
	}
	return events.DoctorFinished(product, notOK), true
}

// supportURL is what the installed release says about getting help, or "".
//
// Quiet about every failure: this runs when something is already wrong, and a
// diagnostic that fails to produce a support link because it could not read a
// manifest has made a bad moment worse for no gain.
func (d *Deps) supportURL(ctx context.Context) string {
	current, err := d.State.CurrentRelease(ctx)
	if err != nil || current.IsZero() {
		return ""
	}
	rel, err := d.resolveCurrentRelease(ctx, current)
	if err != nil {
		return ""
	}
	return rel.Manifest.Metadata.SupportURL
}

// doctorChecks assembles the check list, adapting to how much of the
// installation is readable.
func (d *Deps) doctorChecks(ctx context.Context) []preflight.Check {
	checks := []preflight.Check{
		d.checkInstallationReadable(),
	}

	// Before the installation is loaded, and kept whether or not it can be:
	// these two are about the machine, and the machine is exactly what an
	// operator is asking about when the answer above is "you have three
	// installations and named none". Refusing wholesale would take the
	// diagnostic away at the moment the diagnosis is available.
	if d.StateFor != nil {
		checks = append(checks, d.checkMachineInstallations(), d.checkMachinePorts())
	}
	// The Mac's, so said whether or not the installation reads.
	if d.platform() == "darwin" {
		checks = append(checks, checkMacRouting())
	}

	inst, instErr := d.loadInstallation(ctx)
	if instErr != nil {
		// Without an installation there is nothing else worth checking:
		// every remaining question is about a deployment that does not
		// exist yet. Tool availability is still useful, though, because
		// it is what `init` will need next.
		//
		// Which tools those are is asked of the wired adapter rather than
		// named here. This branch used to say `tools.Docker`, which is the
		// lifecycle layer deciding which runtime this machine will use --
		// RFC 0023 §2.2 listed it as one of the two leaks a vocabulary
		// checker structurally cannot find, because the sentence contains
		// no runtime's name. `sops` stays spelled: the secret provider is
		// not the runtime, and nothing about a second runtime changes it.
		checks = append(checks, d.installToolChecks()...)
		return append(checks, d.sopsHybridChecks(&events.CheckResult{})...)
	}

	checks = append(checks,
		d.checkUnfinishedOperations(),
		preflight.Directories(d.withSecretsDirMode(d.Paths.ManagedDirs())),
		d.checkIdentity(),
		d.checkSecretsDecryptable(),
	)
	// What the probe found is read by crypto.secrets, later in the run.
	var probed events.CheckResult
	checks = append(checks, d.sopsHybridChecks(&probed)...)
	checks = append(checks,
		d.checkRecoveryRecipient(),
		d.checkSecretsOnEphemeralStorage(),
		d.checkSigningIdentity(),
		d.checkPQSigningIdentity(),
		d.checkInstallationFileMatchesState(),
		d.checkDiskSpace(),
		d.checkReleasesRetained(inst),
		d.checkFetchStaging(),
		d.checkStagedInputs(),
		d.checkSync(inst),
		d.checkSyncHint(inst),
		d.checkSyncRelease(inst),
		d.checkFleetSchema(inst),
	)
	if inst.Sync.Git() {
		checks = append(checks, d.checkSyncRepository(inst))
	}
	if d.DiskEncrypted != nil {
		checks = append(checks, d.checkDiskEncryption(inst))
	}
	if d.RunDirWriters != nil {
		checks = append(checks, d.checkRunDirParent())
	}
	// Only a runtime whose engine reads the host's files as one user settles
	// a docker CLI; under launchd none is (RFC 0074 decision 61).
	if _, ok := d.Runtime.(ports.FileSharingProber); ok && d.EngineCLI != nil {
		checks = append(checks, d.checkEngineCLI(), d.checkEngineVersion())
	}
	if prober, ok := d.Runtime.(ports.FileSharingProber); ok && d.SelectedEngineUser() != nil {
		checks = append(checks, d.checkFileSharing(prober, false))
	}
	if prober, ok := d.engineScopeProber(); ok {
		checks = append(checks, d.checkEngineScope(prober))
	}
	if check, ok := d.checkToolFloors(); ok {
		checks = append(checks, check)
	}

	// Whether the product expects its backups off the machine (RFC 0061
	// §5.3). A release that cannot be read reads as one that does not: its
	// own check fails already, and a second finding about the same
	// manifest gives the operator nothing more to do.
	var expectsOffMachine bool
	current, currentErr := d.State.CurrentRelease(ctx)
	if currentErr != nil {
		// A record that is there and will not read is not a machine that
		// never installed a release, and an operator told it was would
		// reinstall over one (#236).
		checks = append(checks, d.checkReleaseRecordUnreadable(currentErr),
			d.checkConfigDrift(inst, domain.Release{}, "the current release record cannot be read"),
			d.checkDefinitionDrift(inst, domain.Release{}, "the current release record cannot be read"))
	} else if current.IsZero() {
		checks = append(checks, d.checkNoReleaseInstalled(),
			d.checkConfigDrift(inst, domain.Release{}, "no release is installed"),
			d.checkDefinitionDrift(inst, domain.Release{}, "no release is installed"))
	} else if rel, err := d.resolveCurrentRelease(ctx, current); err != nil {
		checks = append(checks, d.checkReleaseBroken(current, err),
			d.checkConfigDrift(inst, domain.Release{}, "the installed release cannot be read"),
			d.checkDefinitionDrift(inst, domain.Release{}, "the installed release cannot be read"))
	} else {
		expectsOffMachine = rel.Manifest.ExpectsOffMachine(inst.RuntimeName())
		checks = append(checks, preflight.Architecture(rel.Manifest.Requirements),
			preflight.Platform(rel.Manifest.Requirements, d.platform()))
		checks = append(checks, preflight.Tools(d.Tools, rel.Manifest.ToolsFor(inst.RuntimeName()))...)
		checks = append(checks,
			preflight.CPUs(rel.Manifest.Requirements.CPUs),
			preflight.RequiredParameters(rel.Manifest.Parameters, inst.Parameters),
			d.checkRequiredSecrets(rel),
			d.checkSecretRotation(rel),
			d.checkSecretOwners(rel),
			d.checkConfigDrift(inst, rel, ""),
			d.checkRegistryReachable(rel),
			d.checkImagesLocal(rel),
			// The same check `apply` refuses on, asked where an
			// operator can act on it: "the bundle carries this
			// image and it is not loaded" is a condition with a
			// remedy, which is what runtime.images-local never had.
			preflight.BundledImages(rel.Manifest.BundledImageRefs(), d.imagePresence()),
			d.checkServices(inst, rel),
			d.checkDefinitionDrift(inst, rel, ""),
			d.checkHealth(inst, rel),
		)
		checks = append(checks, d.hostChecks(inst, rel)...)
		if d.Paths.UserLayout() {
			checks = append(checks, d.checkUnprivilegedPorts(inst, rel))
		}
		if d.Runtime != nil {
			checks = append(checks,
				d.checkVolumeHelperImage(inst, rel),
				d.checkVolumeCoverage(inst, rel),
				d.checkEnvDelivered(inst, rel),
			)
			if d.Backup != nil {
				checks = append(checks, d.checkBackupGrowth(inst, rel))
			}
		}
		// Last of the installation's, so the vendor's group follows the
		// manager's. Fatal as declared: a failing one fails doctor as a
		// built-in failure does (RFC 0045 decision 4).
		env := d.preflightEnv(inst, rel, domain.Version{}, "", ports.HookOperationDoctor)
		checks = append(checks, d.vendorChecks(rel, env, true)...)
	}

	// Registered outside the release-loaded branch on purpose. CheckForUpdate
	// needs the persisted release record and its source ref, not a bundle
	// that parses -- so an installation whose release root is broken or
	// temporarily unreachable should still be told a fixed version exists.
	// Inside that branch, a broken release silently removed the check.
	checks = append(checks, d.checkUpdateAvailable(inst), d.checkManagerVersion(inst), d.checkMetricsTextfile(inst))
	if d.Paths.UserLayout() {
		checks = append(checks, d.checkLinger())
	}
	if inst.Update.FollowsChannel() {
		checks = append(checks, d.checkChannelIndex(inst))
	}
	if !inst.Sources.IsZero() && d.Secrets != nil {
		checks = append(checks, d.checkSourceCredentials(inst))
	}
	checks = append(checks, checkMode(inst))
	checks = append(checks, d.cryptoChecks(inst, &probed)...)
	if migrator, ok := d.Secrets.(ports.SecretSuiteMigrator); ok {
		checks = append(checks, d.checkSecretMigration(inst, migrator))
	}
	checks = append(checks, d.checkIdentityAside())
	if d.Runtime != nil {
		checks = append(checks, d.checkDeclaredRuntime(inst))
	}

	if d.Supervisor != nil {
		checks = append(checks, d.checkUnits(inst), d.checkUnitsManagerBinary(inst))
		// Steps run on Linux alone (RFC 0075 decision 27; RFC 0079 §5.9).
		if d.platform() == "linux" {
			checks = append(checks, d.checkBootSteps(inst))
		}
	}
	if d.Backup != nil {
		checks = append(checks, d.checkLastBackup(inst))
	}
	// With no target configured the check probes nothing, so it needs no
	// registry: a build that wires none still warns for a product
	// expecting off-machine backups.
	if d.Targets != nil || !inst.Backup.HasTargets() {
		checks = append(checks, d.checkBackupTargets(inst, expectsOffMachine))
	}
	if d.Targets != nil && inst.Backup.HasTargets() && d.Backup != nil {
		checks = append(checks, d.checkBackupTargetFreshness(inst))
	}
	if d.Objects != nil || !inst.Backup.HasTargets() {
		checks = append(checks, d.checkAttestationsPushed(inst))
	}
	if d.Objects != nil && inst.Backup.HasTargets() {
		checks = append(checks, d.checkAttestationsRetained(inst))
	}
	if inst.Notify.HasTargets() {
		checks = append(checks, d.checkNotifyTargets(inst))
	}
	// And while entries wait with no target left to send them, which a
	// removal that could not delete them leaves behind.
	if waiting, _ := outboxNames(d.Paths.NotifyOutboxDir(), ""); inst.Notify.HasTargets() || len(waiting) > 0 {
		checks = append(checks, d.checkOutbox())
	}

	return checks
}

func (d *Deps) checkInstallationReadable() preflight.Check {
	return preflight.Check{
		ID:          "config.installation",
		Category:    preflight.CategoryConfig,
		Description: "installation configuration is valid",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			// Asked first, because on a machine with several
			// installations every path below this line belongs to
			// the placeholder product. Without it `doctor` -- the
			// command an operator runs precisely when they cannot
			// tell what is wrong -- reported that /etc/morzer holds
			// no installation and advised creating one.
			if err := d.noSelection(); err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			exists, err := d.State.InstallationExists(ctx)
			if err != nil {
				return preflight.Fail("check the permissions on "+d.Paths.ManagerDir(),
					"cannot read the installation state: %v", domain.AsError(err).Message)
			}
			if !exists {
				return preflight.Fail("run `morzer init` to create an installation",
					"no installation at %s", d.Paths.EtcDir)
			}
			inst, err := d.State.LoadInstallation(ctx)
			if err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			// One an import kept before imports refused it (#596).
			// It still loads; it cannot name its backups or its
			// statements on a target.
			if err := domain.ValidateInstallationID(inst.ID); err != nil {
				return preflight.Warn(
					"import it again from an export whose id has the shape a manager "+
						"mints; until then its backups and statements reach no target",
					"%s", domain.AsError(err).Message)
			}
			return preflight.OK("%s (%s)", inst.Product, inst.ID)
		},
	}
}

// checkInstallationFileMatchesState catches the one confusing failure this
// layout allows: an operator edits /etc/<product>/installation.yaml, sees no
// effect, and cannot tell whether the edit was wrong, the file is wrong, or the
// manager is broken.
//
// Nothing reads that file -- the manager reads its own JSON state -- so an edit
// changes nothing. Reporting the disagreement by name is what turns a silent
// no-op into a diagnosis.
func (d *Deps) checkInstallationFileMatchesState() preflight.Check {
	return preflight.Check{
		ID:          "config.installation-file",
		Category:    preflight.CategoryConfig,
		Description: "installation.yaml matches the recorded state",
		Run: func(ctx context.Context) events.CheckResult {
			recorded, err := d.State.LoadInstallation(ctx)
			if err != nil {
				// checkInstallationReadable already reports this,
				// and saying it twice helps nobody.
				return preflight.OK("not checked: the installation state is unreadable")
			}

			raw, err := os.ReadFile(d.Paths.InstallationFile())
			if err != nil {
				if errors.Is(err, fs.ErrNotExist) {
					return preflight.Warn(
						"run `morzer init --repair` to write it",
						"%s is missing", d.Paths.InstallationFile())
				}
				return preflight.Warn("check the permissions on "+d.Paths.EtcDir,
					"cannot read %s: %v", d.Paths.InstallationFile(), err)
			}

			var onDisk domain.Installation
			if err := yaml.Unmarshal(raw, &onDisk); err != nil {
				return preflight.Warn(
					"the manager will rewrite it on the next `morzer config set`",
					"%s is not valid YAML", d.Paths.InstallationFile())
			}

			if diffs := installationDifferences(onDisk, recorded); len(diffs) > 0 {
				return preflight.Warn(
					"the file is a report, not a control: nothing reads it back. "+
						"Use `morzer config set` to change a parameter, or "+
						"`morzer init --repair` to rewrite the file from the state",
					"%s disagrees with the recorded state (%s); the recorded state is what runs",
					d.Paths.InstallationFile(), strings.Join(diffs, ", "))
			}
			return preflight.OK("in step with the recorded state")
		},
	}
}

// installationDifferences names the fields that disagree.
//
// Only what an operator would plausibly hand-edit. Comparing whole structs
// would report a timestamp's formatting as configuration drift.
func installationDifferences(onDisk, recorded domain.Installation) []string {
	var out []string

	// A report written before schema 18 names one profile in the old
	// field, which is the same selection and not drift.
	reported := onDisk.Profiles
	if len(reported) == 0 && onDisk.Profile != "" {
		reported = []string{onDisk.Profile}
	}
	if !sameProfiles(reported, recorded.Profiles) {
		out = append(out, "profile")
	}
	if strings.Join(onDisk.Domains, ",") != strings.Join(recorded.Domains, ",") {
		out = append(out, "domains")
	}
	if !policyEqual(onDisk.Policy, recorded.Policy) {
		out = append(out, "policy")
	}
	for _, name := range differingKeys(onDisk.Parameters, recorded.Parameters) {
		out = append(out, "parameters."+name)
	}
	return out
}

// policyEqual compares field by field, because Policy holds a slice and is not
// comparable with ==.
//
// **Every field, and a test enforces it.** This list is what decides whether an
// operator is told their hand-edit did nothing, so a field missing from it is a
// silent "in step with the recorded state" over a file that disagrees -- which
// is the exact failure the check exists to report. Two fields were missing when
// this was written: `BackupSchedule`, the most hand-editable line in the file,
// and `SkipScheduledBackups`, which arrived with it. `TestPolicyDriftComparesEveryField`
// fails when the next one is added without a line here.
func policyEqual(a, b domain.Policy) bool {
	return a.RequireSignature == b.RequireSignature &&
		a.AllowUnencryptedDisk == b.AllowUnencryptedDisk &&
		a.RetainReleases == b.RetainReleases &&
		a.RetainBackups == b.RetainBackups &&
		a.RetainPreUpdateBackups == b.RetainPreUpdateBackups &&
		a.RetainAttestations == b.RetainAttestations &&
		a.RetainAttestationsRemote == b.RetainAttestationsRemote &&
		a.RetainOperations == b.RetainOperations &&
		a.RetainOperationsArchive == b.RetainOperationsArchive &&
		a.SkipBackupBeforeUpdate == b.SkipBackupBeforeUpdate &&
		a.StaleBackupAfter == b.StaleBackupAfter &&
		a.BackupSchedule == b.BackupSchedule &&
		a.SkipScheduledBackups == b.SkipScheduledBackups &&
		a.DoctorSchedule == b.DoctorSchedule &&
		a.SkipScheduledDoctor == b.SkipScheduledDoctor &&
		a.FleetSchedule == b.FleetSchedule &&
		a.FleetInterval == b.FleetInterval &&
		a.FleetIntervalMin == b.FleetIntervalMin &&
		a.FleetIntervalMax == b.FleetIntervalMax &&
		a.FleetHeartbeat == b.FleetHeartbeat &&
		a.MetricsTextfile == b.MetricsTextfile &&
		strings.Join(a.SigningKeys, ",") == strings.Join(b.SigningKeys, ",")
}

func differingKeys(a, b map[string]string) []string {
	seen := map[string]bool{}
	var out []string
	for _, m := range []map[string]string{a, b} {
		for name := range m {
			if !seen[name] && a[name] != b[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	slices.Sort(out)
	return out
}

func (d *Deps) checkUnfinishedOperations() preflight.Check {
	return preflight.Check{
		ID:          "config.operations",
		Category:    preflight.CategoryConfig,
		Description: "no operation is unfinished or awaiting intervention",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			lock := d.deploymentLock(ctx) // before the journal, as needingAttention asks
			unfinished, err := d.State.UnfinishedOperations(ctx)
			if err != nil {
				return preflight.Warn("", "cannot read the operation journal: %v",
					domain.AsError(err).Message)
			}
			// What status lists (#876). The operation holding the
			// deployment lock is running now, not left behind: a backup
			// the scheduled doctor runs beside is not unfinished (RFC 0043
			// decision 12), and neither is the record a resume continues,
			// which the lock names as it resumes. Only while it is
			// running; one that needs attention is reported whoever holds
			// the lock.
			unfinished = d.needingAttention(ctx, unfinished, lock)
			if len(unfinished) == 0 {
				return preflight.OK("no unfinished operations")
			}

			var needsAttention, incomplete []domain.OperationRecord
			for _, rec := range unfinished {
				if rec.Status.NeedsAttention() {
					needsAttention = append(needsAttention, rec)
				} else {
					incomplete = append(incomplete, rec)
				}
			}
			listed, what := needsAttention, "require manual intervention"
			if len(listed) == 0 {
				listed, what = incomplete, "did not finish"
			}
			labels := make([]string, len(listed))
			for i, rec := range listed {
				labels[i] = fmt.Sprintf("%s (%s)", rec.ID, rec.Type)
			}
			// What status says clears the first, by its id (#877): the
			// bare clear acknowledges the first record held, and a resume
			// continues the newest of its type, neither necessarily this
			// one (#875).
			remedy := preflight.NoUnfinishedOperation(listed, d.resumes(ctx, nil, listed)).Run(ctx).Remedy
			if len(listed) > 1 {
				remedy += "; `morzer status` says what clears each of the others"
			}
			return preflight.Fail(remedy, "operation(s) %s: %s", what, strings.Join(labels, ", "))
		},
	}
}

func (d *Deps) checkIdentity() preflight.Check {
	return preflight.Check{
		ID:          "secrets.identity",
		Category:    preflight.CategorySecrets,
		Description: "machine age identity is present and protected",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			path := d.Paths.AgeIdentityFile()

			info, err := os.Stat(path)
			if err != nil {
				return preflight.Fail(
					"restore it from your backup; without it the secret state cannot be read",
					"the age identity at %s is missing", path)
			}
			// On Windows the access list is what is compared, as init writes
			// and verifies it: there is no mode, Go reporting 0444 for it.
			if runtime.GOOS == "windows" {
				const remedy = "give it back the access list morzer wrote it with, as the message compares"
				ok, detail, err := atomicfs.CheckMode(path, 0o400)
				if err != nil {
					return preflight.Warn(remedy, "cannot read the age identity's access list: %v", err)
				}
				if !ok {
					return preflight.Warn(remedy, "the age identity's access list is not as morzer wrote it: %s", detail)
				}
			} else if mode := info.Mode().Perm(); mode != 0o400 {
				return preflight.Warn(
					fmt.Sprintf("run `chmod 400 %s`", path),
					"the age identity is mode %04o, expected 0400", mode)
			}

			pub, err := d.Secrets.IdentityPublicKey(ctx)
			if err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			return preflight.OK("%s", domain.DisplayKey(pub))
		},
	}
}

// checkSigningIdentity reports whether this machine can sign for itself, and
// refuses the one state that makes its artifacts worthless.
//
// The three states are deliberately not graded on a single axis, because two of
// them look alike and mean opposite things (RFC 0028 §5.6):
//
//   - **No key and no recorded key.** Information, not a finding. This is every
//     installation that predates schema 6: the migration mints nothing, and a
//     machine acquires a key the first time it is asked to sign rather than on
//     the upgrade that made keys possible. Reporting it as a problem would put
//     a warning on every machine in the field for a capability none of them has
//     been asked to use.
//
//   - **A key that disagrees with recorded state.** Reported at the highest
//     severity this check can produce, which is a **warning**: `Fatal` is false,
//     and preflight's runner rewrites a non-fatal failure to a warning. Said
//     plainly because an earlier draft of this comment called it a refusal, and
//     a comment claiming a stop the code cannot perform is the same defect this
//     whole feature exists to avoid. Such a machine
//     signs with one key while telling everybody -- through `status`, the
//     export, an attestation -- that it signs with another, so its artifacts are
//     attributable to nobody. This is the narrow refusal the design asks for,
//     and it is about *disagreement* rather than absence.
//
//   - **A key that matches.** Fine, and the key id is reported so an operator
//     can compare it against an artifact they are holding.
//
// Not fatal, and that is the trade rather than an oversight: a machine that
// cannot sign can still be updated, backed up and rolled back, and refusing to
// operate over a signing key would take a deployment down for a bookkeeping
// reason. What it costs is that the disagreement arrives as a warning among
// warnings, which is why the message says the artifacts are unattributable
// rather than merely that two keys differ.
func (d *Deps) checkSigningIdentity() preflight.Check {
	return preflight.Check{
		ID:          "secrets.signing-identity",
		Category:    preflight.CategorySecrets,
		Description: "machine signing key agrees with what state records",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			inst, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}

			if d.Signer == nil {
				return preflight.OK("this build has no signer configured")
			}

			key, err := d.Signer.PublicKey(ctx)
			switch {
			case errors.Is(err, domain.ErrNoSigningKey):
				if inst.Signing.HasKey() {
					// State names a key the machine cannot
					// produce. Whatever it signed is
					// unverifiable here, and anything it
					// signs from now on will be signed by
					// a key nobody was told about.
					return preflight.Fail(
						fmt.Sprintf("if a rotation stopped before it moved this key, "+
							"`morzer installation rotate-signing-key --resume` finishes it; "+
							"otherwise restore %s from a backup, or run `morzer init --repair` "+
							"to sign with a new key; the recorded key is kept as retired, so "+
							"what it signed still verifies", d.Paths.SigningKeyFile()),
						"installation state records a signing key, and there is none at %s",
						d.Paths.SigningKeyFile())
				}
				return preflight.OK(
					"no signing key yet: one is minted the first time this machine signs")
			case err != nil:
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}

			if !inst.Signing.HasKey() {
				// A key on disk that state has never heard of.
				// Consumers read the public key from state, so
				// this machine would sign artifacts and publish
				// no way to check them.
				return preflight.Warn(
					"run `morzer init --repair` to record it",
					"there is a signing key at %s that installation state does not record",
					d.Paths.SigningKeyFile())
			}

			if inst.Signing.PublicKey != key.Line {
				return preflight.Fail(
					fmt.Sprintf("this machine signs with %s while state says otherwise, and "+
						"nothing it signs can be attributed until they agree. If a rotation stopped "+
						"before it moved this key, `morzer installation rotate-signing-key --resume` "+
						"finishes it; otherwise `morzer init --repair` records it and keeps the "+
						"recorded key as retired", key.KeyID),
					"the signing key at %s is not the key installation state records",
					d.Paths.SigningKeyFile())
			}

			return preflight.OK("key %s", key.KeyID)
		},
	}
}

// checkPQSigningIdentity is checkSigningIdentity for the machine's ML-DSA-65
// key, and the one place a machine with no such key is told how to get one:
// only `installation rotate-signing-key` mints it on an existing installation
// (RFC 0078 decision 45). A machine with no minisign key is not told, since it
// has nothing to rotate yet.
func (d *Deps) checkPQSigningIdentity() preflight.Check {
	return preflight.Check{
		ID:          "secrets.signing-identity-pq",
		Category:    preflight.CategorySecrets,
		Description: "machine post-quantum signing key agrees with what state records",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			inst, err := d.State.LoadInstallation(ctx)
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}
			if d.SuiteSigner == nil {
				return preflight.OK("this build has no post-quantum signer configured")
			}
			file := d.Paths.SigningKeyPQFile()

			keys, err := d.SuiteSigner.PublicKeys(ctx)
			switch {
			case errors.Is(err, domain.ErrNoSigningKey):
				switch {
				case inst.Signing.PQKey != "":
					return preflight.Fail(
						"if a rotation stopped before it moved this key, "+
							"`morzer installation rotate-signing-key --resume` finishes it, or `--abandon` "+
							"ends it with the keys in place; otherwise run "+
							"`morzer installation rotate-signing-key` to retire it and sign with new keys",
						"installation state records an ML-DSA signing key, and there is none at %s", file)
				case inst.Signing.HasKey():
					return preflight.Warn(
						"run `morzer installation rotate-signing-key`, which retires the minisign key and mints both",
						"this machine signs with minisign alone: it has no ML-DSA key")
				}
				return preflight.OK("no signing key yet")
			case err != nil:
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}

			key := keys[0]
			switch inst.Signing.PQKey {
			case "":
				return preflight.Warn(
					"run `morzer init --repair` to record it",
					"there is an ML-DSA signing key at %s that installation state does not record", file)
			case key.String():
				return preflight.OK("%s key %s", key.Suite, key.ID())
			}
			return preflight.Fail(
				fmt.Sprintf("if a rotation stopped before it moved this key, "+
					"`morzer installation rotate-signing-key --resume` finishes it, or `--abandon` "+
					"ends it with the keys in place; otherwise this machine "+
					"signs with %s key %s while state says otherwise, and nothing it signs can be attributed "+
					"until they agree", key.Suite, key.ID()),
				"the ML-DSA signing key at %s is not the key installation state records", file)
		},
	}
}

// checkAttestationsPushed reports statements that are only on this machine.
//
// RFC 0025 P4's check, and the one that makes the emission path's warning
// honest: a failed push is deliberately not a failed operation, so the gap it
// leaves has to be visible somewhere afterwards or the design has simply chosen
// not to notice. A warning at the moment it happens scrolls past; this is what
// is still saying it tomorrow.
//
// On an installation with no targets it reports, as information, how many
// statements will only ever be on this machine. Not as a warning: an air-gapped
// one has chosen that, nothing records whether a machine chose it, and a
// permanent finding on every such machine is how an operator learns to read
// past `doctor`. Saying nothing at all left the machine that simply never
// configured a target with the same exposure and no sign of it.
//
// Never fatal, and reachability failures are reported as what they are: this
// asks whether a *record* left the machine, and no answer to that question is a
// reason to stop a deployment.
func (d *Deps) checkAttestationsPushed(inst domain.Installation) preflight.Check {
	// The title is shown beside the result, so it says what is being asked
	// of this machine: with no target, nothing is expected to leave it.
	description := "attestations have left this machine"
	if !inst.Backup.HasTargets() {
		description = "attestations: no backup target to push them to"
	}
	return preflight.Check{
		ID:          "backup.attestations-pushed",
		Category:    preflight.CategoryBackup,
		Description: description,
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			if !inst.Backup.HasTargets() {
				local, err := localStatements(d.Paths.AttestationsDir())
				if err != nil {
					return preflight.Fail("", "%s", domain.AsError(err).Message)
				}
				if len(local) == 0 {
					return preflight.OK("no attestations on this machine yet")
				}
				// Not "only on this machine": a target removed after
				// a push keeps what it was sent.
				return preflight.OK("%d attestation(s) on this machine, and no "+
					"backup target is configured to push them to", len(local))
			}

			report, err := d.attestationPushState(ctx, inst, stateRead{})
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}
			if report.Local == 0 {
				return preflight.OK("no attestations on this machine yet")
			}
			// What a target is expected to hold is the bound's, so the
			// count says so when it is set (RFC 0082 decision 17).
			bound := ""
			if n := inst.Policy.RetainAttestationsRemote; n > 0 {
				bound = fmt.Sprintf("; retention.attestations_remote keeps %d on each target", n)
			}

			// Unreachable first. A target that did not answer has
			// an unknown number of statements missing, and
			// reporting the ones it could count as though that were
			// the total would understate the gap on exactly the
			// target that has a problem.
			var unreachable []string
			for _, t := range report.Targets {
				if t.Error != "" {
					unreachable = append(unreachable, t.URL)
				}
			}
			if len(unreachable) > 0 {
				// A prefix-only target refusing its listing may be
				// a credential written before RFC 0082, which lists
				// attestations/ and not this installation's prefix.
				remedy := report.Hint()
				if remedy == "" {
					remedy = "run `morzer attest push` once it is reachable"
				}
				return preflight.Warn(remedy,
					"cannot tell whether attestations have reached %s",
					strings.Join(unreachable, ", "))
			}

			// "Only on this machine" is true of a statement missing
			// from the one target there is. With more than one, a
			// statement can be on one and not another, so the claim
			// is narrowed to what was counted.
			missing := report.Missing()
			// What the bound retired is not on a target by design, and
			// not pushed either, so "all pushed" says so.
			pushed := "all pushed"
			if n := report.Retired(); n > 0 {
				pushed = fmt.Sprintf("all pushed but the %d past retention.attestations_remote", n)
			}
			switch {
			case missing == 0:
				return preflight.OK("%d attestation(s), %s%s", report.Local, pushed, bound)
			case len(report.Targets) == 1:
				return preflight.Warn(
					"run `morzer attest push`",
					"%d of %d attestation(s) are only on this machine%s",
					missing, report.Local, bound)
			default:
				return preflight.Warn(
					"run `morzer attest push`",
					"%d of %d attestation(s) are missing from at least one of %s%s",
					missing, report.Local, describeTargetCount(len(report.Targets)), bound)
			}
		},
	}
}

// checkAttestationsRetained compares what each target holds of this
// installation's statements with retention.attestations_remote (RFC 0082
// §5.10). An outcome, not whether the setting is set: it warns when a target
// holds the prune's slack or more past the bound, which a prune that lists the
// target does not leave, so the last one failed or was refused, or nothing has
// run since the bound was lowered (#721). Read-only: it never
// deletes or probes, orders without writing the index, and reports counts,
// never names (decisions 17 and 22).
func (d *Deps) checkAttestationsRetained(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "backup.attestations-retained",
		Category:    preflight.CategoryBackup,
		Description: "backup targets keep only the attestations retention.attestations_remote allows",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			report, err := d.attestationPushState(ctx, inst, stateRead{counts: true})
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}
			bound := inst.Policy.RetainAttestationsRemote
			var parts, unreachable []string
			remedy := ""
			for i, t := range report.Targets {
				if t.Error != "" {
					unreachable = append(unreachable, t.URL)
					continue
				}
				part := fmt.Sprintf("%d attestation(s) on %s", t.held, t.URL)
				if n := len(t.prune); n > 0 {
					part += fmt.Sprintf(", %d past retention.attestations_remote=%d", n, bound)
					// Fewer than the slack is the prune
					// waiting for its next listing (#721).
					if n < listingSlack(bound) {
						part += ", which the prune removes when it next lists the target"
					} else if remedy == "" {
						remedy = "the next operation removes them; if it cannot, " +
							deleteHint(t.ref, report.prefix, t.prune[0][0], "unset retention.attestations_remote")
					}
				}
				// Flat reading ends when the target is marked
				// prefix-only, so say when nothing is left to read.
				switch {
				case inst.Backup.Targets[i].PrefixOnly:
				case t.flat > 0:
					part += fmt.Sprintf(", %d of them directly below attestations/", t.flat)
				default:
					part += ", none left directly below attestations/, so once its old-layout " +
						"backups have aged out it can be added again with --prefix-only"
				}
				parts = append(parts, part)
			}
			setting := "retention.attestations_remote is unset, so nothing is removed from a target"
			if bound > 0 {
				setting = fmt.Sprintf("retention.attestations_remote keeps %d", bound)
			}
			message := strings.Join(append(parts, setting), "; ")
			// Unset, nothing is due anywhere, so a target that did not
			// answer changes nothing here; backup.attestations-pushed
			// says it did not. Set, it is named whatever another target
			// holds.
			if bound > 0 && len(unreachable) > 0 {
				message = fmt.Sprintf("cannot tell what %s holds, so retention.attestations_remote is not applied there; %s",
					strings.Join(unreachable, ", "), message)
				if remedy == "" {
					remedy = "run `morzer doctor` again once it is reachable"
				}
			}
			if remedy != "" {
				return preflight.Warn(remedy, "%s", message)
			}
			return preflight.OK("%s", message)
		},
	}
}

func (d *Deps) checkSecretsDecryptable() preflight.Check {
	return preflight.Check{
		ID:          "secrets.decryptable",
		Category:    preflight.CategorySecrets,
		Description: "secret state can be decrypted",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			initialised, err := d.Secrets.Initialized(ctx)
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}
			if !initialised {
				return preflight.Warn(
					"secrets are created by `morzer init` or `morzer secret set`",
					"no secret state exists yet")
			}

			set, err := d.Secrets.Load(ctx)
			if err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			return preflight.OK("%d secret(s) decrypted", set.Len())
		},
	}
}

// checkRecoveryRecipient is the check that matters most on a machine that has
// not failed yet.
//
// Without an offline recipient, losing the VM means losing every secret in it.
// That is discoverable only in advance, which is exactly why doctor asks.
func (d *Deps) checkRecoveryRecipient() preflight.Check {
	return preflight.Check{
		ID:          "secrets.recovery-recipient",
		Category:    preflight.CategorySecrets,
		Description: "an offline recovery recipient is configured",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			recipients, err := d.Secrets.Recipients(ctx)
			if err != nil {
				return preflight.Warn("", "cannot read recipients: %v", domain.AsError(err).Message)
			}
			if len(recipients) == 0 {
				return preflight.Warn(
					"secrets have not been initialised yet",
					"no recipients are configured")
			}

			var recovery, machine int
			for _, r := range recipients {
				switch r.Kind {
				case ports.RecipientRecovery:
					recovery++
				case ports.RecipientMachine:
					machine++
				}
			}

			if machine == 0 {
				return preflight.Fail(
					"this machine cannot decrypt its own secret state; "+
						"re-encrypt using the offline recovery key",
					"this machine's identity is not among the %d recipient(s)", len(recipients))
			}
			if recovery == 0 {
				return preflight.Warn(
					"add one with `morzer secret recipients add <age1...> --kind recovery`, "+
						"and keep the private key off this machine",
					"no offline recovery recipient: if this VM is lost, its secrets are lost")
			}
			return preflight.OK("%d recipient(s), %d for recovery", len(recipients), recovery)
		},
	}
}

// checkSync reports an authority this installation no longer hears from: the
// document in force expiring or expired, or a target that has not answered
// for three intervals (RFC 0057 §5.9). Withholding documents is the one thing
// a hostile target can do, and this is where it shows.
func (d *Deps) checkSync(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "sync.authority",
		Category:    preflight.CategoryConfig,
		Description: "the authority this installation follows is heard from",
		Run: func(ctx context.Context) events.CheckResult {
			s := inst.Sync
			if !s.Enabled {
				return preflight.OK("sync is not enabled")
			}
			now := d.now()
			// Divided rather than multiplied, so a very long interval
			// cannot overflow into a negative window.
			// Never under a minute: a git target's ticks that read
			// nothing record the answer at most once a minute (RFC 0069).
			silent := func(since time.Duration) bool { return since/3 > max(s.SyncInterval(), domain.MinSyncInterval) }
			switch {
			case s.LastReached.IsZero() && s.LastFetch != nil:
				return preflight.Warn("check sync.target and its credential, then `morzer sync now`",
					"the sync target has never answered")
			case !s.LastReached.IsZero() && silent(now.Sub(s.LastReached.Time)):
				return preflight.Warn("check sync.target and its credential, then `morzer sync now`",
					"the sync target has not answered since %s, more than three intervals",
					s.LastReached.Format(time.RFC3339))
			}
			a := s.Applied
			if a == nil {
				return preflight.OK("no document applied yet")
			}
			switch {
			case a.ExpiresAt.IsZero():
			case !now.Before(a.ExpiresAt.Time):
				return preflight.Warn("the authority has published nothing newer; it publishes the next document",
					"desired-state document %d expired at %s", a.Serial, a.ExpiresAt.Format(time.RFC3339))
			case a.ExpiresAt.Sub(now) < 24*time.Hour:
				return preflight.Warn("the authority publishes the next document before then",
					"desired-state document %d expires at %s, within a day", a.Serial, a.ExpiresAt.Format(time.RFC3339))
			}
			return preflight.OK("document %d applied", a.Serial)
		},
	}
}

// checkSyncRelease reports the release the authority names (RFC 0068): a hold
// in force while a newer release is staged, which keeps the machine off it
// (§5.9), and a hold or a pending release that lapsed with its document,
// after which the update timer decides again (decision 21).
func (d *Deps) checkSyncRelease(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "sync.release",
		Category:    preflight.CategoryConfig,
		Description: "the release the authority names",
		Run: func(ctx context.Context) events.CheckResult {
			s, r, now := inst.Sync, inst.Sync.Release, d.now()
			switch {
			case r == nil:
				return preflight.OK("no document names this machine's release")
			case !s.AllowsRelease():
				return preflight.OK("sync.allow_release is off, so the update timer decides")
			case !s.ReleaseInForce(now) && (r.State == domain.ReleaseHeld || r.State == domain.ReleasePending):
				return preflight.Warn("the authority's next document decides; until then the update timer does",
					"the authority's %s lapsed with document %d", r.Describe(), r.Serial)
			case r.Hold && s.ReleaseInForce(now):
				candidate, err := d.State.UpdateCandidate(ctx)
				if err != nil {
					return preflight.Warn("check the state directory",
						"the update candidate cannot be read (%s), so whether the hold keeps a release back is unknown",
						domain.AsError(err).Message)
				}
				if candidate.IsStaged() {
					return preflight.Warn(fmt.Sprintf("`morzer update --to %s` installs it here; a document "+
						"without the hold lifts it", candidate.Version),
						"the authority holds this machine's release while %s is staged", candidate.Version)
				}
			}
			return preflight.OK("document %d: %s", r.Serial, r.Describe())
		},
	}
}

// checkFleetSchema reports a row written in a newer schema than the authority
// reads, which it then shows as written by a newer manager and publishes no
// document to (#551).
func (d *Deps) checkFleetSchema(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "sync.fleet-schema",
		Category:    preflight.CategoryConfig,
		Description: "the fleet row is in a schema the authority reads",
		Run: func(ctx context.Context) events.CheckResult {
			s := inst.FleetRowSchema(d.machineRecipient(ctx))
			if len(s.Needs) > 0 {
				return preflight.Warn("update the manager the authority publishes with; until then it shows "+
					"this machine's row as written by a newer manager and publishes it no document",
					"the fleet row is in %s", s.Describe())
			}
			return preflight.OK("the fleet row is in %s", s.Describe())
		},
	}
}

// checkSyncHint reports a sync hint that has not been readable for three
// intervals (#482), apart from sync.authority, so a target that has failed as
// long hides nothing (#483). The target is still listed every sync.interval,
// so this is latency, never correctness.
func (d *Deps) checkSyncHint(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "sync.hint",
		Category:    preflight.CategoryConfig,
		Description: "the sync hint is readable",
		Run: func(context.Context) events.CheckResult {
			s, h := inst.Sync, inst.Sync.HintSeen
			switch {
			case s.Hint == "":
				return preflight.OK("no sync hint is set")
			case !s.Enabled:
				return preflight.OK("sync is not enabled, so sync.hint %s is not read", s.Hint)
			case h == nil:
				return preflight.OK("sync.hint %s has not been read yet", s.Hint)
			case h.State == domain.HintUnreadable && d.now().Sub(h.Since.Time)/3 > s.SyncInterval():
				resolver := "this machine's resolver"
				if s.HintResolver != "" {
					resolver = "sync.hint_resolver, and sync.proxy when it is set"
				}
				return preflight.Warn(fmt.Sprintf("check the TXT record at %s and %s; "+
					"the target is still listed every sync.interval", s.Hint, resolver),
					"the sync hint %s has not been readable since %s, more than three intervals",
					s.Hint, h.Since.Format(time.RFC3339))
			case h.State == domain.HintUnreadable:
				return preflight.OK("sync.hint %s has been unreadable since %s; "+
					"the target is still listed every sync.interval", s.Hint, h.Since.Format(time.RFC3339))
			}
			if s.HintResolver != "" {
				return preflight.OK("sync.hint %s is %s, read over HTTPS", s.Hint, h.State)
			}
			return preflight.OK("sync.hint %s is %s", s.Hint, h.State)
		},
	}
}

// checkSecretsOnEphemeralStorage reports a render directory that is not tmpfs.
//
// Decrypted secrets are written there on every apply, and `secret edit` puts a
// whole plaintext session there. The design assumes those bytes are pages of
// RAM: that is what makes overwriting them meaningful and what makes a reboot
// a guaranteed cleanup. On a disk-backed filesystem neither holds -- the old
// contents can survive in a journal or an unreferenced extent that nothing will
// hand back and nothing has erased.
//
// A warning rather than a failure. A container image with no tmpfs mounted, or
// a `--root` used for testing, is a legitimate way to run this, and refusing to
// operate would help nobody. What an operator needs is to know.
func (d *Deps) checkSecretsOnEphemeralStorage() preflight.Check {
	return preflight.Check{
		ID:          "secrets.ephemeral-storage",
		Category:    preflight.CategorySecrets,
		Description: "decrypted secrets live on memory-backed storage",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			dir := d.Paths.SecretsRenderDir()

			fstype := preflight.FilesystemType(dir)
			if fstype == "" {
				// "Cannot tell" is not "insecure". Reporting a
				// container that mounts /proc elsewhere as a
				// finding would be crying wolf.
				return preflight.OK("cannot determine the filesystem under %s", dir)
			}
			if preflight.IsEphemeralFilesystem(fstype) {
				return preflight.OK("%s is %s", dir, fstype)
			}
			// A platform with no memory-backed filesystem: nothing to
			// mount, and secrets.disk-encryption says what protects them
			// instead (RFC 0055 §5.4).
			if d.DiskEncrypted != nil {
				return preflight.Warn(
					"nothing to mount: this platform has no memory-backed filesystem, and "+
						"secrets.disk-encryption reports what protects the disk",
					"%s is %s: decrypted secrets are written to disk", dir, fstype)
			}

			return preflight.Warn(
				fmt.Sprintf("mount a tmpfs at %s, or accept that decrypted secrets "+
					"touch disk and are not reliably erasable there", d.Paths.RunDir),
				"%s is %s, not tmpfs: decrypted secrets are written to disk", dir, fstype)
		},
	}
}

// checkRunDirParent fails while an account other than root can write the
// directory RunDir's entry sits in. RunDir and what is under it are placed
// without following a link, and a link swapped in for the directory above is
// still followed, so such an account could move RunDir aside and redirect where
// root writes decrypted secrets (.telltale/logs/macos-host.md).
func (d *Deps) checkRunDirParent() preflight.Check {
	parent := filepath.Dir(d.Paths.RunDir)
	return preflight.Check{
		ID:          "storage.run-directory",
		Category:    preflight.CategoryStorage,
		Description: "only root can write where the run directory sits",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			writers, err := d.RunDirWriters(ctx, parent)
			if err != nil {
				return preflight.Warn("run `ls -ld "+parent+"` and check who is in its group",
					"cannot tell who can write %s: %v", parent, err)
			}
			if len(writers) == 0 {
				return preflight.OK("%s is root's to change", parent)
			}
			return preflight.Fail(
				"take "+strings.Join(writers, ", ")+" out of the group that owns "+parent+
					"; `ls -ld "+parent+"` names it",
				"%s can write %s, where %s sits, and so could move it aside and redirect where "+
					"root writes decrypted secrets", strings.Join(writers, ", "), parent, d.Paths.RunDir)
		},
	}
}

// checkEngineCLI says which docker CLI root runs, and fails while none passes
// the checks that let root run it (RFC 0055 decisions 18 and 21). A credential
// helper left out of the manager's config is a warning: a registry it served
// is then reached without it (.telltale/logs/macos-host.md).
func (d *Deps) checkEngineCLI() preflight.Check {
	return preflight.Check{
		ID:          "runtime.cli",
		Category:    preflight.CategoryRuntime,
		Description: "root runs a docker CLI only root can replace",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			cli, err := d.EngineCLI(ctx)
			if err != nil {
				e := domain.AsError(err)
				return preflight.Fail(e.Hint, "%s", e.Message)
			}
			from := "the docker CLI on PATH"
			if cli.DesktopVersion != "" {
				from = "a copy of Docker Desktop " + cli.DesktopVersion + "'s CLI, signed by Docker"
			}
			if len(cli.DroppedHelpers) > 0 {
				// `sudo` on a Mac keeps HOME, so the config read is the
				// user's, not root's, and it keeps no DOCKER_CONFIG, so the
				// login names the directory (.telltale/logs/macos-host.md).
				config, login := "root's docker config", "`sudo docker login <registry>`"
				if cli.RootConfig != "" {
					config = cli.RootConfig
					login = "`sudo docker --config " + domain.ShellQuote(filepath.Dir(cli.RootConfig)) + " login <registry>`"
				}
				return preflight.Warn(
					"remove the helper from "+config+" and run "+login+", "+
						"which then stores the credential where the manager reads it",
					"runs %s at %s, without the credential helper %s of root's config: someone other than "+
						"root can replace it", from, cli.Path, strings.Join(cli.DroppedHelpers, ", "))
			}
			return preflight.OK("runs %s at %s", from, cli.Path)
		},
	}
}

// checkEngineVersion warns when Docker Desktop is a release the
// acceptance run has not passed on (RFC 0055 §5.3): how it shares the Mac's
// files is the part of it least pinned by documentation.
func (d *Deps) checkEngineVersion() preflight.Check {
	return preflight.Check{
		ID:          "runtime.engine-version",
		Category:    preflight.CategoryRuntime,
		Description: "Docker Desktop is a release the acceptance run passed on",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			cli, err := d.EngineCLI(ctx)
			if err != nil || cli.DesktopVersion == "" {
				return preflight.OK("Docker Desktop is not the engine's CLI")
			}
			for _, verified := range cli.Verified {
				if cli.DesktopVersion == verified || strings.HasPrefix(cli.DesktopVersion, verified+".") {
					return preflight.OK("Docker Desktop %s", cli.DesktopVersion)
				}
			}
			passed := "none has yet"
			if len(cli.Verified) > 0 {
				passed = "it passed on " + strings.Join(cli.Verified, ", ")
			}
			return preflight.Warn(
				"nothing to change if it works: a manager release that passed on it says so",
				"Docker Desktop %s is not a release the acceptance run passed on (%s); how it shares "+
					"this Mac's files is the part of it least pinned by documentation",
				cli.DesktopVersion, passed)
		},
	}
}

// checkSecretOwners says when a declared owner is set aside: an engine that
// reads the host as one user, a Mac's Docker Desktop, lets a container read a
// secret only when that user can, and then every container uid can (RFC 0055
// decision 17), and Windows, which has no uids. A warning that asks nothing of the operator, as the weaker
// guarantees on a Mac are stated on every run (decision 1).
func (d *Deps) checkSecretOwners(rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "secrets.owner",
		Category:    preflight.CategorySecrets,
		Description: "each rendered secret is readable only as its declared owner",
		Fatal:       false,
		Run: func(context.Context) events.CheckResult {
			schema, err := release.LoadSecretSchema(rel)
			if err != nil || !schema.DeclaresOwner() {
				return preflight.OK("no secret declares an owner")
			}
			// A uid names no account on Windows (RFC 0079 decision 4).
			if d.platform() == "windows" {
				return preflight.Warn(
					"nothing to change here: the owner a release declares is enforced on Linux",
					"owner is not enforced on Windows, where a uid names no account: a rendered "+
						"secret is readable by SYSTEM and Administrators")
			}
			if d.SelectedEngineUser() == nil {
				return preflight.OK("each declared owner is the one user its file is given to")
			}
			return preflight.Warn(
				"nothing to change here: the owner a release declares is enforced on Linux",
				"owner is not enforced on this host: the engine reads the rendered secrets as "+
					"the user who runs it, so every container that mounts one can read it")
		},
	}
}

// checkMacRouting states a weaker guarantee a Mac gives on every run rather
// than leaving it implicit (RFC 0055 decision 1, §5.7). It is the Mac's, not
// the release's or the installation's, so a doctor that cannot read either
// still says it.
func checkMacRouting() preflight.Check {
	return preflight.Check{
		ID:          "network.routing",
		Category:    preflight.CategoryNetwork,
		Description: "what a container's network can route",
		Run: func(context.Context) events.CheckResult {
			said := preflight.OK("a container's network is its engine VM's, so no container can route this Mac's traffic")
			said.Stated = true
			return said
		},
	}
}

// checkDiskEncryption fails while the disk under the rendered secrets and the
// age identity is not encrypted: whoever has the disk and the identity beside the
// state reads every secret, rendered or not. Once secrets.allow_unencrypted_disk
// accepts that, it warns: a check that always fails hides the next one that does
// (RFC 0055 decision 5, RFC 0079 decision 5).
func (d *Deps) checkDiskEncryption(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "secrets.disk-encryption",
		Category:    preflight.CategorySecrets,
		Description: "the disk under decrypted secrets and the age identity is encrypted",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			enc := d.encryption()
			on, err := d.DiskEncrypted(ctx)
			if err != nil {
				unprotected := preflight.Fail
				if inst.Policy.AllowUnencryptedDisk {
					unprotected = preflight.Warn
				}
				return unprotected(enc.status, "cannot tell whether %s is on: %v", enc.name, err)
			}
			if on {
				return preflight.OK("%s is on", enc.name)
			}
			remedy := enc.remedy + ": it encrypts the volume in place. If this disk left your hands while " +
				"it was off, treat the age identity and every secret as exposed, and rotate them"
			if inst.Policy.AllowUnencryptedDisk {
				return preflight.Warn(remedy, "%s is off, and secrets.allow_unencrypted_disk lets "+
					"secrets render on it: the age identity and the decrypted secrets are readable by "+
					"anyone with the disk", enc.name)
			}
			return preflight.Fail(remedy, "%s is off: the age identity is readable by anyone with "+
				"the disk, and secrets do not render until it is on", enc.name)
		},
	}
}

// checkSecretRotation reports secrets older than the period the release
// declares for them.
//
// The period is the release author's recommendation, so this is a warning and
// never a failure: `doctor`'s exit code is something a monitoring system pages
// on, and paging over a recommendation is how a team learns to ignore it.
//
// Secrets with no declared period are not mentioned at all. A tool that
// invented a default rotation policy for a vendor who declined to state one
// would be inventing the vendor's opinion.
func (d *Deps) checkSecretRotation(rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "secrets.rotation",
		Category:    preflight.CategorySecrets,
		Description: "secrets are within their declared rotation period",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			schema, err := release.LoadSecretSchema(rel)
			if err != nil {
				return preflight.OK("the release declares no secret schema")
			}

			metadata, err := d.Secrets.Metadata(ctx)
			if err != nil {
				return preflight.Warn("", "cannot read secret metadata: %s",
					domain.AsError(err).Message)
			}
			changed := make(map[string]domain.Time, len(metadata))
			for _, m := range metadata {
				changed[m.Name] = m.LastChanged
			}

			now := d.now()
			var overdue, unknown []string
			var rotatable int

			for _, decl := range schema.Secrets {
				if decl.RotationPeriod <= 0 {
					continue
				}
				rotatable++

				last, ok := changed[decl.Name]
				if !ok {
					continue // not set; checkRequiredSecrets covers that
				}
				if last.IsZero() {
					// Present but never stamped -- written by
					// a manager that predates the metadata, or
					// restored from one.
					unknown = append(unknown, decl.Name)
					continue
				}

				age := now.Sub(last.Time)
				if age > time.Duration(decl.RotationPeriod) {
					overdue = append(overdue, fmt.Sprintf("%s is %s old (policy %s)",
						decl.Name, roundDays(age), roundDays(time.Duration(decl.RotationPeriod))))
				}
			}

			switch {
			case rotatable == 0:
				return preflight.OK("no secret declares a rotation period")
			case len(overdue) > 0:
				return preflight.Warn(rotationRemedy(schema, overdue),
					"%s", strings.Join(overdue, "; "))
			case len(unknown) > 0:
				return preflight.Warn(
					"rotate them to establish a date, or ignore this if they are known to be recent",
					"%d secret(s) have no recorded change date: %s",
					len(unknown), strings.Join(unknown, ", "))
			default:
				return preflight.OK("%d secret(s) within their period", rotatable)
			}
		},
	}
}

// rotationRemedy names the command that can actually fix it.
//
// A secret the release declares no generator for cannot be rotated by the
// manager: there is nothing to generate. Telling an operator to run `rotate`
// there would be telling them to run something that fails.
func rotationRemedy(schema domain.SecretSchema, overdue []string) string {
	name := strings.SplitN(overdue[0], " ", 2)[0]
	if decl, ok := schema.Declaration(name); ok && !decl.Generator.Auto() {
		return fmt.Sprintf("this release declares no generator for %s, "+
			"so supply a new value with `morzer secret set %s`", name, name)
	}
	return fmt.Sprintf("rotate with `morzer secret rotate %s`", name)
}

// roundDays renders an age the way an operator thinks about one.
func roundDays(d time.Duration) string {
	days := int(d.Hours() / 24)
	if days < 1 {
		return d.Round(time.Hour).String()
	}
	return fmt.Sprintf("%dd", days)
}

func (d *Deps) checkDiskSpace() preflight.Check {
	return preflight.Check{
		ID:          "storage.free-space",
		Category:    preflight.CategoryStorage,
		Description: "sufficient free disk space",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			free, err := preflight.FreeSpace(d.Paths.VarDir)
			if err != nil {
				return preflight.Warn("", "cannot determine free space: %v", err)
			}

			// Thresholds the manager sets for itself, independent of
			// what a release asks for: below a couple of gigabytes,
			// a backup or an image pull will fail, and it is better
			// to say so before it does.
			const (
				critical = 2 * domain.GiB
				low      = 10 * domain.GiB
			)
			switch {
			case free < int64(critical):
				return preflight.Fail(
					"free space before the next update or backup; both will fail below this",
					"only %s free on %s", domain.ByteSize(free), d.Paths.VarDir)
			case free < int64(low):
				return preflight.Warn(
					"consider pruning old releases (`morzer release prune`) or backups",
					"%s free on %s", domain.ByteSize(free), d.Paths.VarDir)
			default:
				return preflight.OK("%s free on %s", domain.ByteSize(free), d.Paths.VarDir)
			}
		},
	}
}

// checkReleasesRetained says how many releases a prune would remove. Only
// information: on a production machine nothing but `release prune` removes
// them unless update.prune_releases is set (#718), and a small disk fills
// with them, but keeping them is the operator's decision.
func (d *Deps) checkReleasesRetained(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "storage.releases-retained",
		Category:    preflight.CategoryStorage,
		Description: "releases past retention.releases",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			entries, err := InstalledReleases(ctx, d)
			if err != nil {
				return preflight.Warn("", "cannot list the release store: %s", domain.AsError(err).Message)
			}
			retain, err := d.retentionReleases(ctx)
			if err != nil {
				return preflight.Warn("", "cannot read retention.releases: %s", domain.AsError(err).Message)
			}
			n := len(releasesPastRetention(entries, retain))
			if n == 0 {
				return preflight.OK("no release past retention.releases=%d", retain)
			}
			message := fmt.Sprintf("%d release(s) past retention.releases=%d; run `morzer release prune` to remove them", n, retain)
			if !inst.IsDev() && !inst.Update.PruneReleases {
				message += ", or set update.prune_releases to have each update remove them"
			}
			return preflight.OK("%s", message)
		},
	}
}

// checkFetchStaging names the bundles killed updates left in staging (#725),
// which the next fetch removes. One under a day old is not named: it may be a
// fetch still running, which takes no lock doctor could see.
func (d *Deps) checkFetchStaging() preflight.Check {
	return preflight.Check{
		ID:          "storage.fetch-staging",
		Category:    preflight.CategoryStorage,
		Description: "no bundle left in staging by a killed update",
		Fatal:       false,
		Run: func(context.Context) events.CheckResult {
			stale := d.staleFetchStaging()
			if len(stale) == 0 {
				return preflight.OK("nothing left in %s or beside %s", d.Paths.StagingDir(), d.Paths.ReleasesDir())
			}
			parts := make([]string, 0, len(stale))
			for _, dir := range stale {
				size, _ := atomicfs.DirSize(dir)
				parts = append(parts, fmt.Sprintf("%s (%s)", dir, domain.ByteSize(size)))
			}
			return preflight.Warn(
				"the next update that fetches a bundle removes them, or remove them by hand",
				"a killed update left %s", strings.Join(parts, ", "))
		},
	}
}

func (d *Deps) checkNoReleaseInstalled() preflight.Check {
	return preflight.Check{
		ID:          "runtime.release",
		Category:    preflight.CategoryRuntime,
		Description: "a release is installed",
		Fatal:       false,
		Run: func(context.Context) events.CheckResult {
			return preflight.Warn(
				"install one with `morzer update <bundle>`",
				"no release is installed yet")
		},
	}
}

func (d *Deps) checkReleaseRecordUnreadable(cause error) preflight.Check {
	return preflight.Check{
		ID:          "runtime.release",
		Category:    preflight.CategoryRuntime,
		Description: "the current release record is readable",
		Fatal:       true,
		Run: func(context.Context) events.CheckResult {
			// Not `morzer update`: it reads the same record first and
			// stops on the same error.
			return preflight.Fail(
				fmt.Sprintf("restore %s from a backup of the manager's state; "+
					"`morzer history` names the release it recorded", d.Paths.CurrentReleaseFile()),
				"cannot read the current release record: %s", cause)
		},
	}
}

func (d *Deps) checkReleaseBroken(record domain.ReleaseRecord, cause error) preflight.Check {
	return preflight.Check{
		ID:          "runtime.release",
		Category:    preflight.CategoryRuntime,
		Description: "the installed release is readable",
		Fatal:       true,
		Run: func(context.Context) events.CheckResult {
			e := domain.AsError(cause)
			return preflight.Fail(e.Hint, "release %s at %s: %s",
				record.Version, record.Root, e.Message)
		},
	}
}

func (d *Deps) checkRequiredSecrets(rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "secrets.required",
		Category:    preflight.CategorySecrets,
		Description: "all required secrets are set",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			schema, err := release.LoadSecretSchema(rel)
			if err != nil {
				return preflight.Fail("", "%s", domain.AsError(err).Message)
			}
			if len(schema.Secrets) == 0 {
				return preflight.OK("the release declares no secrets")
			}

			set, err := d.Secrets.Load(ctx)
			if err != nil {
				return preflight.Fail("", "cannot read secrets: %s", domain.AsError(err).Message)
			}
			return preflight.SecretsPresent(schema, set).Run(ctx)
		},
	}
}

// checkSyncRepository asks a git sync.target for the machine's state ref, as
// a tick does, and reads the row this machine last pushed there (RFC 0069
// decision 19). A push the host refuses is otherwise silent between
// publishes, so a row older than two fleet periods is warned of.
func (d *Deps) checkSyncRepository(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "network.sync_repository",
		Category:    preflight.CategoryNetwork,
		Description: "the git sync.target answers, and holds this machine's recent row",
		Run: func(ctx context.Context) events.CheckResult {
			tips, ok := d.Objects.(ports.RefTips)
			if !ok {
				return preflight.OK("this build reaches no git repository")
			}
			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			target, err := d.resolveSyncTarget(probeCtx, syncTargetConfig(inst.Sync))
			if err == nil {
				_, err = tips.PrefixTip(probeCtx, target, domain.DesiredStatePrefix(inst.Product, inst.ID))
			}
			if err != nil {
				return preflight.Warn("check sync.target and its credential, then `morzer sync now`",
					"the repository did not answer: %s", domain.AsError(err).Message)
			}
			key, err := domain.FleetKey(inst.Product, inst.ID)
			if err != nil {
				return preflight.Warn("", "%s", domain.AsError(err).Message)
			}
			body, err := d.Objects.GetObject(probeCtx, target, key)
			if err != nil {
				return preflight.Warn("run `morzer fleet publish`, which says what the host answers",
					"the repository holds no row of this machine's: %s", domain.AsError(err).Message)
			}
			var row domain.FleetRow
			if err := json.Unmarshal(body, &row); err != nil || row.Validate() != nil {
				return preflight.Warn("run `morzer fleet publish`", "what the repository holds is not a fleet row")
			}
			// This machine's row, or the date says nothing about it.
			if row.Product != inst.Product || row.InstallationID != inst.ID {
				return preflight.Warn("run `morzer fleet publish`", "the repository holds another installation's row at this machine's key")
			}
			// The interval the timer runs on, a document's included,
			// or the calendar's shortest gap (RFC 0070 decision 4).
			period := inst.FleetIntervalInForce().Value
			if period <= 0 {
				period = d.schedulePeriod(ctx, inst.Policy.FleetSchedule)
			}
			if period <= 0 {
				period = time.Hour
			}
			// A row that states a heartbeat is left there unchanged until
			// it could pass before the next run (#723); one that states
			// none is written at every run. Compared by subtracting, as
			// a heartbeat may be as long as a duration holds.
			age := d.now().Sub(row.PublishedAt.Time)
			late, ago := age/2 > period, "two fleet periods"
			if beat := row.StatedHeartbeat(); beat > 0 {
				late, ago = age-period > beat, "its heartbeat and a fleet period"
			}
			if late {
				return preflight.Warn("run `morzer fleet publish`, which says what the host answers",
					"the row on the repository was published at %s, more than %s ago",
					row.PublishedAt.Time.UTC().Format(time.RFC3339), ago)
			}
			return preflight.OK("the repository answers, and holds the row published at %s",
				row.PublishedAt.Time.UTC().Format(time.RFC3339))
		},
	}
}

// checkRegistryReachable verifies the registry is reachable without pulling.
func (d *Deps) checkRegistryReachable(rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "network.registry",
		Category:    preflight.CategoryNetwork,
		Description: "container registry is reachable",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			// The images actually fetched from a registry. A
			// release that bundles everything contacts no registry
			// at all, and warning that one is unreachable would
			// report a fault in the case the whole feature exists
			// to produce.
			refs := rel.Manifest.PulledImageRefs()
			if len(refs) == 0 {
				if len(rel.Manifest.BundledImages()) > 0 {
					return preflight.OK(
						"every image travels in the bundle; no registry is contacted")
				}
				return preflight.OK("the release declares no images")
			}

			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			// A manifest inspect touches the registry without
			// transferring layers, so this stays cheap enough to run
			// on every doctor invocation.
			prober, ok := d.Runtime.(ports.RegistryProber)
			if !ok {
				return preflight.OK("the configured runtime cannot probe registries")
			}

			if err := prober.ProbeRegistry(probeCtx, refs[0]); err != nil {
				// The remedy is the runtime's: which tool logs in
				// to a registry depends on the engine that pulls.
				e := domain.AsError(err)
				remedy := "check network access and registry credentials"
				if e.Hint != "" {
					remedy = e.Hint
				}
				return preflight.Warn(
					remedy+"; an update that cannot pull an image it needs stops, leaving the running release as it is",
					"cannot reach the registry for %s: %s",
					domain.ShortImageRef(refs[0]), e.Message)
			}
			return preflight.OK("reachable")
		},
	}
}

// checkUpdateAvailable reports whether a newer release exists.
//
// Info rather than warn when one does: being behind is not a fault, and a check
// that warns forever until an operator updates is how a green report stops
// being read. The only warning here is about the check itself failing.
//
// Gated by `update.check`, because this runs unprompted -- under a timer, in a
// script, in somebody's dashboard -- and contacting the vendor's registry from
// those is the phone-home an operator has to opt into. `morzer update --check`
// is the path that does not need permission.
func (d *Deps) checkUpdateAvailable(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "release.update-available",
		Category:    preflight.CategoryNetwork,
		Description: "a newer release is available",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			if !inst.Update.CheckAllowed(false) {
				return preflight.OK("update checking is off")
			}

			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			res, err := CheckForUpdate(probeCtx, d, UpdateCheckOptions{})
			if err != nil {
				// Never "up to date". A check that could not run
				// says so, because the alternative is an
				// operator acting on an answer nobody gave.
				return preflight.Warn(
					"run `morzer update --check` for the detail",
					"cannot check for updates: %s", domain.AsError(err).Message)
			}
			if res.Available {
				return preflight.OK("%s is available (installed %s)",
					res.Latest, res.Installed)
			}
			return preflight.OK("%s is installed; nothing newer is offered", res.Installed)
		},
	}
}

// checkChannelIndex reports the followed channel's signed index as the last
// poll recorded it (RFC 0037 decisions 3, 26 and 30). It reads no registry:
// the poll already did, and doctor must answer between polls too.
func (d *Deps) checkChannelIndex(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "release.channel-index",
		Category:    preflight.CategoryNetwork,
		Description: "the followed channel's signed index",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			records, err := d.channelIndexRecords()
			if err != nil {
				return preflight.Warn(
					"check the file's owner and mode; removing it costs this machine the sequence it accepted, "+
						"so a replayed older index would be accepted once",
					"cannot read the channel indexes: %s", domain.AsError(err).Message)
			}
			now := d.now()
			view := channelIndexView(records[channelKey(inst.Update.Channel)], now)
			switch {
			case view == nil:
				return preflight.OK("the channel has published no index this machine has seen")
			case view.Unchecked:
				return preflight.Warn(
					"pin the vendor's key with `morzer release trust add <key>`, and the next poll checks it",
					"the channel publishes a signed index this machine cannot check: it pins no signing key")
			case view.Expired:
				return preflight.Warn(
					"ask the vendor whether the channel is still kept; if they stopped publishing an index, "+
						"`morzer update --stage --forget-index` forgets this one",
					"the channel's index expired %s ago, naming %s: it was not re-signed, or the channel is held back",
					roundDays(now.Sub(view.Accepted.ExpiresAt.Time)), view.Accepted.Release.Version)
			case view.Disagrees != "":
				return preflight.Warn(
					"ask the vendor which release the channel serves; a tag held apart from its index is "+
						"what holding a channel back looks like",
					"%s", view.Disagrees)
			case view.Problem != "":
				return preflight.Warn("ask the vendor to publish the channel's index again", "%s", view.Problem)
			}
			return preflight.OK("sequence %d names %s, valid until %s", view.Accepted.Sequence,
				view.Accepted.Release.Version, view.Accepted.ExpiresAt.Format(time.RFC3339))
		},
	}
}

// checkMode says what this machine is for, permanently.
//
// A warning rather than an ok, and this is the deliberate part: a sandbox is
// *fine*, so there is nothing to fix, but a green `doctor` on a machine somebody
// is about to put real data on is the report that lets them. What the check
// costs is one warn line on a machine that is doing exactly what it should; what
// it buys is that "is this a sandbox?" is answerable without reading a state
// file.
//
// A production machine gets nothing at all -- not an "ok, this is production"
// line, which would be a check whose passing case is noise.
func checkMode(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "installation.mode",
		Category:    preflight.CategoryConfig,
		Description: "what this machine is for",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			if !inst.IsDev() {
				return preflight.OK("production")
			}
			return preflight.Warn(
				"nothing to fix -- but do not put real data here: promotion is "+
					"backup, fresh `init`, restore",
				"this installation is a %s sandbox: relaxed retention, no "+
					"pre-update backup guarantee, prereleases admissible",
				inst.Mode)
		},
	}
}

// installToolChecks are the tools a machine needs before it has an
// installation: the runtime's, and sops for the secret state. `doctor` with no
// installation runs these, any ready runtime passing; `init` builds its own
// from the same per-runtime checks, holding the runtime it will use to its
// tools when it knows that runtime up front (#486).
func (d *Deps) installToolChecks() []preflight.Check {
	return append(d.runtimeToolChecks(), d.sopsToolCheck())
}

// sopsFloor is the sops a hybrid age key is held to: the one CI's contract
// suite runs and the docs name (RFC 0077 decision 6).
var sopsFloor = domain.MustParseVersion("3.13.3")

// sopsToolCheck is sops present, the secret state being written with it, and
// a warning below sopsFloor. Never a refusal on the version: X25519 state
// works on any sops this manager has used, and stopping init for a key suite
// the installation may never hold would refuse a machine that works. On
// Windows the state is written through `sops encrypt` reading standard input,
// which sops 3.10 added: a sops older than that is below the floor, warned of
// here, and fails the first write of the state.
func (d *Deps) sopsToolCheck() preflight.Check {
	check := preflight.Tool(d.Tools, tools.SOPS, domain.Constraint{})
	present := check.Run
	check.Run = func(ctx context.Context) events.CheckResult {
		res := present(ctx)
		if res.Status != events.CheckOK {
			return res
		}
		info, err := d.Tools.Lookup(ctx, tools.SOPS)
		if err == nil && !info.Version.IsZero() && info.Version.LessThan(sopsFloor) {
			return preflight.Warn(fmt.Sprintf("upgrade sops to %s or later before using a hybrid post-quantum age key", sopsFloor),
				"%s, older than %s, the sops hybrid age keys are tested with", info.Version, sopsFloor)
		}
		return res
	}
	return check
}

// sopsHybridChecks is the probe, when the secret store writes with sops. Its
// result is left in seen.
func (d *Deps) sopsHybridChecks(seen *events.CheckResult) []preflight.Check {
	prober, ok := d.Secrets.(ports.SOPSProber)
	if !ok {
		return nil
	}
	return []preflight.Check{{
		ID:          "secrets.sops-hybrid",
		Category:    preflight.CategorySecrets,
		Description: "sops encrypts to and decrypts through a hybrid age key",
		// A warning at most (RFC 0077 §5.3): an installation of X25519
		// keys needs none of it, and only a hybrid one is refused for it.
		Run: func(ctx context.Context) (res events.CheckResult) {
			defer func() { *seen = res }()
			probe := prober.ProbeHybrid(ctx)
			if !probe.Verified {
				return preflight.Warn(fmt.Sprintf("install sops %s or later before using a hybrid post-quantum age key", sopsFloor),
					"%s", probe.Problem)
			}
			version := "sops"
			if info, err := d.Tools.Lookup(ctx, tools.SOPS); err == nil {
				version += " " + info.Version.String()
			}
			return preflight.OK("%s round-trips a hybrid age key", version)
		},
	}}
}

// runtimeToolChecksFor holds one runtime to its tools, each check fatal, as
// runtimeToolChecks holds the only runtime a manager drives.
func (d *Deps) runtimeToolChecksFor(r ports.Runtime) []preflight.Check {
	requirer, ok := r.(ports.ToolRequirer)
	if !ok {
		return nil
	}
	floors := toolFloors(r)
	var out []preflight.Check
	for _, name := range requirer.RequiredTools() {
		out = append(out, d.runtimeTool(r.Name(), name, floors[name]))
	}
	return out
}

// runtimeToolChecks asks the wired runtimes what they need on this host.
//
// Nothing for a runtime whose adapter declines to answer -- an adapter that is
// not a separate binary has no tool to name, and checking a guess would report
// a machine unfit for an installation it could run perfectly well. `doctor`
// says less rather than something untrue.
//
// With one runtime its tools are required. With several, the next installation
// may use any of them, so each runtime's tools are warnings naming it, and one
// fatal check asks that some runtime has every tool it needs
// (.telltale/logs/quadlet-adapter.md, "The wiring"). A tool is held to the floor its
// runtime names, if any.
func (d *Deps) runtimeToolChecks() []preflight.Check {
	type needs struct {
		runtime string
		tools   []string
		floors  map[string]domain.Constraint
	}
	var all []needs
	for _, r := range d.EveryRuntime() {
		if requirer, ok := r.(ports.ToolRequirer); ok {
			all = append(all, needs{r.Name(), requirer.RequiredTools(), toolFloors(r)})
		}
	}
	// No release constraint: with no installation there is no manifest, so
	// the runtime's own floor is the only version anybody has asked for.
	if len(all) == 1 {
		out := make([]preflight.Check, 0, len(all[0].tools))
		for _, name := range all[0].tools {
			out = append(out, d.runtimeTool(all[0].runtime, name, all[0].floors[name]))
		}
		return out
	}

	var out []preflight.Check
	seen := map[string]bool{}
	for _, n := range all {
		for _, name := range n.tools {
			if seen[name] {
				continue
			}
			seen[name] = true
			check := d.runtimeTool(n.runtime, name, n.floors[name])
			check.Fatal = false
			check.Description = "tool for the " + n.runtime + " runtime: " + name
			out = append(out, check)
		}
	}
	if len(all) == 0 {
		return out
	}
	return append(out, preflight.Check{
		ID:          "runtime.tools",
		Category:    preflight.CategoryRuntime,
		Description: "a runtime this manager drives has its tools",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			var ready, names []string
			for _, n := range all {
				names = append(names, n.runtime)
				missing := false
				for _, name := range n.tools {
					if _, err := d.toolFit(ctx, n.runtime, name, n.floors[name]); err != nil {
						missing = true
					}
				}
				if !missing {
					ready = append(ready, n.runtime)
				}
			}
			if len(ready) == 0 {
				return preflight.Fail("install the tools of the runtime the installation will use",
					"no runtime this manager drives has its tools here: %s", strings.Join(names, ", "))
			}
			return preflight.OK("%s", strings.Join(ready, ", "))
		},
	})
}

// checkDeclaredRuntime reports the runtime this installation is fixed to, and
// fails when this manager drives a different one.
//
// This is where an operator meets decision 5 (RFC 0023 §9). Every operation
// that touches the runtime already refuses on the same comparison, but it
// refuses in the middle of `apply`, attached to whatever that operation was
// trying to do. `doctor` is where the question "can this manager operate this
// machine at all" is supposed to be answerable on its own, before the answer
// costs anybody an outage.
//
// Fatal, because there is no operation that works past it. It is also the one
// doctor check with no remedy on this machine: the runtime does not transition
// (decision 3), so the fix is a manager built for it, and saying that plainly
// beats offering a command that cannot exist.
//
// Two values compared, neither of which this layer recognises: one out of
// installation state, one out of the adapter (decision 7).
func (d *Deps) checkDeclaredRuntime(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "runtime.declared",
		Category:    preflight.CategoryRuntime,
		Description: "the runtime this installation is fixed to",
		Fatal:       true,
		Run: func(ctx context.Context) events.CheckResult {
			want := inst.RuntimeName()
			have, ok := d.drivesRuntime(inst)
			if ok {
				return preflight.OK("%s", want)
			}
			return preflight.Fail(
				"the runtime is fixed when an installation is created and does "+
					"not transition; this needs a manager built for "+want+
					", or a fresh install and a restore from backup",
				"this installation runs on the %s runtime and this manager is "+
					"configured for %s", want, have)
		},
	}
}

// checkImagesLocal reports which of the release's images are already on this
// machine.
//
// The question it answers is "would this deployment come up with no network",
// and the moment to ask is while there still is one. `apply --startup` skips
// pulls when images are present, so an installation whose images are all local
// survives a reboot in a datacentre that has lost its uplink -- and one whose
// images are not will sit there failing to pull, at the worst possible time.
//
// A warning rather than a failure: needing the network is the normal case, and
// failing `doctor` over it would make the exit code mean "this machine is
// online" instead of "this machine is healthy".
//
// Scoped to the images a registry serves. An image travelling in the bundle is
// not a question about the network -- it is either loaded or it is not, the
// bytes are on this machine either way, and `images.bundled` answers that with
// a remedy and a refusal. Reporting them here as well would tell an operator
// twice about one condition and put the weaker of the two verdicts second.
func (d *Deps) checkImagesLocal(rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "runtime.images-local",
		Category:    preflight.CategoryRuntime,
		Description: "release images are available offline",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			refs := rel.Manifest.PulledImageRefs()
			if len(refs) == 0 {
				if len(rel.Manifest.BundledImages()) > 0 {
					return preflight.OK(
						"every image travels in the bundle, so none is pulled")
				}
				return preflight.OK("the release declares no images")
			}

			inspector, ok := d.Runtime.(ports.ImageInspector)
			if !ok {
				return preflight.OK("the configured runtime has no local image store")
			}

			checkCtx, cancel := context.WithTimeout(ctx, 60*time.Second)
			defer cancel()

			var missing []string
			for _, ref := range refs {
				present, err := inspector.HasImage(checkCtx, ref)
				if err != nil {
					// "Cannot tell" is not "absent". Reporting
					// a stopped daemon as missing images would
					// send an operator to fix the wrong thing.
					return preflight.Warn(
						"check that the container runtime is running",
						"cannot check local images: %s", domain.AsError(err).Message)
				}
				if !present {
					missing = append(missing, domain.ShortImageRef(ref))
				}
			}

			if len(missing) == 0 {
				return preflight.OK("all %d image(s) are present locally", len(refs))
			}
			return preflight.Warn(
				"run `morzer apply` while online; if this machine has to come up "+
					"without network access, the durable answer is a release that "+
					"marks these images `from: bundle` so they travel with it",
				"%d of %d pulled image(s) are not local: %s",
				len(missing), len(refs), strings.Join(missing, ", "))
		},
	}
}

func (d *Deps) checkServices(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "runtime.services",
		Category:    preflight.CategoryRuntime,
		Description: "all services are running",
		// Fatal for two results: a runtime that cannot be asked, because
		// nothing the release runs can be up, and a service running
		// unhealthy, because nobody gets there on purpose (#292). A monitor
		// reading the exit code has to see both. A stopped service only
		// warns: an operator may have stopped it on purpose.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			cfg, err := d.runtimeConfig(rel, inst, nil)
			if err != nil {
				return preflight.Warn("", "%s", domain.AsError(err).Message)
			}

			services, err := d.Runtime.Status(ctx, cfg)
			if err != nil {
				// The adapter's message already names the failure;
				// prefixing it produced "cannot read service
				// status: cannot read service status".
				return preflight.Fail(
					"check that the Docker daemon is running: `docker info`",
					"%s", domain.AsError(err).Message)
			}
			// A one-off run is none of its service's instances (#704).
			services = slices.DeleteFunc(services, func(s ports.ServiceState) bool { return s.OneOff })
			// Information whatever its age (RFC 0040 decisions 7 and
			// 10): the services are down because an operator said so.
			// The daemon is still asked above, since `start` needs it.
			if inst.Stopped != nil {
				return preflight.OK("%s; `morzer start` brings it back", inst.Stopped.Describe())
			}
			if len(services) == 0 {
				return preflight.Warn(
					"run `morzer apply` to start the product",
					"the runtime reports no containers for this deployment")
			}

			var down, unhealthy []string
			for _, s := range services {
				switch {
				case s.State == "exited" && s.ExitCode == 0:
					continue // a completed one-shot job
				case s.State == "running" && s.Health == ports.HealthUnhealthy:
					if !slices.Contains(unhealthy, s.Name) {
						unhealthy = append(unhealthy, s.Name)
					}
				case !s.Running():
					down = append(down, fmt.Sprintf("%s (%s)", s.Name, s.State))
				}
			}
			if len(unhealthy) > 0 {
				message := "service(s) running, unhealthy: " + strings.Join(unhealthy, ", ")
				if len(down) > 0 {
					message += "; not running: " + strings.Join(down, ", ")
				}
				return preflight.Fail(
					"its healthcheck fails while it runs; inspect with `morzer logs <service>`, "+
						"then `morzer restart <service>`",
					"%s", message)
			}
			if len(down) > 0 {
				return preflight.Warn(
					"inspect with `morzer logs <service>`, then `morzer apply` to reconverge",
					"service(s) not running: %s", strings.Join(down, ", "))
			}
			return preflight.OK("%d service(s) running", len(services))
		},
	}
}

func (d *Deps) checkHealth(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "runtime.health",
		Category:    preflight.CategoryRuntime,
		Description: "health endpoints respond",
		// A product running and failing its health checks is broken, so
		// a failing probe fails doctor and reaches an error-level notify
		// target (#292). What it reports when it does not probe only warns.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			if len(rel.Manifest.HealthChecksOn(d.platform())) == 0 {
				return preflight.OK("the release declares no health checks this host runs")
			}
			if inst.Stopped != nil {
				return preflight.OK("not probed: %s", inst.Stopped.Describe())
			}

			// Probing a project that is not running would report a
			// wall of connection refusals, and a remedy ("check its
			// logs") that contradicts the service check directly
			// above. The service check already said what is wrong.
			cfg, cfgErr := d.runtimeConfig(rel, inst, nil)
			if cfgErr == nil {
				services, statusErr := d.Runtime.Status(ctx, cfg)
				switch {
				case statusErr != nil:
					// The service check above already reported
					// why the runtime is unreachable. Probing
					// anyway would add a wall of connection
					// refusals that explain nothing.
					return preflight.Warn(
						"the runtime is unreachable; see the service check above",
						"not probed: cannot determine what is running")
				case !anyRunning(services):
					return preflight.Warn(
						"run `morzer apply` to start the product",
						"not probed: no services are running")
				}
			}

			probeCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()

			specs, err := d.checkSpecs(inst, rel, nil, "", domain.OpTypeApply)
			if err != nil {
				// A health URL that cannot be resolved is a
				// finding, not a crash: doctor's job is to
				// report what is wrong with the installation.
				return preflight.Fail("check the release's parameters with `morzer release show`",
					"%s", domain.AsError(err).Message)
			}

			results, err := d.Health.CheckOnce(probeCtx, specs)
			if err != nil {
				return preflight.Warn("", "%s", domain.AsError(err).Message)
			}

			var failed []string
			for _, r := range results {
				if !r.OK {
					failed = append(failed, fmt.Sprintf("%s (%s)", r.Name, r.Message))
				}
			}
			if len(failed) > 0 {
				return preflight.Fail(
					"the containers are up but the application is not ready; check its logs",
					"health check(s) failing: %s", strings.Join(failed, ", "))
			}
			return preflight.OK("%d check(s) passing", len(results))
		},
	}
}

func (d *Deps) checkUnits(inst domain.Installation) preflight.Check {
	// A Mac's units are launchd's jobs (RFC 0055 §5.6), and Windows' are
	// Task Scheduler's tasks (RFC 0079 §5.8).
	mac, win := d.platform() == "darwin", d.platform() == "windows"
	description, inspect := "systemd units are installed and enabled", "`"+d.systemctl()+" status`"
	switch {
	case mac:
		description, inspect = "launchd jobs are installed and enabled", "`launchctl print system/<job>`"
	case win:
		description, inspect = "scheduled tasks are installed and enabled",
			"`schtasks /Query /V /TN \\Morzer\\"+d.Paths.Product+"\\<job>`"
	}
	// What a Mac's jobs and Windows' tasks do without, stated on every run
	// whatever else the check finds (decision 1): neither has
	// RandomizedDelaySec, a time limit or an order between jobs, and Docker
	// Desktop starts at a login.
	doesWithout := func(ctx context.Context) string {
		said := "each schedule runs at the time it names, with no spread; " +
			"a job has no time limit and no order after the start at boot"
		if _, ok := d.Runtime.(ports.FileSharingProber); ok && d.EngineCLI != nil {
			// Settling the CLI is what tells Docker Desktop from another
			// engine, and it needs root and the directory `init` makes, so
			// a doctor that cannot settle it says what Desktop would mean.
			switch cli, err := d.EngineCLI(ctx); {
			case err != nil:
				said += "; with Docker Desktop, nothing converges until a login, since it starts at one"
			case cli.DesktopVersion != "":
				said += "; nothing converges until a login, since Docker Desktop starts at one"
			}
		}
		return said
	}
	return preflight.Check{
		ID:          "system.units",
		Category:    preflight.CategorySystem,
		Description: description,
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			if !d.Supervisor.Available(ctx) {
				// A tree under --root gets none: they would run as root
				// or SYSTEM a tree somebody else may change, and replace
				// the machine installation's of the same product (#821,
				// RFC 0079 decision 104). Only root reads and loads a
				// Mac's system jobs, so not being able to ask is not the
				// same as having none; on Windows only an administrator
				// does. Stated, as a passing result that still has
				// something to say: nothing starts such a tree at boot or
				// runs its schedules.
				if !d.unitsRun() {
					said := preflight.OK("a tree under --root gets no systemd units: systemd would run them as root, " +
						"and only the machine's tree is protected for that")
					switch {
					case win:
						said = preflight.OK("a tree under --root gets no scheduled tasks: Task Scheduler runs every task as SYSTEM, " +
							"and only the machine's tree is protected for that")
					case mac:
						said = preflight.OK("a tree under --root gets no launchd jobs: launchd runs every job as root, " +
							"and only the machine's tree is protected for that")
					}
					said.Stated = true
					return said
				}
				switch {
				case mac:
					return preflight.Warn("run `sudo morzer doctor`",
						"launchd's jobs can be read only as root; %s", doesWithout(ctx))
				case win:
					return preflight.Warn("run `morzer doctor` as administrator",
						"scheduled tasks that run as SYSTEM can be read only by an administrator; %s", doesWithout(ctx))
				}
				return preflight.OK("systemd is not in use on this host")
			}

			// What this installation *should* have, not the superset.
			//
			// ManagedUnitNames is what removal walks, so it names every
			// unit this supervisor may ever own -- including the
			// conditional pairs a machine with no channel and no target
			// deliberately does not get. Checking against it reported
			// four units as "not installed" on an ordinary machine, on
			// every run, with a remedy that could not clear them. A
			// warning that fires always and cannot be fixed is a warning
			// nobody reads on the run that meant something.
			var problems []string
			differs := 0 // of problems, the units that only differ

			// launchd starts the boot job again after an exit 12, which
			// then exits 0 on the record, so the job itself reads as fine;
			// on Windows the start at boot keeps the same record.
			if d.holdsStartup() {
				if reason, held := d.startupHeld(); held {
					problems = append(problems, "the start at boot is held ("+reason+
						"); "+d.asAdministrator("morzer apply")+" releases it once that is put right")
				}
			}
			// A document's intervals moved a timer and the units were
			// not rewritten since: on a Mac the sync job leaves them to
			// the next command (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U2 and U4).
			if inst.Sync.UnitsPending {
				problems = append(problems, "the timers are not yet rewritten for the intervals in force; "+
					d.syncNowCommand()+" rewrites them")
			}

			// The unit, not a boolean. Whether a unit should be enabled
			// is the supervisor's decision and it varies within one
			// machine: each timer is enabled and the oneshot service
			// beside it deliberately is not, because enabling a oneshot
			// runs it at every boot. Reducing this to "expected" would
			// either miss a switched-off timer or demand enablement of
			// the oneshots that must never have it.
			expected := make(map[string]ports.Unit)
			// Built once: each build measures every schedule.
			unitParams := d.unitParams(ctx, inst)
			units, unitsErr := d.Supervisor.Units(unitParams)
			if unitsErr != nil {
				// Reported rather than swallowed. An empty expectation
				// would make every "not installed" below unreachable,
				// so a check that could not work would read exactly
				// like one that found nothing wrong.
				problems = append(problems,
					"cannot work out which units this installation should have: "+
						domain.AsError(unitsErr).Message)
			}
			for _, u := range units {
				expected[u.Name] = u
			}

			// Which of them the declaration would take away, asked
			// rather than assumed: this layer does not know what a
			// supervisor calls its backup timer, and the difference
			// between the two unit sets answers without it learning.
			//
			// It exists for the remedy line alone. An error here
			// leaves the map empty, which costs a sentence of advice
			// and nothing else -- the same call already failed loudly
			// above if it was going to.
			declarable := map[string]bool{}
			backupUnitAffected := false
			if !inst.Policy.SkipScheduledBackups {
				params := unitParams
				params.SkipBackupTimer = true
				if without, err := d.Supervisor.Units(params); err == nil {
					remaining := make(map[string]bool, len(without))
					for _, u := range without {
						remaining[u.Name] = true
					}
					for name := range expected {
						if !remaining[name] {
							declarable[name] = true
						}
					}
				}
			}

			for _, name := range d.Supervisor.ManagedUnitNames(inst.Product) {
				state, err := d.Supervisor.Status(ctx, name)
				if err != nil {
					problems = append(problems, name+": cannot query")
					continue
				}
				want, wanted := expected[name]
				if !state.Loaded {
					// Absent and not wanted is the ordinary state.
					if wanted {
						problems = append(problems, name+": not installed")
						// A unit somebody deleted by hand
						// warns on every run just as a
						// disabled one does, and the
						// declaration answers it the same
						// way. The remedy has to reach
						// both or it is permanent for one
						// of them.
						if declarable[name] {
							backupUnitAffected = true
						}
					}
					continue
				}

				// Loaded and its file gone: systemd keeps a deleted unit
				// loaded until the next daemon-reload. Present and not
				// what this manager writes: an older manager's, one a
				// package or a hand edit left (#580); not while a
				// document's intervals wait to be written, which is said
				// above with the command that writes them.
				if reader, ok := d.Supervisor.(ports.UnitReader); ok && wanted {
					switch data, present, err := reader.InstalledUnit(name); {
					case err != nil:
						problems = append(problems, name+": cannot read")
					case !present:
						problems = append(problems, name+": not installed")
						if declarable[name] {
							backupUnitAffected = true
						}
					case !inst.Sync.UnitsPending && !bytes.Equal(data, want.Contents):
						problems = append(problems, name+": differs from what this manager writes")
						differs++
					}
				}

				// Present and switched off. `systemctl disable` leaves
				// the unit loaded, so a timer that has stopped firing
				// looks identical to a healthy one to any check that
				// asks only whether the file is there -- and the thing
				// that stopped is a schedule, which is silent by nature.
				// Nobody notices a backup or a fleet row that did not
				// happen until they need the one that did not.
				// Enabled and not loaded, which only launchd and Task
				// Scheduler report:
				// a schedule it does not have runs at no time before
				// the next boot, and looks installed to everything else.
				if wanted && want.Enable && state.Enabled && state.Sub == "unloaded" {
					problems = append(problems, name+": not loaded")
					if declarable[name] {
						backupUnitAffected = true
					}
				}
				if wanted && want.Enable && !state.Enabled {
					problems = append(problems, name+": not enabled")
					// Which unit it was, because the remedy
					// differs: only the backup pair has a
					// declarative way to be switched off for
					// good, and offering that to somebody
					// whose *update* timer is disabled is
					// advice that would not work.
					if declarable[name] {
						backupUnitAffected = true
					}
				}
				// A unit that is *there* and failing is reported whether
				// or not this installation wants it: an orphan left by a
				// reconciliation that did not finish is exactly the thing
				// somebody needs told about, and it is invisible to a
				// check that only looks at what it expects.
				if state.Failed() {
					// Exit 12 through systemd is the
					// requires-manual-intervention path, and
					// naming it here saves an operator from
					// decoding the number.
					detail := name + ": failed"
					if state.ExitCode == domain.ExitManualIntervention {
						detail += " (exit 12: manual intervention required)"
					}
					problems = append(problems, detail)
				}
			}

			if len(problems) > 0 {
				// Both directions, because since RFC 0030 row 1 a
				// disabled unit stays disabled: the operator who
				// meant it needs a way to stop being told, and the
				// one who did not needs the repair. A warning with
				// only the second is a warning that fires for ever
				// at somebody who was right.
				//
				// The declarative half appears only when the unit
				// that is switched off is one the declaration would
				// remove. Offering it for a disabled update timer
				// would be a remedy that cannot clear the warning
				// it is printed beside, which is the defect this
				// check has already been fixed for once.
				remedy := "run `morzer init --repair --install-units`, " +
					"or inspect with " + inspect
				if backupUnitAffected {
					// "put it back" rather than "switch it back
					// on": this branch is reached by a unit that
					// was disabled and by one that was deleted,
					// and the repair does the right thing for
					// either.
					remedy = "run `morzer init --repair --install-units` to put it " +
						"back, or `morzer config set backup.scheduled=false` " +
						"if this machine's backups are handled elsewhere"
				}
				if inst.Sync.UnitsPending && len(problems) == 1 {
					remedy = "run " + d.syncNowCommand()
				}
				// A unit that only differs needs no repair that
				// re-enables what an operator switched off: the
				// next converge rewrites it, and a stop again does
				// while the product is stopped (#580).
				if differs == len(problems) {
					remedy = "run `morzer apply`, which rewrites them"
					if inst.Stopped != nil {
						remedy = "run `morzer stop` again, which rewrites them and keeps the product down"
					}
				}
				said := strings.Join(problems, "; ")
				if mac || win {
					said += "; " + doesWithout(ctx)
				}
				return preflight.Warn(remedy, "%s", said)
			}
			if mac || win {
				said := preflight.OK("all jobs installed and enabled; %s", doesWithout(ctx))
				said.Stated = true
				return said
			}
			return preflight.OK("all units loaded")
		},
	}
}

// checkBackupTargets reports whether every configured target answers.
//
// The question is "would tonight's backup leave this machine", and the moment to
// ask is while the machine is still here. An unmounted disk or an expired access
// key is invisible until a push fails -- and a push failing fails the backup, so
// an operator would rather be told now than at 03:00.
//
// A target that cannot be reached is a `fail` rather than a `warn`. This is not
// the registry-reachability case, where needing the network is normal: an
// unreachable target means the deployment's data is on one disk, which is the
// state configuring a target was meant to end.
//
// The one exception to OK with no target is a product that declares
// `backup.off_machine: expected` (RFC 0061 decision 8): its data cannot be
// rebuilt, so the machine is its only copy. A warning rather than a failure,
// because a first install has no target until somebody adds one.
func (d *Deps) checkBackupTargets(inst domain.Installation, expectsOffMachine bool) preflight.Check {
	return preflight.Check{
		ID:          "backup.target-reachable",
		Category:    preflight.CategoryBackup,
		Description: "every configured backup target is reachable",
		// Fatal, so the runner does not downgrade the refusal to a
		// warning. An unreachable target means every backup from now on
		// fails at the push step, and a monitoring system watching
		// doctor's exit code should hear about that before the backup
		// does.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			if !inst.Backup.HasTargets() {
				// Not a finding. Plenty of deployments keep
				// backups on one machine on purpose, and a
				// warning nobody can act on is a warning
				// everybody learns to ignore. checkLastBackup
				// already covers having no backups at all.
				if expectsOffMachine {
					return preflight.Warn(
						"run `morzer backup target add <url>` to keep a copy that survives the machine",
						"no off-machine target is configured, and this product expects its "+
							"backups off the machine: its data cannot be rebuilt")
				}
				return preflight.OK("no off-machine target is configured")
			}

			// Scaled by the number of targets, because the probe walks
			// them in turn: one shared budget meant a slow first target
			// spent it, and every healthy target after was reported as
			// unreachable for no reason of its own.
			probeCtx, cancel := context.WithTimeout(ctx,
				time.Duration(max(1, len(inst.Backup.Targets)))*30*time.Second)
			defer cancel()

			statuses := d.TargetStatuses(probeCtx, inst)
			var problems, reached, hints []string
			for _, s := range statuses {
				where := s.URL
				if s.PrefixOnly {
					where += " (prefix only)"
				}
				if !s.Reachable {
					problems = append(problems, fmt.Sprintf("%s (%s)", where, s.Error))
					if s.Hint != "" {
						hints = append(hints, s.Hint)
					}
					continue
				}
				reached = append(reached, fmt.Sprintf("%s: %d backup(s)", where, s.Backups))
			}

			if len(problems) > 0 {
				// The failure's own remedy first when it has one -- a root
				// the credential cannot list names --prefix-only -- and
				// what leaving it costs after.
				remedy := "until this is fixed every backup will fail at the push step, " +
					"because a backup that did not leave the machine is not " +
					"the backup that was asked for"
				if len(hints) > 0 {
					remedy = strings.Join(hints, "; ") + "; " + remedy
				}
				return preflight.Fail(remedy, "cannot reach %s", strings.Join(problems, "; "))
			}
			return preflight.OK("%s", strings.Join(reached, "; "))
		},
	}
}

// checkBackupTargetFreshness reports a local backup that never reached a
// target.
//
// This is the failure the whole targets mechanism exists to prevent, and it is
// the one that hides: the backup ran, the backup succeeded, the file is there,
// and the copy that would survive the machine is not. `fail` rather than `warn`,
// for the same reason.
func (d *Deps) checkBackupTargetFreshness(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "backup.target-freshness",
		Category:    preflight.CategoryBackup,
		Description: "the most recent backup reached a target",
		// Fatal for the same reason, and a stronger one: this is the
		// failure that hides. The backup ran, it succeeded, the file is
		// there -- and the copy that would survive the machine is not.
		Fatal: true,
		Run: func(ctx context.Context) events.CheckResult {
			local, err := d.Backup.List(ctx)
			if err != nil {
				return preflight.Warn("", "cannot list local backups: %s",
					domain.AsError(err).Message)
			}
			if len(local) == 0 {
				// checkLastBackup already says there are none,
				// and saying it twice helps nobody.
				return preflight.OK("not checked: there are no backups yet")
			}
			newest := local[0]

			// Per target, for the same reason as the check above.
			probeCtx, cancel := context.WithTimeout(ctx,
				time.Duration(max(1, len(inst.Backup.Targets)))*30*time.Second)
			defer cancel()

			remote, err := ListRemote(probeCtx, d, TargetOptions{})
			if err != nil {
				// A failure, not a warning, even though the
				// reachability check above usually says the same
				// thing first. This check is fatal because it is
				// the failure that hides, and "could not tell"
				// downgraded to a warning is a green report for a
				// question nobody answered -- which is the one
				// outcome this check exists to prevent.
				return preflight.Fail(
					"see the target-reachable check above for why",
					"cannot tell whether %s left this machine: %s",
					newest.ID, domain.AsError(err).Message)
			}

			// Every configured target, not any of them. A push writes
			// to all of them, and a push that failed part-way leaves the
			// backup on the targets it reached -- so "it is on one of
			// them" is exactly the state that needs reporting, not the
			// state that clears the check.
			// Keyed on the canonical form rather than on the string
			// either side happened to render, so a target does not read
			// as missing its own backup over a trailing slash.
			present := make(map[string]bool, len(remote))
			for _, r := range remote {
				if r.Manifest.ID != newest.ID {
					continue
				}
				if ref, perr := ports.TargetURL(r.Target); perr == nil {
					present[ref.Canonical()] = true
				}
			}

			var missing, holding []string
			for _, cfg := range inst.Backup.Targets {
				ref, perr := ports.TargetURL(cfg.URL)
				if perr != nil {
					// A target whose URL does not parse is
					// already reported by the check above.
					continue
				}
				if present[ref.Canonical()] {
					holding = append(holding, ref.String())
					continue
				}
				missing = append(missing, ref.String())
			}

			if len(missing) == 0 {
				return preflight.OK("%s is on %s", newest.ID, strings.Join(holding, ", "))
			}
			if len(holding) == 0 {
				return preflight.Fail(
					fmt.Sprintf("run `morzer backup push %s`", newest.ID),
					"the most recent backup (%s) is on no target, so every copy of "+
						"this deployment's data is on this machine", newest.ID)
			}
			return preflight.Fail(
				fmt.Sprintf("run `morzer backup push %s`", newest.ID),
				"the most recent backup (%s) reached %s but not %s",
				newest.ID, strings.Join(holding, ", "), strings.Join(missing, ", "))
		},
	}
}

// backupHoldsStop reports whether ref holds the product as the operator's stop
// left it: taken since the services last went down for the stop, with the
// product's own data in it. A `--component config` backup, or one whose
// manifest cannot be read, does not, and ages as any backup does. So does every
// backup of a release that keeps no data, which errs towards the warning.
func (d *Deps) backupHoldsStop(ctx context.Context, inst domain.Installation, ref ports.BackupRef) bool {
	if !inst.BackupSinceStop(ref.At) {
		return false
	}
	since, held := d.downSince(ctx, *inst.Stopped)
	if !held || ref.At.Before(since) {
		return false
	}
	m, err := d.Backup.Inspect(ctx, ref)
	return err == nil && m.HoldsProductData()
}

// downSince is when the services last went down for stop and have stayed down
// by the journal: the stop itself, or a later `stop` that followed a failed
// `start`. A `start` that fails keeps the stop and can leave what it started
// running (start-services has no compensator), so from one begun since the stop
// until a `stop` succeeds after it, held is false. So is a journal it cannot read.
func (d *Deps) downSince(ctx context.Context, stop domain.Stop) (since time.Time, held bool) {
	recs, err := d.State.Operations(ctx, ports.Filter{LastRun: true})
	if err != nil {
		return time.Time{}, false
	}
	// Oldest first, in the order operations last ran: a `start` resumed
	// after a stop keeps the ID and start time of its first run, and still
	// brought the services up after it (#600). What ran after the stop is
	// what comes after its record; a journal without that record falls back
	// to the start time, which a resume does not move.
	slices.Reverse(recs)
	from := slices.IndexFunc(recs, func(rec domain.OperationRecord) bool { return rec.ID == stop.OperationID })
	since, held = stop.At.Time, true
	for _, rec := range recs[max(from, 0):] {
		switch {
		case from < 0 && rec.StartedAt.Before(stop.At.Time):
		case rec.Type == domain.OpTypeStart:
			held = false
		case rec.Type == domain.OpTypeStop && rec.Status == domain.StatusSucceeded && !held:
			since, held = rec.FinishedAt.Time, true
		}
	}
	return since, held
}

func (d *Deps) checkLastBackup(inst domain.Installation) preflight.Check {
	return preflight.Check{
		ID:          "backup.freshness",
		Category:    preflight.CategoryBackup,
		Description: "a recent backup exists",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			// A declaration this manager can read, about a job it was
			// told is not its own (RFC 0030 row 5).
			//
			// A machine backed up at the storage layer takes no
			// backups through morzer, so the newest one is always
			// older than the threshold and this warns for ever --
			// and a warning that fires on every run is how a check
			// stops being read, including on the run where it means
			// something. Suppressing it on a guess would be the
			// manager asserting that backups happen elsewhere, which
			// it cannot verify. Suppressing it on the operator's own
			// declaration asserts nothing: it declines to report the
			// absence of a thing that was declared absent.
			if inst.Policy.SkipScheduledBackups {
				return preflight.OK(
					"not this manager's job: `backup.scheduled` is off")
			}

			backups, err := d.Backup.List(ctx)
			if err != nil {
				return preflight.Warn("", "cannot list backups: %s", domain.AsError(err).Message)
			}
			if len(backups) == 0 {
				return preflight.Warn(
					"take one with `morzer backup`, and enable the backup timer",
					"no backups exist")
			}

			latest := backups[0]
			age := d.now().Sub(latest.At.Time)
			stale := inst.Policy.StaleBackupAfter.Or(domain.DefaultStaleBackupAfter)

			if age > stale && d.backupHoldsStop(ctx, inst, latest) {
				return preflight.OK("%s, %s old, taken since the stop: the backup timer skips a "+
					"stopped product until `morzer start`", latest.ID, age.Round(time.Hour))
			}
			if age > stale {
				remedy := "run `morzer backup`, and check that the backup timer is active " +
					"(`" + d.systemctl() + " list-timers`)"
				if inst.Stopped != nil {
					remedy = "run `morzer backup`: the backup timer skips a stopped product, " +
						"and one taken now holds it as it was stopped"
					if _, held := d.downSince(ctx, *inst.Stopped); !held {
						remedy = "run `morzer stop`, then `morzer backup`: a `morzer start` since the " +
							"stop kept it and may have left services running"
					}
				}
				return preflight.Warn(remedy,
					"the most recent backup is %s old (threshold %s)",
					age.Round(time.Hour), stale)
			}
			return preflight.OK("%s, %s old", latest.ID, age.Round(time.Minute))
		},
	}
}

// checkVolumeHelperImage reports the volume helper image when it is not local.
//
// It exists for the machine that is about to lose its network, not the one that
// already has: volumes are read through a container, so an air-gapped install
// whose helper image was never pulled discovers it on backup night. Asking
// while there is still a network to answer with is the entire point.
//
// A warning rather than a failure, matching runtime.images-local: needing a
// pull is the normal state of a machine that has just been installed.
// helperResolver finds the volume helper image as a capture does, by its
// reference or by its ID (RFC 0060 decision 18). The rule is the adapter's, so
// it is asked of the runtime rather than of a port.
type helperResolver interface {
	LocalHelperImage(ctx context.Context) (image string, local bool, err error)
}

// volumeHelperImageEnv is the variable an operator sets to override the image
// volumes are read through.
//
// Spelled here rather than imported: the CLI owns the name and imports this
// package, and the adapter that reads it is below this layer. Named in the
// remedy regardless -- a diagnostic that says an image is wrong without saying
// which knob set it leaves the operator hunting.
const volumeHelperImageEnv = "MORZER_VOLUME_HELPER_IMAGE"

func (d *Deps) checkVolumeHelperImage(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "backup.volume-helper",
		Category:    preflight.CategoryBackup,
		Description: "the volume helper image is available offline",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			capturer, ok := d.Runtime.(ports.VolumeCapturer)
			if !ok {
				return preflight.OK("the configured runtime does not capture volumes")
			}
			inspector, ok := d.Runtime.(ports.ImageInspector)
			if !ok {
				return preflight.OK("the configured runtime cannot inspect local images")
			}

			ref := capturer.HelperImage()

			// The same rule the capture enforces, applied here so it
			// is found now rather than during a backup. A runtime that
			// cannot answer is not interrogated -- the pinning rule is
			// this adapter's, not the port's.
			if pinner, ok := d.Runtime.(interface{ HelperImagePinned() bool }); ok && !pinner.HelperImagePinned() {
				return preflight.Fail(
					fmt.Sprintf("unset %s to use the image this manager ships, or "+
						"pin the one you want: `docker image inspect --format "+
						"'{{index .RepoDigests 0}}' %s`", volumeHelperImageEnv, ref),
					"the volume helper image %s is not pinned by digest, so every "+
						"backup will refuse to capture volumes", ref)
			}

			// As the capture finds it: by its ID too, where that is
			// the pinned digest (RFC 0060 decision 18).
			image, present := ref, false
			var err error
			if resolver, ok := d.Runtime.(helperResolver); ok {
				image, present, err = resolver.LocalHelperImage(ctx)
			} else {
				present, err = inspector.HasImage(ctx, ref)
			}
			if err != nil {
				return preflight.Warn("check that the Docker daemon is running: `docker info`",
					"cannot tell whether %s is here: %s", domain.ShortImageRef(ref), domain.AsError(err).Message)
			}
			if !present {
				return preflight.Warn(
					fmt.Sprintf("run `docker pull %s` -- do it now rather than "+
						"during a backup on a machine that has lost its network -- or, "+
						"offline on the containerd image store, `docker load` an archive of it", ref),
					"%s is not on this machine, so a backup cannot capture volumes",
					domain.ShortImageRef(ref))
			}
			if image != ref {
				return preflight.OK("%s is local, by its ID", ref)
			}
			// The full pinned reference, not shortRef. Every other
			// check abbreviates because it names several images for
			// orientation; this one exists so an operator can copy the
			// single identifier they must pull before going offline,
			// and a digest they have to reconstruct is not that.
			return preflight.OK("%s is local", ref)
		},
	}
}

// ownBindSource reports whether a bind mount's source is morzer's own: a file
// rel renders on this platform, or a path under the release store or the
// rendered secrets. Each is written again by an apply or a restore. Compared
// where the paths really are, so neither `..` nor a link can make an
// operator's path pass for one of these.
func (d *Deps) ownBindSource(rel domain.Release) func(string) bool {
	var roots []string
	for _, root := range []string{d.Paths.ReleasesDir(), d.Paths.SecretsRenderDir()} {
		// A Deps with no paths has nothing of its own to leave out.
		if filepath.IsAbs(root) {
			roots = append(roots, resolvedPath(root))
		}
	}
	for _, cfg := range rel.Manifest.ConfigurationOn(d.platform()) {
		roots = append(roots, resolvedPath(d.configTarget(cfg.Target)))
	}
	return func(source string) bool {
		// Not a path yet, such as Quadlet's %h/conf, which systemd expands.
		if !filepath.IsAbs(source) {
			return false
		}
		at := resolvedPath(source)
		for _, root := range roots {
			if pathWithin(root, at) {
				return true
			}
		}
		return false
	}
}

// checkVolumeCoverage reports project storage no backup would capture.
//
// The question it answers is the one the whole volumes component exists for: is
// there data in this deployment that a restore would not bring back. A vendor
// who excluded a volume meant to, and a bind mount was never a candidate -- but
// an operator should know both before they need to know them.
func (d *Deps) checkVolumeCoverage(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "backup.volume-coverage",
		Category:    preflight.CategoryBackup,
		Description: "every named volume is covered by a backup",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			inspector, ok := d.Runtime.(ports.VolumeInspector)
			if !ok {
				return preflight.OK("the configured runtime does not report volumes")
			}

			cfg, err := d.runtimeConfig(rel, inst, nil)
			if err != nil {
				return preflight.Warn("", "cannot resolve the project: %s",
					domain.AsError(err).Message)
			}
			storage, err := inspector.Volumes(ctx, cfg)
			if err != nil {
				return preflight.Warn("", "cannot read the project's volumes: %s",
					domain.AsError(err).Message)
			}
			// The vendor has said nothing here is worth keeping, so a bind
			// or anonymous mount is not news. A named volume is: it is
			// captured whatever the release says, and one of the two is
			// wrong (RFC 0063 decisions 4 and 9).
			if rel.Manifest.KeepsNoData(inst.RuntimeName()) {
				var named []string
				for _, vol := range storage.Volumes {
					named = append(named, vol.Name)
				}
				if len(named) == 0 {
					return preflight.OK("the release keeps no data")
				}
				return preflight.Warn(
					"they are captured anyway; ask the vendor whether the product keeps data",
					"the release declares backup.data: none, and the project defines the named volume(s) %s",
					strings.Join(named, ", "))
			}
			// A bind mount of morzer's own is put back by an apply or a
			// restore, so it is no copy the operator owes; warning about
			// it on every machine would bury the one that is (#709).
			own := d.ownBindSource(rel)
			var binds []string
			skipped := 0
			for _, bind := range storage.Binds {
				if own(bind.Source) {
					skipped++
					continue
				}
				binds = append(binds, bind.Source)
			}
			left := ""
			if skipped > 0 {
				left = fmt.Sprintf(" (%d bind mount(s) morzer puts back itself left out)", skipped)
			}

			// Anonymous volumes and declarations naming a volume the
			// project does not have are both reported below, so a
			// project holding only those must not short-circuit here:
			// a deployment whose data lives entirely on anonymous
			// volumes would otherwise get a clean bill of health.
			if len(storage.Volumes) == 0 && len(binds) == 0 &&
				len(storage.Anonymous) == 0 && len(rel.Manifest.Backup.Volumes) == 0 {
				return preflight.OK("the project declares no volumes%s", left)
			}

			var excluded []string
			for _, vol := range storage.Volumes {
				if rel.Manifest.Backup.Consistency(vol.Name) == domain.VolumeExclude {
					excluded = append(excluded, vol.Name)
				}
			}

			var notes []string
			if len(excluded) > 0 {
				notes = append(notes, fmt.Sprintf("%s excluded by the release",
					strings.Join(excluded, ", ")))
			}
			if len(binds) > 0 {
				notes = append(notes, fmt.Sprintf("%s are bind mounts and are never captured",
					strings.Join(binds, ", ")))
			}

			// An anonymous volume cannot be captured at all, and the
			// remedy belongs to the vendor rather than the operator --
			// so the operator has to be able to see it in order to ask.
			var anon []string
			for _, a := range storage.Anonymous {
				anon = append(anon, fmt.Sprintf("%s at %s", a.Service, a.Target))
			}
			if len(anon) > 0 {
				notes = append(notes, fmt.Sprintf(
					"%s mount anonymous volumes, which no backup can capture",
					strings.Join(anon, ", ")))
			}

			// A declaration naming a volume the project does not have
			// is a vendor typo that silently does nothing: `uplods:
			// {consistency: exclude}` leaves the real pgdata being
			// captured, and nothing says so.
			declared := map[string]bool{}
			for _, vol := range storage.Volumes {
				declared[vol.Name] = true
			}
			var phantom []string
			for name := range rel.Manifest.Backup.Volumes {
				if name != "" && !declared[name] {
					phantom = append(phantom, name)
				}
			}
			slices.Sort(phantom)
			if len(phantom) > 0 {
				notes = append(notes, fmt.Sprintf(
					"the release declares backup.volumes for %s, which this project "+
						"does not define", strings.Join(phantom, ", ")))
			}

			captured := len(storage.Volumes) - len(excluded)
			if len(notes) == 0 {
				return preflight.OK("%d named volume(s) captured%s", captured, left)
			}

			// "0 of 0 named volumes captured" is what a project with
			// nothing but bind mounts used to report, which reads as a
			// failure to capture rather than as nothing to capture.
			coverage := fmt.Sprintf("%d of %d named volume(s) captured",
				captured, len(storage.Volumes))
			if len(storage.Volumes) == 0 {
				coverage = "this project declares no named volumes"
			}
			coverage += left

			return preflight.Warn(
				"an excluded volume is the vendor saying its backup hook owns that "+
					"data; a bind mount is yours to copy. Make sure something does.",
				"%s -- %s", coverage, strings.Join(notes, "; "))
		},
	}
}

// checkBackupGrowth warns when the retention count will not fit.
//
// Retention counts backups, not bytes, and that was fine for a directory of
// database dumps. A hundred gigabytes of uploads copied nightly is a different
// shape of problem, and the first sign of it should not be a backup that fails
// on ENOSPC at 3am.
func (d *Deps) checkBackupGrowth(inst domain.Installation, rel domain.Release) preflight.Check {
	return preflight.Check{
		ID:          "backup.growth",
		Category:    preflight.CategoryBackup,
		Description: "the retention policy fits on this disk",
		Fatal:       false,
		Run: func(ctx context.Context) events.CheckResult {
			backups, err := d.Backup.List(ctx)
			if err != nil || len(backups) == 0 {
				return preflight.OK("no backups to measure yet")
			}

			// The largest, not the mean. Retention keeps N backups and
			// the question is whether N of them fit; averaging over a
			// history that predates the volumes component would answer
			// a question about the past.
			var largest int64
			for _, b := range backups {
				if b.Size > largest {
					largest = b.Size
				}
			}
			if largest == 0 {
				return preflight.OK("no backups to measure yet")
			}

			keep := inst.RetentionBackups(rel.Manifest)

			// Saturating, the way checkVolumeSpace does it. A
			// hundred-gigabyte backup times a retention count in the
			// hundreds overflows int64, and a wrapped product comes out
			// negative -- which makes the shortfall below negative too,
			// so a policy no disk on earth could satisfy compares as
			// satisfied and this check reports ok. That is the one
			// direction it must never fail in.
			required := int64(math.MaxInt64)
			if keep > 0 && largest <= math.MaxInt64/int64(keep) {
				required = largest * int64(keep)
			}

			var held int64
			for _, b := range backups {
				if b.Size <= 0 {
					continue
				}
				if held > math.MaxInt64-b.Size {
					held = math.MaxInt64
					break
				}
				held += b.Size
			}
			// What taking the next backup reserves, which is not what
			// one is stored in (RFC 0081 decision 15). Read here, from
			// the backups retained, because the next one is about the
			// size of the largest of them.
			var next int64
			for _, b := range backups {
				next = max(next, d.captureReservation(ctx, b))
			}

			free, err := d.freeSpace(d.Paths.BackupsDir())
			if err != nil {
				// Not OK: nothing was measured, so nothing was
				// checked, and a green line here reads as "retention
				// fits" to whoever is deciding whether to intervene.
				return preflight.Warn(
					"check the backup directory is readable; until it is, "+
						"nothing is watching this disk fill up",
					"cannot measure free space on %s: %s",
					d.Paths.BackupsDir(), err)
			}

			// Two ways this disk runs out, and they are different
			// questions.
			//
			// The first is the policy as a whole: what retention still
			// has to make room for, beyond what is already here.
			//
			// The second is the very next backup on its own. Pruning
			// happens after a backup is written and never before -- the
			// new copy has to be on the disk beside the old ones before
			// retention can remove any of them -- so a retention set
			// that is already full needs a whole backup of headroom
			// regardless. Reporting only the first meant that the
			// steady state, which is where an installation spends its
			// entire life, was the state this check could not see: it
			// said ok the night before ENOSPC.
			remaining := required - held
			switch {
			case remaining > free:
				return preflight.Warn(
					"lower retention (`policy.retain_backups`), push to a target and "+
						"prune locally, or exclude a large volume in the release manifest",
					"keeping %d backups of %s needs about %s more than the %s free on %s",
					keep, domain.ByteSize(largest), domain.ByteSize(remaining-free),
					domain.ByteSize(free), d.Paths.BackupsDir())
			case free < next:
				return preflight.Warn(
					"free space, push to a target and prune locally, or exclude a "+
						"large volume in the release manifest",
					"the %d backups retained already fit, but the next backup needs about "+
						"%s while it is taken and only %s is free on %s: a backup is "+
						"written uncompressed and in full before it is compressed, and "+
						"before the oldest one is pruned",
					keep, domain.ByteSize(next), domain.ByteSize(free),
					d.Paths.BackupsDir())
			default:
				return preflight.OK("%d backups of up to %s fit in the %s free",
					keep, domain.ByteSize(largest), domain.ByteSize(free))
			}
		},
	}
}

// captureReservation is what taking a backup like b again reserves on the disk:
// everything it holds, uncompressed, and one more copy of its largest
// component, which encryption writes beside its plaintext before removing it.
// That is what the capture's own space check asks for, so a lower figure here
// says ok the night before the capture refuses.
//
// A record counts at its logical size when it is compressed and at its stored
// size otherwise, which is all a backup from before schema 5 has to offer, or
// when the logical size is below zero, which no capture wrote. Summed
// saturating, like the figures beside it.
//
// Never less than the backup's stored size, which is what this check compared
// before compression and what a manifest naming fewer components than its
// directory holds would otherwise talk it out of. `List` offers only backups
// whose manifest reads, so one that no longer reads went in between; its
// stored size stands in for both figures then, the most it can say, and for a
// compressed backup less than the capture would reserve.
func (d *Deps) captureReservation(ctx context.Context, b ports.BackupRef) int64 {
	add := func(a, b int64) int64 {
		if a > math.MaxInt64-b {
			return math.MaxInt64
		}
		return a + b
	}
	manifest, err := d.Backup.Inspect(ctx, b)
	if err != nil {
		return add(max(b.Size, 0), max(b.Size, 0))
	}
	var total, largest int64
	for _, c := range manifest.Components {
		size := c.LogicalBytes()
		total = add(total, size)
		largest = max(largest, size)
	}
	return max(add(total, largest), b.Size)
}

// checkStagedInputs names the copies of task inputs a killed task left behind
// (RFC 0041 §5.3). A warning, not a failure: they sit under a root-only
// directory, and the next `task run` removes them.
func (d *Deps) checkStagedInputs() preflight.Check {
	return preflight.Check{
		ID:          "tasks.staged-inputs",
		Category:    preflight.CategoryStorage,
		Description: "no task left its inputs behind",
		Run: func(ctx context.Context) events.CheckResult {
			left, err := d.leftoverInputs(ctx)
			if err != nil {
				return preflight.Warn("", "cannot read %s: %v", d.Paths.InputsDir(), err)
			}
			if len(left) == 0 {
				return preflight.OK("no task inputs are left behind")
			}
			return preflight.Warn(
				"the next `morzer task run` removes them; `rm -rf` on each removes them now",
				"inputs left behind by %d task(s) that did not finish: %s",
				len(left), strings.Join(left, ", "))
		},
	}
}

// hostChecks are the runtime's own checks of the installation, from a runtime
// that drives the host itself (RFC 0074 decision 26). A configuration that
// will not resolve gives none: the services check reports it already.
func (d *Deps) hostChecks(inst domain.Installation, rel domain.Release) []preflight.Check {
	checker, ok := d.Runtime.(ports.HostChecker)
	if !ok {
		return nil
	}
	cfg, err := d.runtimeConfig(rel, inst, nil)
	if err != nil {
		return nil
	}
	var out []preflight.Check
	for _, hc := range checker.HostChecks(cfg, inst.Stopped != nil) {
		out = append(out, preflight.Check{
			ID:          hc.ID,
			Category:    preflight.CategoryRuntime,
			Description: hc.Description,
			Fatal:       !hc.WarnOnly,
			Run: func(ctx context.Context) events.CheckResult {
				passed, problems, remedy := hc.Run(ctx)
				switch {
				case len(problems) == 0:
					return preflight.OK("%s", passed)
				case hc.WarnOnly:
					return preflight.Warn(remedy, "%s", strings.Join(problems, "; "))
				default:
					return preflight.Fail(remedy, "%s", strings.Join(problems, "; "))
				}
			},
		})
	}
	return out
}
