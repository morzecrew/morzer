package suite

import (
	"context"
	"math"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/clitest"
	"github.com/morzecrew/morzer/test/fakes"
)

// `doctor` is what an operator runs when something is wrong, so its behaviour
// on a broken machine is the behaviour that matters. A diagnostic that is only
// tested against a healthy installation is a diagnostic tested in the one state
// nobody runs it in.
//
// Every case here asserts the remedy as well as the finding: a check that says
// something is wrong without saying what to do has done half a job, which is
// this project's own rule.

func findResult(t *testing.T, report ops.DoctorReport, id string) events0 {
	t.Helper()
	for _, r := range report.Results {
		if r.ID == id {
			return events0{Status: string(r.Status), Message: r.Message, Remedy: r.Remedy}
		}
	}
	t.Fatalf("doctor produced no check %q", id)
	return events0{}
}

type events0 struct{ Status, Message, Remedy string }

func TestDoctorOnAMachineWithNoReleaseInstalled(t *testing.T) {
	h := newHarness(t)

	// An installation, but nothing installed over it -- the state between
	// `init` and the first `update`.
	inst := domain.Installation{
		SchemaVersion: domain.InstallationSchemaVersion,
		ID:            "inst_01", Product: "demo",
		CreatedAt: domain.NewTime(h.Deps.Now()), Policy: domain.DefaultPolicy(),
	}
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "runtime.release")
	// A warning, not a failure: this is a legitimate state, and exiting
	// non-zero over it would make `doctor` useless as a post-init check.
	assert.Equal(t, "warn", found.Status)
	assert.Contains(t, found.Remedy, "morzer update")

	// Other checks may legitimately fail on a bare installation -- there
	// are no secrets and no directories a release would have created. What
	// this test pins is the release check itself, not the overall verdict.
	for _, r := range report.Results {
		if r.ID == "runtime.release" && r.Status == "fail" {
			t.Errorf("the absence of a release was reported as a failure")
		}
	}
}

// TestDoctorReportsAReleaseItCannotRead is the state a half-finished fetch or a
// hand-deleted directory leaves behind.
func TestDoctorReportsAReleaseItCannotRead(t *testing.T) {
	h := newHarness(t)
	h.install()

	// The state still points at the release; the release is gone.
	require.NoError(t, os.RemoveAll(h.Release.Root))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err, "doctor must diagnose a broken release, not fail on it")

	found := findResult(t, report, "runtime.release")
	assert.Equal(t, "fail", found.Status)
	// Naming the version and the path is what turns this into something an
	// operator can act on.
	assert.Contains(t, found.Message, "1.2.0")
	assert.Contains(t, found.Message, h.Release.Root)
}

func TestDoctorReportsARuntimeItCannotReach(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Fail["Status"] = domain.RuntimeError(nil, "cannot connect to the Docker daemon")

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	// A failure, not a warning: nothing the release runs can be up, and a
	// monitor that reads doctor's exit code has to see it.
	services := findResult(t, report, "runtime.services")
	assert.Equal(t, "fail", services.Status)
	assert.Equal(t, events.CheckFail, report.Worst)
	assert.Contains(t, services.Remedy, "docker info")
	// The adapter's message already names the failure; prefixing it once
	// produced "cannot read service status: cannot read service status".
	assert.Equal(t, 1, strings.Count(services.Message, "cannot connect"),
		"the adapter's message was duplicated")

	// And the health check does not then probe a runtime it cannot see.
	health := findResult(t, report, "runtime.health")
	assert.Contains(t, strings.ToLower(health.Message), "not probed")
}

func TestDoctorReportsServicesThatAreDown(t *testing.T) {
	h := newHarness(t)
	h.install()

	h.Runtime.Services = map[string]ports.ServiceState{
		"app": {Name: "app", State: "running", Health: ports.HealthHealthy},
		"db":  {Name: "db", State: "exited", ExitCode: 137},
	}

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	// A warning: an operator may have stopped it on purpose.
	found := findResult(t, report, "runtime.services")
	assert.Equal(t, "warn", found.Status)
	// The service that is down is named; the one that is up is not the
	// operator's problem.
	assert.Contains(t, found.Message, "db")
}

