package suite

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The writers of fleet schema 10 (#722, #723): a row whose keys are in an
// identity object beside it, and a row left in place while nothing in it
// changed, until its heartbeat.

// schema10Rig is an authority rig whose machine applied a document stating
// schema 10, so it writes its row in it.
func schema10Rig(t *testing.T) *authorityRig {
	t.Helper()
	a := newAuthorityRig(t)
	a.h.Deps.FleetSchema = domain.FleetIdentitySchema
	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	require.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	return a
}

// identityOnTarget is the identity object beside the machine's row in dir.
func identityOnTarget(t *testing.T, dir string, inst domain.Installation) (domain.FleetIdentity, []byte) {
	t.Helper()
	key, err := domain.FleetIdentityKey(inst.Product, inst.ID)
	require.NoError(t, err)
	body, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(key)))
	require.NoError(t, err)
	var identity domain.FleetIdentity
	require.NoError(t, json.Unmarshal(body, &identity))
	return identity, body
}

// rowAsRead is the machine's row on the target in dir, its keys filled in from
// the identity object it names, as a reader reads it.
func rowAsRead(t *testing.T, dir string, inst domain.Installation) domain.FleetRow {
	t.Helper()
	row, _ := publishedRow(t, dir, inst)
	if row.IdentityDigest != "" {
		identity, body := identityOnTarget(t, dir, inst)
		require.Equal(t, domain.IdentityDigest(body), row.IdentityDigest)
		row.SigningKey, row.SigningKeys, row.AgeRecipient = identity.SigningKey, identity.SigningKeys, identity.AgeRecipient
	}
	return row
}

// fleetPublishTo publishes the row and returns the report.
func fleetPublishTo(t *testing.T, h *harness, opts ops.FleetPublishOptions) ops.FleetPublishReport {
	t.Helper()
	result, err := ops.FleetPublish(context.Background(), h.Deps, opts)
	require.NoError(t, err)
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	return report
}

// A machine whose authority reads schema 10 writes its keys into identity.json
// beside its row, with no signature of its own, and names it by digest. The
// authority reads the keys back through the row: `fleet ls` shows them and
// `state publish` encrypts to the recipient the identity carries.
func TestASchema10RowCarriesItsKeysInItsIdentity(t *testing.T) {
	a := schema10Rig(t)
	inst := installation(t, a.h)

	row, _ := publishedRow(t, a.offsite, inst)
	require.Equal(t, domain.FleetIdentitySchema, row.Schema)
	assert.Empty(t, row.SigningKey, "a schema 10 row carried its keys")
	assert.Empty(t, row.AgeRecipient, "a schema 10 row carried its recipient")
	identity, body := identityOnTarget(t, a.offsite, inst)
	assert.Equal(t, domain.IdentityDigest(body), row.IdentityDigest)
	assert.Equal(t, domain.FleetIdentity{
		Schema: domain.FleetIdentitySchema, SigningKey: inst.Signing.PublicKey,
		SigningKeys: []string{inst.Signing.PublicKey}, AgeRecipient: a.recipient,
	}, identity)
	idKey, err := domain.FleetIdentityKey(inst.Product, inst.ID)
	require.NoError(t, err)
	for _, ext := range []string{".minisig", ports.SignaturesExt} {
		assert.NoFileExists(t, filepath.Join(a.offsite, filepath.FromSlash(idKey))+ext, "the identity was signed")
	}

	status := a.fleetRowStatus(t)
	require.Empty(t, status.Problem)
	assert.Equal(t, ops.FleetVerified, status.Signature)
	require.NotNil(t, status.Row)
	assert.Equal(t, inst.Signing.PublicKey, status.Row.SigningKey)
	assert.Equal(t, a.recipient, status.Row.AgeRecipient)

	report, err := a.publishSerial(t, 101, "parameters:\n  log_level: info\n")
	require.NoError(t, err)
	assert.Equal(t, a.recipient, report.Recipient)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, "info", installation(t, a.h).Parameters["log_level"])

	// What `fleet publish --json` reports is the row as a reader reads it:
	// the keys a roster entry is copied from stay in it.
	dry := fleetPublishTo(t, a.h, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{DryRun: true}}})
	assert.Equal(t, inst.Signing.PublicKey, dry.Row.SigningKey)
	assert.Equal(t, row.IdentityDigest, dry.Row.IdentityDigest)
}

