package suite

import (
	"context"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
)

// RFC 0077 P1, readers and refusals: a hybrid post-quantum age key is read
// wherever a key is read, and a set of recipients holding both suites is
// refused by every write. The tests that need sops itself are named for
// `just contract-strict`, which fails when one of them skips.

func hybridKey(t *testing.T) string {
	t.Helper()
	_, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	return public
}

// A hybrid machine key is left off the fleet row, never cut (decision 19). An
// authority reading the schema before this one bounds the field to 300 bytes,
// so the row would carry a key nobody can encrypt to; P3 makes a hybrid key
// need the schema whose readers take it whole.
func TestAHybridMachineKeyIsLeftOffTheRowNotCut(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	pq := hybridKey(t)
	h.Secrets.SetMachineRecipient(pq)

	_, err := ops.FleetPublish(context.Background(), h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	row, body := publishedRow(t, offsite, inst)
	assert.Empty(t, row.AgeRecipient, "the row carries %d characters of a hybrid machine key", len(row.AgeRecipient))
	assert.NotContains(t, string(body), pq[:40], "part of the hybrid machine key reached the row")
}

// hybridMachine replaces the machine's identity with a hybrid one and puts its
// key on the row, as a manager at RFC 0077 P3 publishes it. P1 writes no such
// row (decision 19), and reads one whole.
func hybridMachine(t *testing.T, a *authorityRig) string {
	t.Helper()
	identity, pq, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	path := a.h.Paths.AgeIdentityFile()
	require.NoError(t, os.Chmod(path, 0o600))
	require.NoError(t, os.WriteFile(path, []byte(identity+"\n"), 0o600))
	a.rewriteRow(t, func(row map[string]any) { row["age_recipient"] = pq })
	return pq
}

// objects counts what the target holds.
func objects(t *testing.T, root string) int {
	t.Helper()
	n := 0
	require.NoError(t, filepath.WalkDir(root, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			n++
		}
		return err
	}))
	return n
}

// A row carrying a hybrid recipient is read whole, and `state publish`
// encrypts to it: the machine's hybrid identity opens what the authority
// wrote. Extra recipients of the other suite are refused before anything is
// written (RFC 0077 §5.2).
func TestARowsHybridRecipientIsReadWholeAndEncryptedTo(t *testing.T) {
	a := newAuthorityRig(t)
	pq := hybridMachine(t, a)

	status := a.fleetRowStatus(t)
	require.Empty(t, status.Problem)
	require.NotNil(t, status.Row)
	assert.Equal(t, pq, status.Row.AgeRecipient, "the authority read %d of the key's %d characters",
		len(status.Row.AgeRecipient), len(pq))

	classical, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "operator"))
	require.NoError(t, err)
	before := objects(t, a.offsite)
	opts := a.publishOpts("parameters:\n  log_level: debug\n")
	opts.Recipients = []string{classical}
	_, err = a.statePublish(t, opts)
	require.ErrorIs(t, err, agecrypt.ErrMixedSuites)
	assert.Equal(t, before, objects(t, a.offsite), "a refused publish wrote to the target")

	report, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	assert.Equal(t, pq, report.Recipient)
	assert.Equal(t, domain.SyncOK, a.syncOK(t).Result, "the hybrid identity did not open the document")
	assert.Equal(t, "debug", installation(t, a.h).Parameters["log_level"])
}

// A reader at the schema before refuses that row by its version, and never
// reads a key out of it (#551's rule, which the hybrid key relies on).
func TestAReaderAtThePreviousSchemaRefusesTheRowWhole(t *testing.T) {
	a := newAuthorityRig(t)
	pq := hybridMachine(t, a)
	a.h.Deps.FleetSchema = domain.FleetSchemaVersion - 1

	status := a.fleetRowStatus(t)
	assert.Contains(t, status.Problem, "written by a newer manager")
	if status.Row != nil {
		assert.Empty(t, status.Row.AgeRecipient, "a row refused by version still gave up its recipient")
	}
	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.Error(t, err)
	assert.NotContains(t, err.Error(), pq[:40])
}