// TestDoctorSaysNothingAboutHealthWhenNothingIsRunning stops a stopped
// deployment producing a wall of connection refusals that say nothing the
// service list has not already said.
func TestDoctorSaysNothingAboutHealthWhenNothingIsRunning(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Services = map[string]ports.ServiceState{
		"app": {Name: "app", State: "exited"},
	}

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "runtime.health")
	assert.Contains(t, strings.ToLower(found.Message), "not probed")
}

func TestDoctorReportsAFailingHealthCheck(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Services = map[string]ports.ServiceState{
		"app": {Name: "app", State: "running", Health: ports.HealthHealthy},
	}
	h.Health.Healthy = false

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	// A failure, not a warning: a product running and failing its health
	// checks is broken, and nobody gets there on purpose (#292).
	found := findResult(t, report, "runtime.health")
	assert.Equal(t, "fail", found.Status)
	assert.Equal(t, events.CheckFail, report.Worst)
	assert.NotEmpty(t, found.Message, "a failing probe reported nothing")
}

// TestDoctorFailsOnAServiceRunningUnhealthy, which is up and broken rather than
// down. It was reported as not running, "app (running)", and only warned, so a
// product whose Docker healthcheck failed never notified at error level.
func TestDoctorFailsOnAServiceRunningUnhealthy(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Services = map[string]ports.ServiceState{
		// Two replicas of one service, named once.
		"app-1":  {Name: "app", Container: "app-1", State: "running", Health: ports.HealthUnhealthy},
		"app-2":  {Name: "app", Container: "app-2", State: "running", Health: ports.HealthUnhealthy},
		"db":     {Name: "db", State: "running", Health: ports.HealthHealthy},
		"worker": {Name: "worker", State: "exited", ExitCode: 137},
	}

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "runtime.services")
	assert.Equal(t, "fail", found.Status)
	assert.Equal(t, "service(s) running, unhealthy: app; not running: worker (exited)", found.Message)
	assert.Equal(t, events.CheckFail, report.Worst)
}

// A one-off run listed under a service is none of its instances: its state
// says nothing of the service's health, nor is it one more service (#704).
func TestDoctorJudgesServicesWithoutTheirOneOffRuns(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Services = map[string]ports.ServiceState{
		"app":     {Name: "app", State: "running", Health: ports.HealthHealthy},
		"app-run": {Name: "app", Container: "demo-app-run-0a1b2c3d", State: "paused", OneOff: true},
		"db-run":  {Name: "db", Container: "demo-db-run-0a1b2c3d", State: "running", Health: ports.HealthUnhealthy, OneOff: true},
		"db":      {Name: "db", State: "running", Health: ports.HealthHealthy},
	}

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "runtime.services")
	assert.Equal(t, "ok", found.Status, found.Message)
	assert.Equal(t, "2 service(s) running", found.Message)
}

// TestDoctorProbesHealthBesideAnUnhealthyService: a container that is running
// is probed whatever Docker says of it, and "no services are running" was
// untrue of one that is.
func TestDoctorProbesHealthBesideAnUnhealthyService(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Services = map[string]ports.ServiceState{
		"app": {Name: "app", State: "running", Health: ports.HealthUnhealthy},
	}
	h.Health.Healthy = false

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "runtime.health")
	assert.NotContains(t, found.Message, "not probed")
	assert.Equal(t, "fail", found.Status)
}

// TestDoctorReportsThatNoBackupExists is the finding an operator most wants
// before an update, and the one a fresh installation always produces.
func TestDoctorReportsThatNoBackupExists(t *testing.T) {
	h := newHarness(t)
	h.install()

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "backup.freshness")
	assert.NotEqual(t, "ok", found.Status)
	assert.Contains(t, found.Remedy, "morzer backup")
}

// backupsOfSize is the backup engine the growth check reads, with sizes the
// test chooses.
//
// The shared fake reports every backup as a kilobyte, which cannot express the
// only case backup.growth exists for: a backup large enough that the retention
// count stops fitting on the disk.
type backupsOfSize struct {
	*fakes.Backup
	refs []ports.BackupRef

	// manifests is what Inspect answers for each ref, by id; a ref without
	// one is answered by the shared fake, which knows none of them.
	manifests map[string]ports.BackupManifest
}