// A schema 10 row signed by a key the roster does not name, as after a rotation
// the roster has not heard of, is named as such: the key it claims is in its
// identity object, not in the row.
func TestASchema10RowSignedByAnotherKeyIsNamed(t *testing.T) {
	a := schema10Rig(t)
	_, err := ops.RotateSigningKey(context.Background(), a.h.Deps, ops.Options{})
	require.NoError(t, err)
	clockLater(a.h, time.Minute)
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	row, _ := publishedRow(t, a.offsite, a.inst)
	require.NotEmpty(t, row.IdentityDigest)
	require.Empty(t, row.SigningKey)

	status := a.fleetRowStatus(t)
	assert.Equal(t, ops.FleetSignedByAnotherKey, status.Signature, status.Problem)
	assert.Contains(t, status.Problem, "the roster does not name")

	// An identity that is not the one the row names claims no key.
	identity, _ := identityOnTarget(t, a.offsite, a.inst)
	identity.SigningKeys = nil
	other, err := json.Marshal(identity)
	require.NoError(t, err)
	idKey, err := domain.FleetIdentityKey(a.inst.Product, a.inst.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(a.offsite, filepath.FromSlash(idKey)), other, 0o644))
	assert.Equal(t, ops.FleetUnverifiable, a.fleetRowStatus(t).Signature)
}

// The identity is written when the row on the target names another, as a key
// rotation makes it, and otherwise once an hour, as facts are (#721), so one a
// bucket's lifecycle rule took is back within the hour.
func TestTheIdentityIsWrittenOnlyWhenItChanges(t *testing.T) {
	a := schema10Rig(t)
	at := time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC)
	a.h.Deps.Now = func() time.Time { return at }
	puts := 0
	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: []string{"/" + domain.IdentityFileName}, puts: &puts}
	t.Cleanup(func() { a.h.Deps.Objects = objects })
	publish := func() int {
		t.Helper()
		puts = 0
		report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
		require.Len(t, report.Targets, 1)
		require.True(t, report.Targets[0].Published, report.Targets[0].Error)
		return puts
	}

	assert.Equal(t, 1, publish(), "the first publish of the hour left the identity out")
	for range 3 {
		at = at.Add(time.Minute)
		assert.Zero(t, publish(), "an identity the row on the target names was written again")
	}

	before, _ := identityOnTarget(t, a.offsite, a.inst)
	a.h.Deps.Objects = objects
	_, err := ops.RotateSigningKey(context.Background(), a.h.Deps, ops.Options{})
	require.NoError(t, err)
	a.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: []string{"/" + domain.IdentityFileName}, puts: &puts}
	at = at.Add(time.Minute)
	assert.Equal(t, 1, publish(), "a rotated key did not reach the identity")
	after, body := identityOnTarget(t, a.offsite, a.inst)
	assert.NotEqual(t, before.SigningKey, after.SigningKey)
	row, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, domain.IdentityDigest(body), row.IdentityDigest)
	at = at.Add(time.Minute)
	assert.Zero(t, publish())

	at = time.Date(2026, 8, 3, 14, 0, 0, 0, time.UTC)
	assert.Equal(t, 1, publish(), "the first publish of the next hour left the identity out")
}

// heartbeatRig is a schema 10 machine whose fleet timer runs every minute with
// a heartbeat of fifteen, on a clock the test moves.
func heartbeatRig(t *testing.T) (*authorityRig, *time.Time) {
	t.Helper()
	a := schema10Rig(t)
	inst := installation(t, a.h)
	inst.Policy.FleetInterval, inst.Policy.FleetHeartbeat = "1m0s", "15m0s"
	require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), inst))
	at := time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC)
	a.h.Deps.Now = func() time.Time { return at }
	return a, &at
}

