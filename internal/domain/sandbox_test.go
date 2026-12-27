package domain_test

import (
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// RFC 0026 decision 7 asks for one test covering every credential-bearing
// field, "so a third thing to drop cannot be added without failing it". This is
// that test, and the shape it needs is not a list of the fields that are
// dropped -- that list is the code, and a test asserting the code says what the
// code says catches nothing.
//
// It walks the installation document instead and demands a verdict per field.
// A field added to `Installation` next year fails this until somebody writes
// down which side of the line it is on, which is the only mechanism that
// survives the person who knew about it leaving.

// sandboxVerdict is what a sandbox does with one field.
type sandboxVerdict struct {
	// drop is whether Sandboxed removes it. `set` covers the one field
	// Sandboxed writes rather than clears.
	drop bool
	set  bool
	why  string
}

func keep(why string) sandboxVerdict { return sandboxVerdict{why: why} }
func drop(why string) sandboxVerdict { return sandboxVerdict{drop: true, why: why} }
func set(why string) sandboxVerdict  { return sandboxVerdict{set: true, why: why} }

// sandboxClassification is a verdict for every field of an installation, and
// for every field of the structs it holds.
//
// The reasons are the deliverable. A bare "kept" would let the next reader
// assume somebody thought about it, and the whole reason this table exists is
// that once, somebody did not.
func sandboxClassification() map[string]sandboxVerdict {
	return map[string]sandboxVerdict{
		"SchemaVersion": keep("the document's own version, not the machine's reach"),

		// The hazard's precondition, kept on purpose. Backups are stamped
		// with the id and `restore` checks against it, so a rebuilt
		// machine with a fresh one could not restore its own backups --
		// which is the entire point of having got this far. That is
		// exactly why the reach has to go instead.
		"ID":      keep("preserved deliberately: restore checks against it (RFC 0017)"),
		"Product": keep("which product this is; a sandbox runs the same one"),

		"CreatedAt":      keep("when the original was created; history, not reach"),
		"CreatedAt.Time": keep("the timestamp inside CreatedAt"),

		"Mode": set("this is what makes it a sandbox"),

		"Runtime": keep("which runtime the installation runs on; a sandbox that " +
			"lost it would be rebuilt against whatever the release " +
			"happens to declare first, which is a different machine"),

		"RuntimeOptions": keep("what the runtime was told when the installation was " +
			"created; a sandbox that lost them would deploy under a " +
			"different project and rehearse a restore against volumes " +
			"the real machine does not use"),

		"Profiles": keep("which topology to deploy; a sandbox needs one to run"),
		"Profile":  keep("schema 17's single profile, which the migration empties"),
		"Domains": keep("the names the product is served under -- a sandbox that " +
			"lost them renders nothing, and it cannot serve them anyway " +
			"without DNS pointing at it"),

		"Policy":                        keep("how this machine behaves, all of it local"),
		"Policy.RequireSignature":       keep("whether to refuse unsigned bundles; local"),
		"Policy.AllowUnencryptedDisk":   keep("whether secrets may render on an unencrypted disk; local"),
		"Policy.SigningKeys":            keep("whose releases this machine will install -- public keys, and a sandbox testing an update needs the same set"),
		"Policy.RetainReleases":         keep("local disk retention"),
		"Policy.RetainBackups":          keep("local disk retention"),
		"Policy.RetainPreUpdateBackups": keep("local disk retention"),
		"Policy.RetainAttestations":     keep("local disk retention"),
		"Policy.RetainAttestationsRemote": keep("retention on the backup targets, which a sandbox drops; " +
			"with none it removes nothing"),
		"Policy.RetainOperations":        keep("local disk retention"),
		"Policy.RetainOperationsArchive": keep("local disk retention"),
		"Policy.SkipBackupBeforeUpdate":  keep("local behaviour"),
		"Policy.StaleBackupAfter":        keep("when doctor warns; local"),
		"Policy.BackupSchedule": keep("when scheduled backups run -- local behaviour, and a " +
			"sandbox with no targets left backs up to its own disk"),
		"Policy.DoctorSchedule": keep("when the scheduled doctor runs -- local behaviour, and it " +
			"reports only to notify targets, which a sandbox does not keep"),
		"Policy.FleetSchedule": keep("when the fleet row is published -- local behaviour, and a " +
			"sandbox publishes only while it keeps a target"),
		"Policy.FleetInterval": keep("how often the fleet row is published, in place of the schedule -- " +
			"local behaviour, as FleetSchedule"),
		"Policy.FleetHeartbeat": keep("how long an unchanged fleet row is left on a target -- local " +
			"behaviour, as FleetInterval"),
		"Policy.FleetIntervalMin": keep("a bound on a document's fleet.interval -- local, and a sandbox " +
			"follows no document once sync is dropped"),
		"Policy.FleetIntervalMax": keep("a bound on a document's fleet.interval -- local, and a sandbox " +
			"follows no document once sync is dropped"),
		"Policy.SkipScheduledDoctor": keep("whether the scheduled doctor runs at all -- local, " +
			"and with no notify target left a sandbox has a doctor timer only while it exports metrics"),
		"Policy.MetricsTextfile": keep("where this machine's metrics are written -- a local directory " +
			"the node exporter reads, and nothing it writes leaves the machine (RFC 0047 decision 6)"),
		"Policy.SkipScheduledBackups": keep("whether this machine's backups are the manager's " +
			"job at all -- local, and a sandbox of a machine backed up at the " +
			"storage layer should not start taking its own on a timer just " +
			"because it is a copy"),

		"Parameters": keep("the operator's choices; a sandbox renders nothing without them, " +
			"and values reach templates rather than infrastructure"),
		"Pending": keep("values for a staged release, which reach templates only once an " +
			"update to it records them, as the parameters do"),

		"Update": keep("how this machine learns a release exists"),
		"Update.Check": keep("whether to contact the vendor's registry unprompted -- " +
			"a read, and testing an update is what a sandbox is for"),
		"Update.ManagerCheck": keep("whether to ask GitHub unprompted for a newer manager -- " +
			"a read of a public feed, reaching nothing production owns"),
		"Update.PruneReleases": keep("removes this machine's own old releases after an update; " +
			"a sandbox prunes anyway"),
		"Update.Channel":         keep("a reference this machine follows; a read"),
		"Update.AutoApply":       keep("installs what the channel offers, here"),
		"Update.Schedule":        keep("when this machine's own timer ticks; it reaches nothing"),
		"Update.RandomizedDelay": keep("how late this machine's own timer may tick; it reaches nothing"),

		"Notify":         drop("a sandbox must not report into production's alerting"),
		"Notify.Targets": drop("a webhook URL is itself the credential, and it travels in the export"),

		"Backup":         drop("a sandbox must not write into production's bucket"),
		"Backup.Targets": drop("targets and their credentials; fleet rows go to the same list"),

		"Sync":                  drop("a sandbox must not follow production's authority"),
		"Sync.Target":           drop("production's documents prefix, which a sandbox keeps the id to read"),
		"Sync.Credentials":      keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Proxy":            keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.ProxyCredentials": keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Authority":        keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Recipient":        keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Facts":            keep("cleared with sync.target by the same drop: production's record"),
		"Sync.Interval":         keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Enabled":          keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Applied":          keep("cleared with sync.target by the same drop: production's record"),
		"Sync.Refused":          keep("cleared with sync.target by the same drop: production's record"),
		"Sync.LastFetch":        keep("cleared with sync.target by the same drop: production's record"),
		"Sync.LastReached":      keep("cleared with sync.target by the same drop: production's record"),
		"Sync.Hint":             keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.HintInterval":     keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.HintSpread":       keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.HintSeen":         keep("cleared with sync.target by the same drop: production's record"),
		"Sync.RefSeen":          keep("cleared with sync.target by the same drop: production's record"),
		"Sync.HintResolver":     keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.AllowRelease":     keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Release":          keep("cleared with sync.target by the same drop: production's record"),
		"Sync.AllowIntervals":   keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.IntervalMin":      keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.IntervalMax":      keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.HintIntervalMin":  keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.HintIntervalMax":  keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Intervals":        keep("cleared with sync.target by the same drop: production's record"),
		"Sync.UnitsPending":     keep("cleared with sync.target by the same drop: production's record"),
		"Sync.AllowManager":     keep("cleared with sync.target by the same drop: nothing to follow"),
		"Sync.Manager":          keep("cleared with sync.target by the same drop: production's record"),

		"Sources": keep("how this machine fetches releases from its vendor; a read, " +
			"reaching nothing production owns"),
		"Sources.HTTPS": keep("credentials by secret name; the secrets travel in the export " +
			"as every secret does"),

		// Not on the drop list, and handled harder than dropping would
		// be: `installation import` calls SucceedSigning, which retires
		// the key as a predecessor and clears the current one, so the
		// machine does not claim to sign with a key it does not hold.
		"Signing":              keep("retired by SucceedSigning on import, not dropped"),
		"Signing.PublicKey":    keep("cleared by SucceedSigning; the new machine mints its own"),
		"Signing.PQKey":        keep("retired with PublicKey by SucceedSigning; the new machine mints its own"),
		"Signing.PreviousKeys": keep("the chain of what this installation used to sign with"),

		"AttestationSalt": keep("preserved deliberately (RFC 0025 decision 10): re-minting " +
			"breaks configuration-digest continuity on the machine that " +
			"most needs its history to line up"),

		// Not on the drop list for the same reason as Signing: `installation
		// import` clears it for every machine, sandbox or not, because it
		// describes the old machine's runtime (RFC 0040).
		"Stopped": keep("cleared by import, not dropped: the old machine's stop"),

		// A floor reaches nothing: it only refuses weaker keys, and an
		// import carries it as found (RFC 0076 §5.3).
		"Crypto": keep("a floor on the secret state's keys, which reaches no production system"),
	}
}

// Every field of an installation has a verdict, and every verdict has a field.
func TestEveryInstallationFieldIsClassifiedForASandbox(t *testing.T) {
	classified := sandboxClassification()

	var walked []string
	for _, path := range installationFieldPaths() {
		walked = append(walked, path)
		if _, ok := classified[path]; !ok {
			t.Errorf("Installation.%s is not classified: nobody has said whether a "+
				"sandbox may keep it.\nAdd it to sandboxClassification() with a "+
				"reason, and to domain.SandboxDrops() if a sandbox rebuilt from a "+
				"production export could use it to reach production.", path)
		}
	}

	known := make(map[string]bool, len(walked))
	for _, p := range walked {
		known[p] = true
	}
	for path := range classified {
		assert.Truef(t, known[path],
			"%s is classified and no longer exists; the table is describing a "+
				"document that has moved on", path)
	}

	// A verdict with no reason is a verdict nobody can review.
	for path, verdict := range classified {
		assert.NotEmptyf(t, verdict.why, "%s is classified without saying why", path)
	}
}

// The classification and the code agree about what is dropped.
//
// The half the walk above cannot check: a field can be classified `drop` and
// not be on SandboxDrops, which is the failure that leaves the table honest and
// the machine leaky.
func TestTheDropListMatchesTheClassification(t *testing.T) {
	var claimed []string
	for path, verdict := range sandboxClassification() {
		// Sub-fields only: the parent is classified for the walk's
		// benefit, and naming both would count each drop twice.
		if verdict.drop && strings.Contains(path, ".") {
			claimed = append(claimed, path)
		}
	}
	sort.Strings(claimed)

	var actual []string
	for _, d := range domain.SandboxDrops() {
		// `backup.targets` as an operator reads it, `Backup.Targets` as
		// the walk produces it. Compared case-insensitively rather than
		// by mapping one onto the other, because a mapping is a third
		// spelling to keep in step.
		actual = append(actual, d.Field)
		assert.NotEmptyf(t, d.Why, "%s is dropped without saying what a sandbox would do with it", d.Field)
		assert.NotEmptyf(t, d.Noun, "%s is dropped without a name a sentence can use", d.Field)
	}
	sort.Strings(actual)

	require.Len(t, actual, len(claimed),
		"the drop list and the classification disagree about how much is dropped:\n"+
			"  dropped:    %v\n  classified: %v", actual, claimed)
	for i := range actual {
		assert.Equal(t, strings.ToLower(claimed[i]), strings.ToLower(actual[i]))
	}
}

// installationFieldPaths lists every field of an installation, one level into
// the structs it holds.
//
// One level rather than all of them: the leaves below that are inside slice
// elements -- one notify target's URL, one backup target's credential name --
// and those are properties of the entry rather than of the document. Dropping
// is by list, never by field within a list.
func installationFieldPaths() []string {
	var out []string
	t := reflect.TypeOf(domain.Installation{})
	for i := range t.NumField() {
		f := t.Field(i)
		out = append(out, f.Name)
		if f.Type.Kind() != reflect.Struct {
			continue
		}
		for j := range f.Type.NumField() {
			out = append(out, f.Name+"."+f.Type.Field(j).Name)
		}
	}
	return out
}

// A sandbox keeps its identity and loses its reach.
func TestSandboxedDropsReachAndKeepsEverythingElse(t *testing.T) {
	inst := domain.Installation{
		ID:      "inst_01PRODUCTION",
		Product: "demo",
		Domains: []string{"app.example"},
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{
			{URL: "s3://customer-bucket/backups", Credentials: "s3"},
		}},
		Notify: domain.NotifyConfig{Targets: []domain.NotifyTargetConfig{
			{Name: "oncall", URLSecret: "slack_webhook"},
		}},
		Parameters:      map[string]string{"http_port": "8443"},
		AttestationSalt: "0123456789abcdef",
	}

	sandbox, dropped := inst.Sandboxed()

	assert.Equal(t, domain.ModeDev, sandbox.Mode)
	assert.Empty(t, sandbox.Backup.Targets, "a sandbox kept production's bucket")
	assert.Empty(t, sandbox.Notify.Targets, "a sandbox kept production's alerting")

	// Identity and everything a sandbox needs to run.
	assert.Equal(t, inst.ID, sandbox.ID, "the id is preserved deliberately")
	assert.Equal(t, inst.Domains, sandbox.Domains)
	assert.Equal(t, inst.Parameters, sandbox.Parameters)
	assert.Equal(t, inst.AttestationSalt, sandbox.AttestationSalt)

	// The original is untouched, so a caller comparing before and after is
	// comparing two things rather than one thing twice.
	//
	// **Contents and not just length.** `out := i` copies the struct and
	// hands over its slice headers intact, so a drop that cleared a slice
	// in place rather than replacing the header would reach through into
	// the caller's installation -- and a length assertion passes for that,
	// because the elements are still there and merely empty. Found by a
	// mutation that did exactly this and survived.
	assert.Equal(t, []domain.BackupTargetConfig{
		{URL: "s3://customer-bucket/backups", Credentials: "s3"},
	}, inst.Backup.Targets)
	assert.Equal(t, []domain.NotifyTargetConfig{
		{Name: "oncall", URLSecret: "slack_webhook"},
	}, inst.Notify.Targets)

	require.Len(t, dropped, 2, "the report does not name everything it removed")
	assert.Equal(t, "backup.targets", dropped[0].Field)
	assert.Equal(t, "notify.targets", dropped[1].Field)

	// The sentence an operator actually reads: what was taken, then why,
	// once rather than per item.
	assert.Equal(t,
		"dropped 1 backup target and 1 notify target -- a sandbox must not "+
			"write into production's bucket or report into production's alerting",
		domain.DescribeSandboxDrops(dropped))
}

