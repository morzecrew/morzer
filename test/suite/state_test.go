package suite

import (
	"bytes"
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

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	signmldsa "github.com/morzecrew/morzer/internal/adapters/sign/mldsa"
	mldsaverify "github.com/morzecrew/morzer/internal/adapters/verify/mldsa"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// The authority's side (RFC 0057 P4): `state publish` addresses a document to
// a machine only through a row the roster's key verifies, and the machine
// applies what it wrote.

// authorityRig is a sync rig whose machine publishes its fleet row to the
// target it follows, with a roster naming its key.
type authorityRig struct {
	*syncRig
	target string
	roster domain.FleetRoster
}

func newAuthorityRig(t *testing.T) *authorityRig {
	t.Helper()
	ctx := context.Background()
	r := newSyncRig(t)
	r.h.Secrets.SetMachineRecipient(r.recipient)
	a := &authorityRig{syncRig: r, target: "file://" + r.offsite}

	inst := installation(t, r.h)
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: a.target}}
	require.NoError(t, r.h.Deps.State.SaveInstallation(ctx, inst))
	_, err := ops.FleetPublish(ctx, r.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	a.roster = domain.FleetRoster{Schema: 1, Installations: []domain.FleetRosterEntry{{
		Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey,
	}}}
	return a
}

func (a *authorityRig) publishOpts(doc string) ops.StatePublishOptions {
	return ops.StatePublishOptions{
		TargetOptions: ops.TargetOptions{URL: a.target},
		Roster:        a.roster, Product: a.inst.Product, InstallationID: a.inst.ID,
		Document: []byte(doc), Signer: a.authority,
	}
}

func (a *authorityRig) statePublish(t *testing.T, opts ops.StatePublishOptions) (ops.StatePublishReport, error) {
	t.Helper()
	return ops.StatePublish(context.Background(), a.h.Deps, opts)
}

// What `state publish` writes is what the machine applies, and `state ls`
// shows the serial published and the serial applied.
func TestAnAuthorityPublishesAndTheMachineApplies(t *testing.T) {
	a := newAuthorityRig(t)
	report, err := a.statePublish(t, a.publishOpts("parameters:\n  log_level: debug\n"))
	require.NoError(t, err)
	now := a.h.Deps.Now()
	assert.Equal(t, now.UnixMilli(), report.Serial, "the serial is not the time in milliseconds")
	assert.Equal(t, now.Add(ops.DefaultDesiredStateValidity).UTC(), report.ExpiresAt.UTC())
	assert.Equal(t, a.recipient, report.Recipient)
	assert.Equal(t, domain.MinisignKeyID(a.key), report.AuthorityKeyID)

	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, "debug", installation(t, a.h).Parameters["log_level"])

	list, err := ops.StateList(context.Background(), a.h.Deps, ops.StateListOptions{
		TargetOptions: ops.TargetOptions{URL: a.target}, Roster: a.roster,
	})
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	row := list.Rows[0]
	assert.Equal(t, report.Serial, row.Published)
	assert.Equal(t, ops.FleetVerified, row.Signature)
	require.NotNil(t, row.Sync)
	require.NotNil(t, row.Sync.Applied, "the row the cycle published does not report the document")
	assert.Equal(t, report.Serial, row.Sync.Applied.Serial)
}

// A document reaches only a machine the roster vouches for, through a row its
// key signed (decision 13).
func TestStatePublishAddressesOnlyAMachineTheRosterVouchesFor(t *testing.T) {
	other := signer.New(filepath.Join(t.TempDir(), "other.key"), "other")
	otherKey, err := other.EnsureKey(context.Background())
	require.NoError(t, err)

	for name, tc := range map[string]struct {
		edit func(a *authorityRig, o *ops.StatePublishOptions)
		want string
	}{
		"no roster": {
			edit: func(_ *authorityRig, o *ops.StatePublishOptions) { o.Roster = domain.FleetRoster{} },
			want: "needs --expect",
		},
		"an installation the roster does not list": {
			edit: func(_ *authorityRig, o *ops.StatePublishOptions) {
				o.InstallationID = "inst_01NOTINTHEROSTER0000000000"
			},
			want: "does not list",
		},
		"a roster key the row was not signed with": {
			edit: func(_ *authorityRig, o *ops.StatePublishOptions) {
				o.Roster.Installations[0].PublicKey = otherKey.Line
			},
			want: "does not verify against the roster's key",
		},
		"no row published": {
			edit: func(a *authorityRig, _ *ops.StatePublishOptions) {
				require.NoError(t, os.RemoveAll(filepath.Join(a.offsite, "fleet")))
			},
			want: "no fleet row is published",
		},
		"no target": {
			edit: func(_ *authorityRig, o *ops.StatePublishOptions) { o.URL = "" },
			want: "needs --target",
		},
		"not a change document": {
			edit: func(_ *authorityRig, o *ops.StatePublishOptions) { o.Document = []byte("colour: blue\n") },
			want: "is not a section of a change document",
		},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAuthorityRig(t)
			opts := a.publishOpts("parameters:\n  log_level: debug\n")
			tc.edit(a, &opts)
			_, err := a.statePublish(t, opts)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			_, statErr := os.Stat(filepath.Join(a.offsite, "state"))
			assert.True(t, os.IsNotExist(statErr), "a refused publish wrote under state/")
		})
	}
}