func (b backupsOfSize) List(context.Context) ([]ports.BackupRef, error) { return b.refs, nil }

func (b backupsOfSize) Inspect(ctx context.Context, ref ports.BackupRef) (ports.BackupManifest, error) {
	if m, ok := b.manifests[ref.ID]; ok {
		return m, nil
	}
	return b.Backup.Inspect(ctx, ref)
}

// seedBackups points the deps at backups of the given sizes, newest first.
func seedBackups(t *testing.T, h *harness, keep int, sizes ...int64) {
	t.Helper()
	ctx := context.Background()

	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	inst.Policy.RetainBackups = keep
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))

	refs := make([]ports.BackupRef, 0, len(sizes))
	for i, size := range sizes {
		refs = append(refs, ports.BackupRef{
			ID:   "backup-" + string(rune('a'+i)),
			At:   domain.NewTime(h.Deps.Now()),
			Size: size,
		})
	}
	h.Deps.Backup = backupsOfSize{Backup: h.Backup, refs: refs}
}

// TestDoctorDoesNotReportARetentionPolicyThatCannotFitAsSatisfied is the
// overflow case.
//
// Four backups of four exbibytes is a requirement no disk can meet, and it is
// also the multiplication that wraps int64 back to exactly zero -- at which
// point the shortfall came out negative, compared as satisfied, and the check
// reported ok about a policy that can never be met.
func TestDoctorDoesNotReportARetentionPolicyThatCannotFitAsSatisfied(t *testing.T) {
	h := newHarness(t)
	h.install()

	const huge = int64(1) << 62 // four of these is 2^64
	seedBackups(t, h, 4, huge)

	// Driven, so the verdict is about the arithmetic rather than about how
	// much room the machine running the suite happens to have.
	h.Deps.FreeSpace = func(string) (int64, error) { return 64 << 30, nil }

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "backup.growth")
	assert.Equal(t, "warn", found.Status,
		"a retention policy no disk can satisfy was reported as fitting")
	assert.Contains(t, found.Message, "keeping 4 backups")
	assert.NotEmpty(t, found.Remedy)
}

// TestDoctorWarnsWhenTheNextBackupWillNotFitEvenThoughRetentionIsFull is the
// steady state, which is where an installation spends its whole life.
//
// Retention is full, so there is no further growth to make room for -- and the
// next backup still has to be written in full before the oldest one is pruned.
// Comparing only against the remaining growth reported ok the night before
// ENOSPC.
func TestDoctorWarnsWhenTheNextBackupWillNotFitEvenThoughRetentionIsFull(t *testing.T) {
	h := newHarness(t)
	h.install()

	const petabyte = int64(1) << 50
	seedBackups(t, h, 2, petabyte, petabyte)

	// Driven rather than measured. This check compares against the real
	// filesystem, so without a seam the verdict depends on how much room
	// the machine running the suite happens to have -- and a host with more
	// free space than the seeded backup silently flips the branch under
	// test. Half a backup: retention is already full, and the next one
	// still does not fit.
	h.Deps.FreeSpace = func(string) (int64, error) { return petabyte / 2, nil }

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "backup.growth")
	assert.Equal(t, "warn", found.Status,
		"a disk with less free space than one backup was reported as fitting")
	// The message says which of the two conditions tripped, because the
	// remedies differ: this one is not fixed by lowering retention.
	assert.Contains(t, found.Message, "the next backup")
	assert.NotEmpty(t, found.Remedy)
}

// seedManifests points the deps at backups holding the given components, one
// backup per list, each stored at the sum of its records' stored sizes that
// are not below zero.
func seedManifests(t *testing.T, h *harness, keep int, backups ...[]ports.ComponentRecord) {
	t.Helper()
	seedBackups(t, h, keep)
	fake, ok := h.Deps.Backup.(backupsOfSize)
	require.True(t, ok, "seedBackups did not install its fake")
	fake.manifests = map[string]ports.BackupManifest{}
	for i, components := range backups {
		id := "backup-" + string(rune('a'+i))
		var stored int64
		for _, c := range components {
			stored += max(c.Size, 0)
		}
		fake.refs = append(fake.refs, ports.BackupRef{ID: id, At: domain.NewTime(h.Deps.Now()), Size: stored})
		fake.manifests[id] = ports.BackupManifest{SchemaVersion: 5, ID: id, Components: components}
	}
	h.Deps.Backup = fake
}