// A row nothing in which changed but published_at is left on the target until
// the heartbeat would pass before the next run: one with a field changed is
// written at once, and so is a forced one. A row of schema 9, whose readers
// judge it by the interval, is never left.
func TestAnUnchangedRowWaitsForItsHeartbeat(t *testing.T) {
	a, at := heartbeatRig(t)
	puts := 0
	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putCounting{ObjectStore: objects, suffixes: []string{"/status.json", "/status.json.minisig"}, puts: &puts}
	publish := func(when time.Duration, opts ops.FleetPublishOptions) ops.FleetPublishTarget {
		t.Helper()
		*at = time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC).Add(when)
		puts = 0
		report := fleetPublishTo(t, a.h, opts)
		require.Len(t, report.Targets, 1)
		return report.Targets[0]
	}
	written := func(t *testing.T, status ops.FleetPublishTarget) {
		t.Helper()
		assert.True(t, status.Published, "the row was not written")
		assert.Empty(t, status.Unchanged)
		assert.Equal(t, 2, puts, "the row and its signature were not both written")
	}
	left := func(t *testing.T, status ops.FleetPublishTarget) {
		t.Helper()
		assert.False(t, status.Published, "an unchanged row was written inside its heartbeat")
		assert.NotEmpty(t, status.Unchanged)
		assert.Zero(t, puts, "an unchanged row or its signature was written inside its heartbeat")
	}

	written(t, publish(0, ops.FleetPublishOptions{}))
	row, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, "15m0s", row.Heartbeat)
	left(t, publish(time.Minute, ops.FleetPublishOptions{}))
	left(t, publish(13*time.Minute+39*time.Second, ops.FleetPublishOptions{}))
	// The next run may come an interval and a random delay of up to a
	// third of it later, after the heartbeat has passed.
	written(t, publish(13*time.Minute+41*time.Second, ops.FleetPublishOptions{}))
	left(t, publish(15*time.Minute, ops.FleetPublishOptions{}))

	inst := installation(t, a.h)
	inst.Policy.RetainAttestations = 3
	require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), inst))
	written(t, publish(16*time.Minute, ops.FleetPublishOptions{}))
	left(t, publish(17*time.Minute, ops.FleetPublishOptions{}))
	written(t, publish(18*time.Minute, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{Force: true}}}))
	// A clock set back before the last write: the row there is newer, and
	// the report says so rather than calling it unchanged.
	back := publish(17*time.Minute, ops.FleetPublishOptions{})
	assert.Empty(t, back.Unchanged, "a row written after now was called unchanged")
	assert.Contains(t, back.Declined, "newer row")

	authorityStates(t, a.h, a.key, domain.FleetSetsSchema)
	for _, minute := range []time.Duration{19, 20} {
		written(t, publish(minute*time.Minute, ops.FleetPublishOptions{}))
	}
	row, _ = publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, domain.FleetSetsSchema, row.Schema)
	assert.Empty(t, row.Heartbeat, "a schema 9 row stated a heartbeat")
}

// A target that refuses the identity gets no row naming it: the row already
// there stays, and a later run writes the row.
func TestARowIsNotWrittenWhereItsIdentityWasRefused(t *testing.T) {
	a := schema10Rig(t)
	before, _ := publishedRow(t, a.offsite, a.inst)
	clockLater(a.h, time.Minute)
	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "/" + domain.IdentityFileName}

	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{Force: true}}})
	require.Len(t, report.Targets, 1)
	assert.False(t, report.Targets[0].Published, "a row was written beside an identity its target refused")
	assert.Contains(t, report.Targets[0].Error, "identity object did not reach it")
	after, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, before.PublishedAt, after.PublishedAt, "the row there was replaced")

	a.h.Deps.Objects = objects
	clockLater(a.h, time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.Empty(t, a.fleetRowStatus(t).Problem)
}

// targetRefusing refuses every write to the target whose URL holds dir, while
// refuse is set.
type targetRefusing struct {
	ports.ObjectStore
	dir    string
	refuse *bool
}

func (s targetRefusing) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	if *s.refuse && strings.Contains(ref.String(), s.dir) {
		return assert.AnError
	}
	return s.ObjectStore.PutObject(ctx, ref, key, data)
}

// A row is left only on a target that took it: one that refused it is written
// again at the next run, beside one that is left.
func TestARowIsLeftOnlyWhereItWasWritten(t *testing.T) {
	a, at := heartbeatRig(t)
	other := filepath.Join(t.TempDir(), "other")
	inst := installation(t, a.h)
	inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "file://" + other})
	require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), inst))
	refuse := true
	a.h.Deps.Objects = targetRefusing{ObjectStore: a.h.Deps.Objects, dir: other, refuse: &refuse}
	publish := func(when time.Duration) (first, second ops.FleetPublishTarget) {
		t.Helper()
		*at = time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC).Add(when)
		report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
		require.Len(t, report.Targets, 2)
		return report.Targets[0], report.Targets[1]
	}

	first, second := publish(0)
	require.True(t, first.Published)
	require.NotEmpty(t, second.Error)
	first, second = publish(time.Minute)
	assert.NotEmpty(t, first.Unchanged, "the row was written again where it was")
	assert.Empty(t, second.Unchanged, "a target that refused the row was taken to hold it")
	assert.NotEmpty(t, second.Error)

	refuse = false
	first, second = publish(2 * time.Minute)
	assert.NotEmpty(t, first.Unchanged)
	assert.True(t, second.Published, second.Error)
	_, second = publish(3 * time.Minute)
	assert.NotEmpty(t, second.Unchanged)
}