// hybridIdentityFile writes a hybrid identity where a test can decrypt with it.
func hybridIdentityFile(t *testing.T) (path, public string) {
	t.Helper()
	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	path = filepath.Join(t.TempDir(), "hybrid.key")
	require.NoError(t, os.WriteFile(path, []byte(identity+"\n"), 0o600))
	return path, public
}

// identityBody is the bech32 body of an identity's key line: the needle a leak
// check looks for, long enough never to match inside a digest by chance.
func identityBody(identity string) string {
	return identity[strings.LastIndex(identity, "1")+1:]
}

// A row with no recipient, from a manager that reads desired state, is not
// blamed on the manager's age: a hybrid machine key is left off the row until
// a release carries it whole (decision 19).
func TestARowWithoutARecipientFromACurrentManagerSaysWhy(t *testing.T) {
	a := newAuthorityRig(t)
	a.rewriteRow(t, func(row map[string]any) { delete(row, "age_recipient") })

	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.Error(t, err)
	refusal := domain.AsError(err)
	assert.Contains(t, refusal.Message, "carries no age recipient")
	assert.NotContains(t, refusal.Hint, "older than desired state",
		"a row from a manager that reads desired state is blamed on its age")
	assert.Contains(t, refusal.Hint, "hybrid")
}

// sync.recipient takes a hybrid key, and an identity typed there is refused
// without being repeated.
func TestSyncRecipientTakesAHybridKeyAndRepeatsNoIdentity(t *testing.T) {
	h := newHarness(t)
	h.install()
	_, pq := hybridIdentityFile(t)
	require.NoError(t, setSettings(t, h, map[string]string{"sync.recipient": pq}))
	assert.Equal(t, pq, installation(t, h).Sync.Recipient)

	for _, s := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
		identity, _, err := agecrypt.GenerateIdentity(s)
		require.NoError(t, err)
		err = setSettings(t, h, map[string]string{"sync.recipient": identity})
		require.Error(t, err, "an %s identity was taken as a recipient", s)
		refusal := domain.AsError(err)
		for _, text := range []string{err.Error(), refusal.Message, refusal.Hint} {
			assert.NotContains(t, text, identityBody(identity), "the refusal repeats the %s identity", s)
		}
	}
	assert.Equal(t, pq, installation(t, h).Sync.Recipient)
}

// A support bundle encrypts to hybrid recipients the vendor declares, and a
// declaration mixing suites is refused before anything is collected.
func TestASupportBundleEncryptsToHybridRecipients(t *testing.T) {
	h := newHarness(t)
	h.install()
	key, pq := hybridIdentityFile(t)
	_, other := hybridIdentityFile(t)
	declareRecipients(t, h, pq, other)

	report, err := ops.SupportBundle(context.Background(), h.Deps, ops.SupportOptions{Dir: t.TempDir()})
	require.NoError(t, err)
	require.True(t, report.Encrypted)
	plain := filepath.Join(t.TempDir(), "support.tar.zst")
	decryptTo(t, report.Path, key, plain)
	assert.Contains(t, archiveEntries(t, plain), "meta.json")
}

func TestASupportDeclarationMixingSuitesIsRefusedAndWritesNothing(t *testing.T) {
	h := newHarness(t)
	h.install()
	_, pq := hybridIdentityFile(t)
	_, classical := vendorIdentity(t)
	declareRecipients(t, h, classical, pq)

	dir := t.TempDir()
	_, err := ops.SupportBundle(context.Background(), h.Deps, ops.SupportOptions{Dir: dir})
	require.ErrorIs(t, err, agecrypt.ErrMixedSuites)
	written, err := os.ReadDir(dir)
	require.NoError(t, err)
	assert.Empty(t, written, "a refused declaration still wrote an archive")

	// The preview refuses it too: one that succeeded where the archive
	// fails cannot be trusted for the question it answers.
	_, err = ops.SupportBundle(context.Background(), h.Deps, ops.SupportOptions{Preview: true})
	require.ErrorIs(t, err, agecrypt.ErrMixedSuites, "the preview accepted a declaration the archive refuses")
}