// An export from a machine that had none says nothing about dropping.
//
// A summary line reporting "dropped 0 backup targets" on the ordinary import is
// noise that trains an operator to skip the sentence that will one day matter.
func TestSandboxedSaysNothingWhenThereWasNothingToDrop(t *testing.T) {
	sandbox, dropped := domain.Installation{ID: "inst_01A", Product: "demo"}.Sandboxed()

	assert.Equal(t, domain.ModeDev, sandbox.Mode)
	assert.Empty(t, dropped)
	assert.Empty(t, domain.DescribeSandboxDrops(dropped))
}

// The sentence counts, which is why it is built rather than written.
//
// "dropped 2 backup target" reads as a typo, and a summary an operator stops
// reading the details of is a summary that stops working -- the details are
// what tell them their sandbox is not wired to production.
func TestTheDropSummaryAgreesWithItsCount(t *testing.T) {
	inst := domain.Installation{
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{
			{URL: "s3://one/backups"}, {URL: "s3://two/backups"},
		}},
	}

	_, dropped := inst.Sandboxed()
	require.Len(t, dropped, 1)
	assert.Equal(t,
		"dropped 2 backup targets -- a sandbox must not write into production's bucket",
		domain.DescribeSandboxDrops(dropped))
}

// A sandbox drops every sync setting, whether or not a target is among them:
// an authority, a credential name and production's serials are production's.
func TestASandboxDropsSyncWithoutATarget(t *testing.T) {
	in := domain.Installation{Sync: domain.SyncConfig{
		Authority: domain.AuthorityKeys{"RWQkey"}, Credentials: "sync_s3",
		Applied: &domain.SyncDocument{Serial: 7},
	}}
	out, dropped := in.Sandboxed()
	assert.Equal(t, domain.SyncConfig{}, out.Sync)
	require.Len(t, dropped, 1)
	assert.Equal(t, "sync.target", dropped[0].Field)
}