// A document names morzer only for a machine whose row shows a morzer that
// reads it: an older one refuses the document whole.
func TestStatePublishNamesMorzerOnlyToOneThatReadsIt(t *testing.T) {
	a := newAuthorityRig(t)
	const doc = "manager:\n  min_version: 0.32.0\n"
	runs := func(version string) {
		a.h.Deps.ManagerVersion = domain.MustParseVersion(version)
		_, err := ops.FleetPublish(context.Background(), a.h.Deps, ops.FleetPublishOptions{})
		require.NoError(t, err)
	}
	for _, older := range []string{"0.30.0", "0.30.0-5-gabc1234"} {
		runs(older)
		_, err := a.statePublish(t, a.publishOpts(doc))
		require.Error(t, err, older)
		assert.Contains(t, domain.AsError(err).Message, "is from morzer "+older+", which refuses the manager section")
	}
	runs("0.31.0")
	_, err := a.statePublish(t, a.publishOpts(doc))
	require.NoError(t, err)
}

// A machine whose row shows 0.26.0 or later gets its document compressed, and
// applies it; one on an older manager gets it plain (#726).
func TestAMachineThatReadsCompressedDocumentsAppliesOne(t *testing.T) {
	a := newAuthorityRig(t)
	republish := func(version string) {
		a.h.Deps.ManagerVersion = domain.MustParseVersion(version)
		_, err := ops.FleetPublish(context.Background(), a.h.Deps, ops.FleetPublishOptions{})
		require.NoError(t, err)
	}
	republish("0.25.0")
	doc := "parameters:\n  log_level: debug\n"
	plain, err := a.statePublish(t, a.publishOpts(doc))
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)

	republish("0.26.0")
	// The same document, under a serial as long: only compression makes it
	// smaller.
	opts := a.publishOpts(doc)
	opts.Serial = plain.Serial + 1
	compressed, err := a.statePublish(t, opts)
	require.NoError(t, err)
	assert.Less(t, compressed.Bytes, plain.Bytes, "the document was not compressed")
	synced := a.syncOK(t)
	assert.Equal(t, domain.SyncOK, synced.Result)
	assert.Equal(t, compressed.Serial, synced.Serial, "the machine did not read the compressed document")
}

// A pair is written once: a serial that is not newer than the newest published
// is refused, and a dry run writes nothing.
func TestStatePublishWritesEachSerialOnce(t *testing.T) {
	a := newAuthorityRig(t)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Serial = 50
	_, err := a.statePublish(t, opts)
	require.NoError(t, err)

	for _, serial := range []int64{50, 49} {
		opts.Serial = serial
		_, err := a.statePublish(t, opts)
		require.Error(t, err, "serial %d", serial)
		assert.Contains(t, err.Error(), "not newer than document 50")
	}

	opts.Serial, opts.DryRun = 60, true
	report, err := a.statePublish(t, opts)
	require.NoError(t, err)
	assert.True(t, report.DryRun)
	_, err = os.Stat(filepath.Join(a.offsite, filepath.FromSlash(report.Document)))
	assert.True(t, os.IsNotExist(err), "a dry run wrote the document")
}

// A publish leaves the newest three complete pairs, and removes the rest.
func TestStatePublishKeepsTheNewestThree(t *testing.T) {
	a := newAuthorityRig(t)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	var last ops.StatePublishReport
	for serial := int64(1); serial <= 5; serial++ {
		opts.Serial = serial
		var err error
		last, err = a.statePublish(t, opts)
		require.NoError(t, err)
	}
	assert.Equal(t, []int64{2}, last.Pruned, "the fifth publish pruned other than the one pair below the newest three")

	entries, err := os.ReadDir(filepath.Join(a.offsite, "state", a.inst.Product, a.inst.ID))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{
		"3.age", "3.age.minisig", "4.age", "4.age.minisig", "5.age", "5.age.minisig",
	}, names)
}