// A row that reached the target while its signature did not is not taken to be
// there: the next run writes both, rather than leaving the target holding a
// row its reader cannot verify until the heartbeat.
func TestARowWhoseSignatureFailedIsWrittenAgain(t *testing.T) {
	a, at := heartbeatRig(t)
	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "/status.json.minisig"}
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.Len(t, report.Targets, 1)
	require.True(t, report.Targets[0].Published, "the row did not reach the target")
	require.NotEmpty(t, report.Targets[0].Error, "the signature was not refused")

	a.h.Deps.Objects = objects
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	assert.Empty(t, report.Targets[0].Unchanged, "a row whose signature failed was left in place")
	assert.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.Equal(t, ops.FleetVerified, a.fleetRowStatus(t).Signature)
}

// A rewrite that does not complete forgets the row written before it: the
// target may now hold the new row beside the old signature, so the next run
// writes both rather than calling the row unchanged.
func TestARewriteThatFailsForgetsTheRowBeforeIt(t *testing.T) {
	a, at := heartbeatRig(t)
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)

	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "/status.json.minisig"}
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{Force: true}}})
	require.True(t, report.Targets[0].Published, "the forced row did not reach the target")
	require.NotEmpty(t, report.Targets[0].Error, "the signature was not refused")

	a.h.Deps.Objects = objects
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	assert.Empty(t, report.Targets[0].Unchanged, "the row before a failed rewrite was taken to be there")
	assert.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.Equal(t, ops.FleetVerified, a.fleetRowStatus(t).Signature)
}

// A run that writes a row stating no heartbeat forgets the row written before
// it, so a heartbeat set again does not leave in place a row the target no
// longer holds.
func TestARowWrittenWithoutAHeartbeatForgetsTheRowBeforeIt(t *testing.T) {
	a, at := heartbeatRig(t)
	set := func(beat string, retain int) {
		t.Helper()
		inst := installation(t, a.h)
		inst.Policy.FleetHeartbeat, inst.Policy.RetainAttestations = beat, retain
		require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), inst))
	}
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)

	set("", 3)
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	require.Empty(t, report.Row.Heartbeat)

	set("15m0s", 0)
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	assert.Empty(t, report.Targets[0].Unchanged, "a row the target no longer held was left in place")
	assert.True(t, report.Targets[0].Published, report.Targets[0].Error)
	row, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, "15m0s", row.Heartbeat)
}

// A row that went unsigned because signing failed is written again once it
// can be signed, though nothing in it changed.
func TestARowThatWentUnsignedIsSignedAtTheNextRun(t *testing.T) {
	a, at := heartbeatRig(t)
	signer := a.h.Deps.Signer
	a.h.Deps.Signer = onSign{Signer: signer, comment: "morzer fleet " + a.inst.Product + " " + a.inst.ID,
		hook: func() error { return assert.AnError }}
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{TargetOptions: ops.TargetOptions{Options: ops.Options{Force: true}}})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	require.False(t, report.Signed, "the row was signed")

	a.h.Deps.Signer = signer
	*at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	assert.Empty(t, report.Targets[0].Unchanged, "a row that went unsigned was left unsigned")
	assert.True(t, report.Signed)
	assert.Equal(t, ops.FleetVerified, a.fleetRowStatus(t).Signature)
}