func compressedRecord(path string, stored, logicalSize int64) ports.ComponentRecord {
	return ports.ComponentRecord{
		Component: ports.ComponentVolumes, Path: path, Size: stored,
		Encryption: ports.EncryptionAge, Compression: ports.CompressionZstd, LogicalSize: &logicalSize,
	}
}

// RFC 0081 decision 15: a capture writes everything uncompressed before it
// compresses anything, so the next backup needs its logical size free while it
// runs, however small it is stored.
func TestDoctorWarnsWhenTheNextBackupFitsStoredButNotUncompressed(t *testing.T) {
	h := newHarness(t)
	h.install()

	const mib = int64(1) << 20
	seedManifests(t, h, 2, []ports.ComponentRecord{compressedRecord("volumes/pgdata.tar.zst.age", mib, 1024*mib)})
	h.Deps.FreeSpace = func(string) (int64, error) { return 10 * mib, nil }

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "backup.growth")
	assert.Equal(t, "warn", found.Status,
		"a backup stored in 1 MiB that writes 1 GiB while it runs was said to fit in 10 MiB")
	assert.Contains(t, found.Message, "the next backup")
}

// ...and what the capture reserves is the logical total plus its largest
// component once more, since encryption writes each stored copy beside its
// plaintext: free space between the two is a capture that will refuse.
func TestDoctorReservesTheLargestComponentOnTopOfTheNextBackup(t *testing.T) {
	const mib = int64(1) << 20
	backup := []ports.ComponentRecord{
		compressedRecord("volumes/pgdata.tar.zst.age", 5*mib, 600*mib),
		compressedRecord("volumes/uploads.tar.zst.age", 5*mib, 400*mib),
	}

	for free, want := range map[int64]string{1200 * mib: "warn", 1700 * mib: "ok"} {
		h := newHarness(t)
		h.install()
		seedManifests(t, h, 2, backup)
		h.Deps.FreeSpace = func(string) (int64, error) { return free, nil }

		report, err := ops.Doctor(context.Background(), h.Deps)
		require.NoError(t, err)
		found := findResult(t, report, "backup.growth")
		assert.Equal(t, want, found.Status,
			"with %s free, a capture that reserves 1000 MiB plus 600 MiB was reported %s: %s",
			domain.ByteSize(free), found.Status, found.Message)
	}
}

// Before schema 5, the stored total and the largest stored component stand in
// for both figures, which closes the same gap for the backups taken today.
func TestDoctorJudgesAnUncompressedHistoryByItsStoredComponents(t *testing.T) {
	h := newHarness(t)
	h.install()

	const mib = int64(1) << 20
	seedManifests(t, h, 1, []ports.ComponentRecord{
		{Component: ports.ComponentVolumes, Path: "volumes/pgdata.tar.age", Size: 600 * mib, Encryption: ports.EncryptionAge},
		{Component: ports.ComponentVolumes, Path: "volumes/uploads.tar.age", Size: 400 * mib, Encryption: ports.EncryptionAge},
	})
	h.Deps.FreeSpace = func(string) (int64, error) { return 1200 * mib, nil }

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)

	found := findResult(t, report, "backup.growth")
	assert.Equal(t, "warn", found.Status,
		"a 1000 MiB backup whose capture reserves 1600 MiB was said to fit in 1200 MiB")
	assert.Contains(t, found.Message, "the next backup")
}