// An authority with an ML-DSA key signs with both: the ciphertext, then its
// `.sigs`, then its `.minisig`, and a machine pinning both keys applies it.
// A prune takes a pair's set with it (RFC 0078 D1).
func TestStatePublishSignsWithBothKeys(t *testing.T) {
	ctx := context.Background()
	a := newAuthorityRig(t)
	a.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	pq := signmldsa.New(filepath.Join(t.TempDir(), "authority.key.mldsa65"), domain.SuiteMLDSA65)
	pk, err := pq.Mint(ctx)
	require.NoError(t, err)
	inst := installation(t, a.h)
	inst.Sync.Authority = domain.AuthorityKeys{a.key, pk.String()}
	require.NoError(t, a.h.Deps.State.SaveInstallation(ctx, inst))

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.SetSigner = pq
	var last ops.StatePublishReport
	for serial := int64(1); serial <= 5; serial++ {
		opts.Serial = serial
		last, err = a.statePublish(t, opts)
		require.NoError(t, err)
	}
	assert.Equal(t, last.Document+ports.SignaturesExt, last.SignatureSet)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, "debug", installation(t, a.h).Parameters["log_level"])

	entries, err := os.ReadDir(filepath.Join(a.offsite, "state", a.inst.Product, a.inst.ID))
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	assert.ElementsMatch(t, []string{
		"3.age", "3.age.sigs", "3.age.minisig", "4.age", "4.age.sigs", "4.age.minisig",
		"5.age", "5.age.sigs", "5.age.minisig",
	}, names)
}

// A publish cut off after the set and before the minisign signature leaves no
// document: the set alone does not make one.
func TestAPublishCutOffBeforeItsMinisignSignatureLeavesNoDocument(t *testing.T) {
	a := newAuthorityRig(t)
	pq := signmldsa.New(filepath.Join(t.TempDir(), "authority.key.mldsa65"), domain.SuiteMLDSA65)
	_, err := pq.Mint(context.Background())
	require.NoError(t, err)
	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: ".minisig"}
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.SetSigner, opts.Serial = pq, 7
	_, err = a.statePublish(t, opts)
	require.Error(t, err)

	doc, _ := domain.DesiredStateKeys(a.inst.Product, a.inst.ID, 7)
	_, err = os.Stat(filepath.Join(a.offsite, filepath.FromSlash(doc+ports.SignaturesExt)))
	require.NoError(t, err, "the set is written before the minisign signature")

	// And the machine, pinning both keys, finds no document there.
	a.h.Deps.Objects = objects
	a.h.Deps.Checker = mldsaverify.NewChecker(signer.NewChecker())
	pqKeys, err := pq.PublicKeys(context.Background())
	require.NoError(t, err)
	a.inst = installation(t, a.h)
	a.inst.Sync.Authority = domain.AuthorityKeys{a.key, pqKeys[0].String()}
	require.NoError(t, a.h.Deps.State.SaveInstallation(context.Background(), a.inst))
	report := a.syncOK(t)
	assert.Equal(t, domain.SyncAbsent, report.Result)
	assert.Zero(t, report.Serial, "a ciphertext and a set with no minisign signature were read as a document")
	assert.Nil(t, a.state(t).Applied)
}

// The machine reads a document back through a 1 MiB bound, so a ciphertext
// over it is refused before it is written (decision 20).
func TestStatePublishRefusesACiphertextAMachineCannotRead(t *testing.T) {
	a := newAuthorityRig(t)
	// A manager before 0.26.0 gets its document plain; one that reads it
	// compressed gets text within 1 MiB in less (#726).
	a.h.Deps.ManagerVersion = domain.MustParseVersion("0.25.0")
	_, err := ops.FleetPublish(context.Background(), a.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	body := "secrets:\n  db_password: " + strings.Repeat("x", (1<<20)-400) + "\n"
	_, err = a.statePublish(t, a.publishOpts(body))
	require.Error(t, err)
	assert.Contains(t, err.Error(), "over the 1048576 a machine reads")
}

// The validity is the authority's to choose, and the document carries it.
func TestStatePublishStampsTheValidityGiven(t *testing.T) {
	a := newAuthorityRig(t)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.ValidFor = time.Hour
	report, err := a.statePublish(t, opts)
	require.NoError(t, err)
	assert.Equal(t, a.h.Deps.Now().Add(time.Hour).UTC(), report.ExpiresAt.UTC())
	a.syncOK(t)
	assert.Equal(t, report.ExpiresAt, a.state(t).Applied.ExpiresAt)
}

// putFailing is a target that refuses to write one key.
type putFailing struct {
	ports.ObjectStore
	suffix string
}

func (p putFailing) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	if strings.HasSuffix(key, p.suffix) {
		return assert.AnError
	}
	return p.ObjectStore.PutObject(ctx, ref, key, data)
}