// fleet.heartbeat is a duration of at least a minute and of at least the
// fleet interval, unset by default, which leaves every run writing the row.
func TestTheFleetHeartbeatSetting(t *testing.T) {
	h := newHarness(t)
	h.install()
	got, err := ops.GetSetting(context.Background(), h.Deps, "fleet.heartbeat")
	require.NoError(t, err)
	assert.Empty(t, got.Value)

	// Refused by the setting, quoting what was given, before the state is
	// checked as a whole.
	err = setSettings(t, h, map[string]string{"fleet.heartbeat": "30s"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"30s" is not a duration of at least 1m`)
	err = setSettings(t, h, map[string]string{"fleet.heartbeat": "soon"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"soon" is not a duration of at least 1m`)

	require.NoError(t, setSettings(t, h, map[string]string{"fleet.interval": "5m"}))
	err = setSettings(t, h, map[string]string{"fleet.heartbeat": "2m"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "fleet.heartbeat 2m0s is shorter than the fleet interval, 5m0s")

	require.NoError(t, setSettings(t, h, map[string]string{"fleet.heartbeat": "15m"}))
	assert.Equal(t, "15m0s", installation(t, h).Policy.FleetHeartbeat)
	got, err = ops.GetSetting(context.Background(), h.Deps, "fleet.heartbeat")
	require.NoError(t, err)
	assert.Equal(t, "15m0s", got.Value)

	err = setSettings(t, h, map[string]string{"fleet.interval": "30m"})
	require.Error(t, err, "the interval was moved past the heartbeat")
	require.NoError(t, setSettings(t, h, map[string]string{"fleet.interval": "30m", "fleet.heartbeat": "1h"}))
	// A setting the heartbeat does not touch is not refused for it.
	inst := installation(t, h)
	inst.Policy.FleetInterval = "2h0m0s"
	require.NoError(t, h.Deps.State.SaveInstallation(context.Background(), inst))
	require.NoError(t, setSettings(t, h, map[string]string{"update.check": "true"}))

	_, err = ops.SetSettings(context.Background(), h.Deps, ops.SetSettingsOptions{Unset: []string{"fleet.heartbeat"}})
	require.NoError(t, err)
	assert.Empty(t, installation(t, h).Policy.FleetHeartbeat)
}

// Through git, each commit of the machine's fleet ref holds the identity, and
// doctor reads the row's age against the heartbeat.
func TestAGitFleetCommitKeepsTheIdentity(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	r.h.Secrets.SetMachineRecipient(r.recipient)
	authorityStates(t, r.h, r.key, domain.FleetIdentitySchema)
	inst := installation(t, r.h)
	inst.Policy.FleetInterval, inst.Policy.FleetHeartbeat = "1m0s", "15m0s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	key, err := domain.FleetKey(inst.Product, inst.ID)
	require.NoError(t, err)
	fleetRef := "refs/heads/" + strings.TrimSuffix(key, "/"+domain.FleetFileName)
	idKey, err := domain.FleetIdentityKey(inst.Product, inst.ID)
	require.NoError(t, err)

	for i := range 2 {
		if i > 0 {
			inst.Policy.RetainAttestations = 3
			require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
			r.h.Deps.Objects = freshObjects(t, r, g)
			clockLater(r.h, time.Minute)
		}
		report := fleetPublishTo(t, r.h, ops.FleetPublishOptions{})
		require.True(t, report.Targets[0].Published, report.Targets[0].Error)
		assert.Equal(t, "1", gitRun(t, g.dir, "rev-list", "--count", fleetRef))
		assert.Contains(t, gitRun(t, g.dir, "ls-tree", "-r", "--name-only", fleetRef), idKey,
			"commit %d of the fleet ref left the identity out", i+1)
	}

	list, err := ops.FleetList(ctx, r.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: g.url()}, StaleAfter: -1,
		Roster: domain.FleetRoster{Schema: 1, Installations: []domain.FleetRosterEntry{{
			Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey,
		}}},
	})
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	require.NotNil(t, list.Rows[0].Row, list.Rows[0].Problem)
	assert.Equal(t, r.recipient, list.Rows[0].Row.AgeRecipient)

	// Ten minutes is past two one-minute periods and inside the heartbeat.
	clockLater(r.h, 10*time.Minute)
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor warned of a row its heartbeat leaves in place")
	clockLater(r.h, 7*time.Minute)
	assert.Equal(t, events.CheckWarn, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor passed a row older than its heartbeat and a period")

	// The longest heartbeat a duration holds is no reason to warn of a row
	// written this instant.
	inst = installation(t, r.h)
	inst.Policy.FleetHeartbeat = time.Duration(1<<63 - 1).Round(time.Second).String()
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	r.h.Deps.Objects = freshObjects(t, r, g)
	report := fleetPublishTo(t, r.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.Equal(t, events.CheckOK, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor warned of a row written this instant")

	// A row of schema 9 states no heartbeat and is written at every run, so
	// doctor allows it two periods, whatever the machine's heartbeat.
	authorityStates(t, r.h, r.key, domain.FleetSetsSchema)
	r.h.Deps.Objects = freshObjects(t, r, g)
	report = fleetPublishTo(t, r.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	require.Empty(t, report.Row.Heartbeat)
	clockLater(r.h, 10*time.Minute)
	assert.Equal(t, events.CheckWarn, doctorCheck(t, r.h, "network.sync_repository").Status,
		"doctor allowed a row that states no heartbeat the machine's")
}

// recipientSwapped answers a machine recipient of its own in place of the
// store's, as a machine whose age key changed does.
type recipientSwapped struct {
	ports.SecretStore
	recipient string
}

func (s recipientSwapped) Recipients(ctx context.Context) ([]ports.Recipient, error) {
	recipients, err := s.SecretStore.Recipients(ctx)
	for i, r := range recipients {
		if r.Kind == ports.RecipientMachine {
			recipients[i].PublicKey = s.recipient
		}
	}
	return recipients, err
}

// A publish that writes a changed identity and then fails to write the row
// leaves the old row beside the new identity, so the next publish sends the
// identity again though the row there names it from the same hour: here the
// machine's key changed back, and the row would otherwise be written beside
// the identity that no longer matches it (#889).
func TestAnIdentityIsSentAgainAfterARowThatFailed(t *testing.T) {
	a := schema10Rig(t)
	at := time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC)
	a.h.Deps.Now = func() time.Time { return at }
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	_, before := identityOnTarget(t, a.offsite, a.inst)

	other, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	secrets, objects := a.h.Deps.Secrets, a.h.Deps.Objects
	a.h.Deps.Secrets = recipientSwapped{SecretStore: secrets, recipient: other.Recipient().String()}
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "/" + domain.FleetFileName}
	at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.False(t, report.Targets[0].Published, "the row was written")
	_, changed := identityOnTarget(t, a.offsite, a.inst)
	require.NotEqual(t, before, changed, "the changed identity did not reach the target before the row failed")

	a.h.Deps.Secrets, a.h.Deps.Objects = secrets, objects
	at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	_, after := identityOnTarget(t, a.offsite, a.inst)
	row, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, domain.IdentityDigest(after), row.IdentityDigest, "the row was written beside an identity it does not name")
	assert.Empty(t, a.fleetRowStatus(t).Problem)
}

// The facts are sent again after a row that failed, as the identity is: the
// row there names facts this machine may have replaced beside it (#889).
func TestTheFactsAreSentAgainAfterARowThatFailed(t *testing.T) {
	f := newFactsRig(t)
	require.NotNil(t, f.state(t).Facts, "setting sync.recipient made no facts")
	at := time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC)
	f.h.Deps.Now = func() time.Time { return at }
	puts := 0
	objects := f.h.Deps.Objects
	t.Cleanup(func() { f.h.Deps.Objects = objects })
	counting := putCounting{ObjectStore: objects, suffixes: []string{"/" + domain.FactsFileName}, puts: &puts}
	publish := func(store ports.ObjectStore) ops.FleetPublishTarget {
		t.Helper()
		puts = 0
		f.h.Deps.Objects = store
		at = at.Add(time.Minute)
		report := fleetPublishTo(t, f.h, ops.FleetPublishOptions{})
		require.Len(t, report.Targets, 1)
		return report.Targets[0]
	}

	require.True(t, publish(counting).Published)
	require.Equal(t, 1, puts, "the first publish of the hour left the facts out")
	require.True(t, publish(counting).Published)
	require.Zero(t, puts, "facts the row there names were sent again")
	require.False(t, publish(putFailing{ObjectStore: counting, suffix: "/" + domain.FleetFileName}).Published,
		"the row was written")
	require.Zero(t, puts, "facts the row there names were sent again")
	target := publish(counting)
	require.True(t, target.Published, target.Error)
	assert.Equal(t, 1, puts, "the facts beside a row that failed were taken to be the ones it names")
}