// The figures come from manifests, which are files anybody with access to the
// disk can edit, so each one that cannot be what a capture wrote must still
// leave the reservation erring high: a manifest that will not read counts its
// stored size twice, a logical size below zero counts the stored size instead
// and a stored size below zero counts nothing, and a sum past the integer range
// stays at its top rather than wrapping below any free space. Where the figure
// is known, the warning names it.
func TestDoctorReservesWhatAManifestCannotSayAsMuchAsItCould(t *testing.T) {
	const mib = int64(1) << 20
	half := int64(math.MaxInt64/2 + 1)
	for name, tc := range map[string]struct {
		seed func(*harness)
		free int64
		next int64
	}{
		"a manifest that will not read": {
			seed: func(h *harness) { seedBackups(t, h, 1, 600*mib) },
			free: 1000 * mib,
			next: 1200 * mib,
		},
		"sizes below zero": {
			seed: func(h *harness) {
				seedManifests(t, h, 1, []ports.ComponentRecord{
					compressedRecord("volumes/pgdata.tar.zst.age", 600*mib, -(1 << 40)),
					compressedRecord("volumes/uploads.tar.zst.age", 5*mib, 400*mib),
					{Component: ports.ComponentFiles, Path: "files.tar.age", Size: -(1 << 40),
						Encryption: ports.EncryptionAge},
				})
			},
			free: 1200 * mib,
			next: 1600 * mib,
		},
		// A manifest that names no component still has its stored bytes, and
		// a capture of the same data needs at least those.
		"a manifest that names no component": {
			seed: func(h *harness) {
				seedManifests(t, h, 1, []ports.ComponentRecord{})
				fake, ok := h.Deps.Backup.(backupsOfSize)
				require.True(t, ok)
				fake.refs[0].Size = 600 * mib
				h.Deps.Backup = fake
			},
			free: 500 * mib,
			next: 600 * mib,
		},
		"logical sizes whose sum overflows": {
			seed: func(h *harness) {
				seedManifests(t, h, 1, []ports.ComponentRecord{
					compressedRecord("volumes/pgdata.tar.zst.age", 5*mib, half),
					compressedRecord("volumes/uploads.tar.zst.age", 5*mib, half),
				})
			},
			free: 1 << 50,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			tc.seed(h)
			h.Deps.FreeSpace = func(string) (int64, error) { return tc.free, nil }

			report, err := ops.Doctor(context.Background(), h.Deps)
			require.NoError(t, err)
			found := findResult(t, report, "backup.growth")
			assert.Equal(t, "warn", found.Status,
				"with %s free, the next backup was said to fit: %s", domain.ByteSize(tc.free), found.Message)
			assert.Contains(t, found.Message, "the next backup")
			if tc.next > 0 {
				assert.Contains(t, found.Message, "needs about "+domain.ByteSize(tc.next).String())
			}
		})
	}
}

// The backup engine is wired in the CLI layer, and what it should do with a
// project configuration that will not assemble depends on which command asked
// for it -- so the two tests below drive `morzer` itself.

// breakTheProjectConfiguration leaves the installation holding a parameter the
// release does not declare, and returns its name.
//
// What a release that dropped a parameter leaves behind on a machine whose
// operator had set it. Nothing else is disturbed: the release on disk is still
// exactly the one that was installed.
func breakTheProjectConfiguration(t *testing.T, r *clitest.Runner) string {
	t.Helper()
	const name = "a_parameter_a_newer_release_dropped"

	ctx := context.Background()
	store := state.New(domain.PathsUnder(r.Root, "demo"))

	inst, err := store.LoadInstallation(ctx)
	require.NoError(t, err)
	// Added to whatever the installation already holds rather than
	// replacing it: the scenario is one parameter the release dropped
	// *alongside* the declared ones, and wiping the rest would also remove
	// the values that make the deployment resolvable in the first place.
	if inst.Parameters == nil {
		inst.Parameters = map[string]string{}
	}
	inst.Parameters[name] = "1"
	require.NoError(t, store.SaveInstallation(ctx, inst))

	return name
}

// TestTakingABackupRefusesWhenTheProjectConfigurationWillNotResolve pins the
// refusal, because the alternative is silent and unrecoverable.
//
// Without the project configuration the engine cannot read the project's named
// volumes, so a release with a backup hook produces a backup holding that
// hook's database dump, none of the volumes, and a success message. The
// operator finds out during a restore.
func TestTakingABackupRefusesWhenTheProjectConfigurationWillNotResolve(t *testing.T) {
	r := clitest.NewInstalled(t)
	name := breakTheProjectConfiguration(t, r)

	// The parameter is named, because "the configuration is broken" is not
	// something anybody can act on.
	r.Run("backup").Failed().OutputContains(name)

	// And a restore, for the same reason in the other direction: it would
	// put the database back and silently leave every volume as it is.
	r.Run("restore").Failed().OutputContains(name)
}