// A publish cut off before its signature leaves the previous document in force:
// the ciphertext is written first, and without its signature it is not a
// document (decision 26).
func TestAPublishCutOffBeforeItsSignatureLeavesThePreviousDocument(t *testing.T) {
	a := newAuthorityRig(t)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Serial = 10
	_, err := a.statePublish(t, opts)
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)

	objects := a.h.Deps.Objects
	a.h.Deps.Objects = putFailing{ObjectStore: objects, suffix: ".minisig"}
	opts.Serial, opts.Document = 11, []byte("parameters:\n  log_level: warn\n")
	_, err = a.statePublish(t, opts)
	require.Error(t, err)
	a.h.Deps.Objects = objects

	assert.Equal(t, domain.SyncCurrent, a.syncOK(t).Result)
	assert.Equal(t, "debug", installation(t, a.h).Parameters["log_level"],
		"a document whose signature was never written was applied")
}

// A pair the authority's key did not sign is not the authority's: a bucket
// writer planting one at a high serial neither blocks the next publish nor
// counts toward the three kept, and the publish removes it.
func TestAPlantedPairNeitherBlocksNorSurvivesAPublish(t *testing.T) {
	a := newAuthorityRig(t)
	other := signer.New(filepath.Join(t.TempDir(), "other.key"), "other")
	_, err := other.EnsureKey(context.Background())
	require.NoError(t, err)
	for _, serial := range []int64{9_000, 9_001, 9_002} {
		a.put(t, serial, []byte("planted"), other, domain.DesiredStateComment(a.inst.Product, a.inst.ID, serial))
	}

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Serial = 100
	report, err := a.statePublish(t, opts)
	require.NoError(t, err, "planted pairs blocked a publish")
	assert.ElementsMatch(t, []int64{9_000, 9_001, 9_002}, report.Pruned)

	_, err = os.Stat(filepath.Join(a.offsite, filepath.FromSlash(report.Document)))
	require.NoError(t, err, "the publish removed the document it had just written")
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	assert.Equal(t, "debug", installation(t, a.h).Parameters["log_level"])
}

// A validity under a minute is refused: the envelope's times are whole
// seconds, and a document that expires as it is issued is no document.
func TestStatePublishRefusesAValidityUnderAMinute(t *testing.T) {
	a := newAuthorityRig(t)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.ValidFor = 500 * time.Millisecond
	_, err := a.statePublish(t, opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--valid-for must be at least 1m")
}

// getMissing is a target whose reads of one key find nothing, as a store whose
// reads lag its writes does.
type getMissing struct {
	ports.ObjectStore
	suffix string
}

func (g getMissing) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if strings.HasSuffix(key, g.suffix) {
		return nil, fs.ErrNotExist
	}
	return g.ObjectStore.GetObject(ctx, ref, key)
}

// The pair just written is never pruned, even when the prune cannot read it
// back to see the authority signed it.
func TestAPruneKeepsThePairJustWrittenWhenItCannotReadItBack(t *testing.T) {
	a := newAuthorityRig(t)
	a.h.Deps.Objects = getMissing{ObjectStore: a.h.Deps.Objects, suffix: "/100.age.minisig"}
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Serial = 100
	report, err := a.statePublish(t, opts)
	require.NoError(t, err)
	assert.NotContains(t, report.Pruned, int64(100))
	_, err = os.Stat(filepath.Join(a.offsite, filepath.FromSlash(report.Signature)))
	assert.NoError(t, err, "the prune removed the pair it had just written")
}

// A planted pair too large to read is not the authority's either: it neither
// stops a publish nor survives the prune.
func TestAnOversizedPlantedPairNeitherBlocksNorSurvives(t *testing.T) {
	a := newAuthorityRig(t)
	a.put(t, 9_000, bytes.Repeat([]byte("x"), ports.MaxObjectBytes+1), a.authority,
		domain.DesiredStateComment(a.inst.Product, a.inst.ID, 9_000))

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Serial = 100
	report, err := a.statePublish(t, opts)
	require.NoError(t, err, "an oversized pair stopped a publish")
	assert.Equal(t, []int64{9_000}, report.Pruned)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result)
}