// A publish waits for another to finish with the record of rows written, so one
// run's note that a target took its row whole never stands for another's write
// cut off (#889).
func TestAPublishWaitsForAnotherWithTheRecord(t *testing.T) {
	a := schema10Rig(t)
	before, _ := publishedRow(t, a.offsite, a.inst)
	release, err := a.h.Locker.Acquire(context.Background(), "fleet-rows", ports.LockOptions{
		Owner: ports.LockOwner{PID: 4321, Type: "fleet-rows"},
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = release() })

	clockLater(a.h, time.Minute)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err = ops.FleetPublish(ctx, a.h.Deps, ops.FleetPublishOptions{})
	require.Error(t, err, "a publish wrote while another held the record")
	after, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, before.PublishedAt, after.PublishedAt, "the row was written while another publish held the record")
}

// A target whose note this run could not take back is not written: the note
// would read, at the next run, as a write this one cut off that finished.
func TestATargetWhoseNoteCannotBeTakenBackIsNotWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	a := schema10Rig(t)
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	before, _ := publishedRow(t, a.offsite, a.inst)
	require.FileExists(t, a.h.Paths.FleetRowsFile())

	manager := a.h.Paths.ManagerDir()
	require.NoError(t, os.Chmod(manager, 0o500))
	t.Cleanup(func() { _ = os.Chmod(manager, 0o750) })
	clockLater(a.h, time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.NoError(t, os.Chmod(manager, 0o750))
	assert.False(t, report.Targets[0].Published, "a target whose note stayed was written")
	assert.Contains(t, report.Targets[0].Error, "could not be updated")
	after, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, before.PublishedAt, after.PublishedAt)

	clockLater(a.h, time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	assert.True(t, report.Targets[0].Published, report.Targets[0].Error)
}