// TestReadOnlyBackupCommandsStillWorkWhenTheProjectConfigurationWillNotResolve
// is the other half of the same decision.
//
// A configuration that will not resolve is exactly when an operator runs these,
// and a `backup list` that refuses would hide the backups they are trying to
// restore from.
func TestReadOnlyBackupCommandsStillWorkWhenTheProjectConfigurationWillNotResolve(t *testing.T) {
	r := clitest.NewInstalled(t)
	breakTheProjectConfiguration(t, r)

	r.Run("backup", "list").ExitCode(0).OutputContains("no backups")

	// `doctor` most of all. Its backup checks exist only while an engine is
	// attached, so the freshness check appearing at all is the evidence that
	// the attach stayed tolerant -- and the coverage check is where the
	// configuration failure is reported by name.
	r.Run("doctor").OutputContains(
		"a recent backup exists",
		"cannot resolve the project")
}

// TestStatusOnAMachineWhoseRuntimeIsUnreachable pins that `status` degrades
// rather than failing: it has to work on a machine with a broken daemon,
// because that is when somebody runs it.
func TestStatusOnAMachineWhoseRuntimeIsUnreachable(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Runtime.Fail["Status"] = domain.RuntimeError(nil, "cannot connect to the Docker daemon")

	status, err := ops.GetStatus(context.Background(), h.Deps)
	require.NoError(t, err, "status must degrade, not fail")

	assert.Equal(t, "demo", status.Product)
	require.NotEmpty(t, status.Problems, "the unreachable runtime is not reported")
	assert.Contains(t, strings.Join(status.Problems, " "), "cannot connect")
}

// TestApplyDoesNotTakeAnUnhealthyProductsPortForAConflict. The port check is
// skipped while the project runs, since its own listeners would be reported as
// conflicts, and a product whose every container was unhealthy counted as not
// running, so `apply` refused over the port the product itself held.
func TestApplyDoesNotTakeAnUnhealthyProductsPortForAConflict(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	inst := h.install()
	h.setHookEnv()
	held, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = held.Close() })
	addr, ok := held.Addr().(*net.TCPAddr)
	require.True(t, ok)
	inst.Parameters = map[string]string{"http_port": strconv.Itoa(addr.Port)}
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
	h.Runtime.Services = map[string]ports.ServiceState{
		"app": {Name: "app", State: "running", Health: ports.HealthUnhealthy},
		"db":  {Name: "db", State: "running", Health: ports.HealthUnhealthy},
	}

	_, err = ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err, "apply took the product's own port for a conflict")
}

// refusingRegistry answers every probe with the error its runtime gave.
type refusingRegistry struct {
	*fakes.Runtime
	err error
}

func (r refusingRegistry) ProbeRegistry(context.Context, string) error { return r.err }

// The registry check's remedy is the runtime's, so an installation whose
// engine logs in with another tool is not sent to `docker login`. A failure
// with no remedy of its own names no tool.
func TestDoctorTakesTheRegistrysRemedyFromTheRuntime(t *testing.T) {
	h := newHarness(t)
	h.install()

	h.Deps.Runtime = refusingRegistry{Runtime: h.Runtime,
		err: domain.RuntimeError(nil, "the registry refused access").
			WithHint("run `podman login <registry>`")}
	check := doctorCheck(t, h, "network.registry")
	assert.Equal(t, events.CheckWarn, check.Status, check.Message)
	assert.Equal(t, "run `podman login <registry>`; an update that cannot pull an image it needs stops, leaving the running release as it is",
		check.Remedy)

	h.Deps.Runtime = refusingRegistry{Runtime: h.Runtime,
		err: domain.RuntimeError(nil, "no route to host")}
	check = doctorCheck(t, h, "network.registry")
	assert.Equal(t, events.CheckWarn, check.Status, check.Message)
	assert.Equal(t, "check network access and registry credentials; an update that cannot pull an image it needs stops, leaving the running release as it is",
		check.Remedy)
}