// A second machine that can write to the target posts a signed row for an
// installation the roster does not list (RFC 0057 §6). `state publish` refuses
// to address it until the roster names that id with that key, and then the
// machine applies what it is sent.
func TestARowTheRosterDoesNotListIsRefusedUntilItDoes(t *testing.T) {
	ctx := context.Background()
	a := newAuthorityRig(t)

	other := newSyncRig(t)
	other.h.Secrets.SetMachineRecipient(other.recipient)
	inst := installation(t, other.h)
	inst.ID = "inst_01NOTINTHEROSTER0000000000"
	inst.Backup.Targets = []domain.BackupTargetConfig{{URL: a.target}}
	inst.Sync = domain.SyncConfig{Target: a.target, Authority: domain.AuthorityKeys{a.key}, Enabled: true}
	require.NoError(t, other.h.Deps.State.SaveInstallation(ctx, inst))
	_, err := ops.FleetPublish(ctx, other.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	inst = installation(t, other.h)

	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.InstallationID = inst.ID
	_, err = a.statePublish(t, opts)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "does not list")
	_, statErr := os.Stat(filepath.Join(a.offsite, "state", inst.Product, inst.ID))
	assert.True(t, os.IsNotExist(statErr), "a refused publish wrote a document for the unlisted installation")

	opts.Roster.Installations = append(opts.Roster.Installations, domain.FleetRosterEntry{
		Product: inst.Product, ID: inst.ID, PublicKey: inst.Signing.PublicKey,
	})
	_, err = a.statePublish(t, opts)
	require.NoError(t, err)
	report, err := ops.SyncNow(ctx, other.h.Deps, ops.SyncOptions{})
	require.NoError(t, err)
	assert.Equal(t, domain.SyncOK, report.Result, report.Summary())
	assert.Equal(t, "debug", installation(t, other.h).Parameters["log_level"])
}

// A row below schema 7 is a manager that refuses a document carrying the sync
// or fleet section whole, so the authority does not send it one (RFC 0070
// decision 13). A document without them still goes.
func TestTheIntervalsAreNotSentToAManagerThatCannotReadThem(t *testing.T) {
	ctx := context.Background()
	a := newAuthorityRig(t)
	key, err := domain.FleetKey(a.inst.Product, a.inst.ID)
	require.NoError(t, err)
	path := filepath.Join(a.offsite, filepath.FromSlash(key))
	body, err := os.ReadFile(path)
	require.NoError(t, err)
	var row map[string]any
	require.NoError(t, json.Unmarshal(body, &row))
	row["schema"] = 6
	body, err = json.Marshal(row)
	require.NoError(t, err)
	sig, err := a.h.Deps.Signer.Sign(ctx, body, "morzer fleet "+a.inst.Product+" "+a.inst.ID)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, body, 0o644))
	require.NoError(t, os.WriteFile(path+".minisig", sig.Encoded, 0o644))

	_, err = a.statePublish(t, a.publishOpts("sync:\n  interval: 2m\n"))
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "schema 6")
	_, err = a.statePublish(t, a.publishOpts("parameters:\n  log_level: debug\n"))
	require.NoError(t, err)
}

// A private key given where a recipient belongs is refused as a usage error,
// and the error quotes none of it.
func TestStatePublishQuotesNoPartOfAPrivateKeyGivenAsARecipient(t *testing.T) {
	a := newAuthorityRig(t)
	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Recipients = []string{identity.String()}

	_, err = a.statePublish(t, opts)
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	key := identity.String()
	text := err.Error() + " " + domain.AsError(err).Hint
	for _, part := range []string{key[:12], key[len(key)-6:]} {
		assert.NotContains(t, text, part)
	}
	assert.Contains(t, text, "private key")
}

// The same for `config set sync.recipient`: a private key pasted as the
// authority's recipient is refused as a usage error that quotes none of it.
func TestSyncRecipientQuotesNoPartOfAPrivateKey(t *testing.T) {
	a := newAuthorityRig(t)
	identity, err := age.GenerateX25519Identity()
	require.NoError(t, err)
	key := identity.String()

	err = setSettings(t, a.h, map[string]string{"sync.recipient": key})
	require.Error(t, err)
	assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
	text := err.Error() + " " + domain.AsError(err).Hint
	for _, part := range []string{key[:12], key[len(key)-6:]} {
		assert.NotContains(t, text, part)
	}
	assert.Contains(t, text, "private key")
}