// A publish waits for the record another holds, rather than failing at once.
func TestAPublishWaitsForTheRecord(t *testing.T) {
	a := schema10Rig(t)
	clockLater(a.h, time.Minute)
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.True(t, a.h.Locker.Waited("fleet-rows"), "the publish took the record without waiting for it")
}

// Where one target's note is taken back while another's is left, a record that
// cannot be updated refuses only the first, and one whose write then fails
// still keeps the second's note.
func TestTakingANoteBackKeepsTheOthers(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	a, at := heartbeatRig(t)
	other := filepath.Join(t.TempDir(), "other")
	inst := installation(t, a.h)
	inst.Backup.Targets = append(inst.Backup.Targets, domain.BackupTargetConfig{URL: "file://" + other})
	require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), inst))
	refuseOther, refuseFirst := true, false
	a.h.Deps.Objects = targetRefusing{
		ObjectStore: targetRefusing{ObjectStore: a.h.Deps.Objects, dir: other, refuse: &refuseOther},
		dir:         a.offsite, refuse: &refuseFirst,
	}
	publish := func(when time.Duration) (first, second ops.FleetPublishTarget) {
		t.Helper()
		*at = time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC).Add(when)
		report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
		require.Len(t, report.Targets, 2)
		return report.Targets[0], report.Targets[1]
	}
	first, _ := publish(0)
	require.True(t, first.Published, first.Error)
	refuseOther = false
	_, second := publish(2 * time.Minute)
	require.True(t, second.Published, second.Error)

	// The first target's note is past its heartbeat, the second's is not.
	manager := a.h.Paths.ManagerDir()
	require.NoError(t, os.Chmod(manager, 0o500))
	t.Cleanup(func() { _ = os.Chmod(manager, 0o750) })
	first, second = publish(14 * time.Minute)
	require.NoError(t, os.Chmod(manager, 0o750))
	assert.Contains(t, first.Error, "could not be updated")
	assert.NotEmpty(t, second.Unchanged, "a target whose note was not taken back was reported as refused")

	refuseFirst = true
	first, second = publish(14*time.Minute + 30*time.Second)
	require.NotEmpty(t, first.Error)
	require.NotEmpty(t, second.Unchanged)
	_, second = publish(15 * time.Minute)
	assert.NotEmpty(t, second.Unchanged, "taking one target's note back lost another's")
}

// A git target whose note this run could not take back is not written either:
// the note also decides whether the next run leaves the row in place, and it
// would describe the row before this one (#890).
func TestAGitTargetWhoseNoteStaysIsNotWritten(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root writes through a read-only directory")
	}
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	r.h.Secrets.SetMachineRecipient(r.recipient)
	authorityStates(t, r.h, r.key, domain.FleetIdentitySchema)
	inst := installation(t, r.h)
	inst.Policy.FleetInterval, inst.Policy.FleetHeartbeat = "1m0s", "15m0s"
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	publish := func() ops.FleetPublishTarget {
		t.Helper()
		r.h.Deps.Objects = freshObjects(t, r, g)
		report := fleetPublishTo(t, r.h, ops.FleetPublishOptions{})
		require.Len(t, report.Targets, 1)
		return report.Targets[0]
	}
	require.True(t, publish().Published)

	// Another row, while the record cannot be updated.
	other, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	r.h.Secrets.SetMachineRecipient(other.Recipient().String())
	manager := r.h.Paths.ManagerDir()
	require.NoError(t, os.Chmod(manager, 0o500))
	t.Cleanup(func() { _ = os.Chmod(manager, 0o750) })
	clockLater(r.h, time.Minute)
	refused := publish()
	require.NoError(t, os.Chmod(manager, 0o750))
	assert.Contains(t, refused.Error, "could not be updated")

	// Back to the first row, inside the heartbeat: what the target holds is it.
	r.h.Secrets.SetMachineRecipient(r.recipient)
	clockLater(r.h, time.Minute)
	publish()
	list, err := ops.FleetList(ctx, r.h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: g.url()}, StaleAfter: -1,
		Roster: domain.FleetRoster{Schema: 1, Installations: []domain.FleetRosterEntry{{
			Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey,
		}}},
	})
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	require.NotNil(t, list.Rows[0].Row, list.Rows[0].Problem)
	assert.Equal(t, r.recipient, list.Rows[0].Row.AgeRecipient,
		"the target was left holding a row this machine no longer publishes")
}

// A record this run cannot read is taken back before any target is written,
// as a note it can read is: read again by a later run, it would stand for
// the write this one cut off.
func TestARecordThatCannotBeReadIsTakenBack(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads through a file's mode")
	}
	a := schema10Rig(t)
	at := time.Date(2026, 8, 3, 13, 5, 0, 0, time.UTC)
	a.h.Deps.Now = func() time.Time { return at }
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)

	other, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	secrets, objects := a.h.Deps.Secrets, a.h.Deps.Objects
	a.h.Deps.Secrets = recipientSwapped{SecretStore: secrets, recipient: other.Recipient().String()}
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: "/" + domain.FleetFileName}
	rows := a.h.Paths.FleetRowsFile()
	require.NoError(t, os.Chmod(rows, 0))
	at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.False(t, report.Targets[0].Published, "the row was written")
	if err := os.Chmod(rows, 0o640); err != nil {
		require.ErrorIs(t, err, fs.ErrNotExist)
	}

	a.h.Deps.Secrets, a.h.Deps.Objects = secrets, objects
	at = at.Add(time.Minute)
	report = fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	assert.Empty(t, a.fleetRowStatus(t).Problem, "a note the last run could not read stood for its write")
}

// A record that can be neither read nor removed refuses every target, and the
// summary names the record rather than the targets.
func TestARecordThatCanBeNeitherReadNorRemovedRefusesEveryTarget(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads through a file's mode")
	}
	a := schema10Rig(t)
	report := fleetPublishTo(t, a.h, ops.FleetPublishOptions{})
	require.True(t, report.Targets[0].Published, report.Targets[0].Error)
	before, _ := publishedRow(t, a.offsite, a.inst)

	rows, manager := a.h.Paths.FleetRowsFile(), a.h.Paths.ManagerDir()
	require.NoError(t, os.Chmod(rows, 0))
	require.NoError(t, os.Chmod(manager, 0o500))
	t.Cleanup(func() { _ = os.Chmod(manager, 0o750); _ = os.Chmod(rows, 0o640) })
	clockLater(a.h, time.Minute)
	result, err := ops.FleetPublish(context.Background(), a.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	require.NoError(t, os.Chmod(manager, 0o750))
	report, ok := result.Data.(ops.FleetPublishReport)
	require.True(t, ok)
	assert.Contains(t, report.Targets[0].Error, "could not be updated")
	assert.NotContains(t, result.Summary, "did not answer")
	assert.Contains(t, result.Summary, "could not be updated")
	after, _ := publishedRow(t, a.offsite, a.inst)
	assert.Equal(t, before.PublishedAt, after.PublishedAt, "a target was written beside a note the run could not read")
}
