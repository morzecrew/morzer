package suite

import (
	"context"
	"io/fs"
	"os"
	osexec "os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	infraexec "github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/infra/tools"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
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

// A hybrid machine key goes on the fleet row whole, in schema 8, and is read
// back whole (RFC 0077 decisions 19 and 23, §6).
func TestAHybridMachineKeyIsPublishedAndListedWhole(t *testing.T) {
	h := fleetHarness(t)
	inst, offsite := h.withFleetTarget(t)
	pq := hybridKey(t)
	h.Secrets.SetMachineRecipient(pq)

	_, err := ops.FleetPublish(context.Background(), h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)

	row, _ := publishedRow(t, offsite, inst)
	assert.Equal(t, domain.FleetSchemaVersion, row.Schema)
	assert.Equal(t, pq, row.AgeRecipient, "the row carries %d of the key's %d characters",
		len(row.AgeRecipient), len(pq))

	list, err := ops.FleetList(context.Background(), h.Deps, ops.FleetListOptions{
		TargetOptions: ops.TargetOptions{URL: "file://" + offsite}, StaleAfter: -1,
	})
	require.NoError(t, err)
	require.Len(t, list.Rows, 1)
	require.NotNil(t, list.Rows[0].Row, list.Rows[0].Problem)
	assert.Equal(t, pq, list.Rows[0].Row.AgeRecipient, "the listing read %d of the key's %d characters",
		len(list.Rows[0].Row.AgeRecipient), len(pq))
}

// hybridMachine replaces the machine's identity with a hybrid one and
// publishes its row, which carries the key whole.
func hybridMachine(t *testing.T, a *authorityRig) string {
	t.Helper()
	identity, pq, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	path := a.h.Paths.AgeIdentityFile()
	require.NoError(t, os.Chmod(path, 0o600))
	require.NoError(t, os.WriteFile(path, []byte(identity+"\n"), 0o600))
	a.h.Secrets.SetMachineRecipient(pq)
	_, err = ops.FleetPublish(context.Background(), a.h.Deps, ops.FleetPublishOptions{})
	require.NoError(t, err)
	return pq
}

// A hybrid key keeps the row at schema 8 for an authority that reads 7, which
// refuses the row by its version rather than cutting the key, and the machine
// says why, as it does for any field that needs a newer schema (#551).
func TestAHybridKeyKeepsTheRowAtTheSchemaThatReadsItWhole(t *testing.T) {
	ctx := context.Background()
	a := olderAuthority(t, 7)
	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.NoError(t, err)
	require.Equal(t, domain.SyncOK, a.syncOK(t).Result)
	require.Equal(t, 7, a.fleetRowStatus(t).Row.Schema, "an X25519 machine's row is not in the authority's schema")

	pq := hybridMachine(t, a)
	status := a.fleetRowStatus(t)
	assert.Contains(t, status.Problem, "written by a newer manager (schema 8, this manager reads 7)")
	if status.Row != nil {
		assert.Empty(t, status.Row.AgeRecipient, "a row refused by version still gave up its recipient")
	}

	sync, err := ops.SyncStatus(ctx, a.h.Deps)
	require.NoError(t, err)
	assert.Equal(t, &domain.FleetRowSchema{Authority: 7, Written: 8, Needs: []domain.FleetSchemaNeed{
		{Field: "age_recipient", Schema: 8},
	}}, sync.FleetRow)
	check := a.doctorCheck(t)
	assert.Equal(t, "warn", check.Status)
	assert.Contains(t, check.Message, "schema 8 is needed for age_recipient")
	assert.NotContains(t, check.Message, pq[:40])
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
// blamed on the manager's age: its secret store could not say, or a 0.24
// manager left a hybrid key off (decision 19).
func TestARowWithoutARecipientFromACurrentManagerSaysWhy(t *testing.T) {
	a := newAuthorityRig(t)
	a.rewriteRow(t, func(row map[string]any) { delete(row, "age_recipient") })

	_, err := a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.Error(t, err)
	refusal := domain.AsError(err)
	assert.Contains(t, refusal.Message, "carries no age recipient")
	assert.NotContains(t, refusal.Hint, "older than desired state",
		"a row from a manager that reads desired state is blamed on its age")
	assert.Contains(t, refusal.Hint, "morzer doctor")

	// A row of schema 1, written before desired state, still is.
	a.rewriteRow(t, func(row map[string]any) { row["schema"] = 1 })
	_, err = a.publishSerial(t, 100, "parameters:\n  log_level: debug\n")
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "older than desired state")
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

// placeHybridIdentity puts a hybrid identity where the machine's goes, as an
// operator would by hand, for what init and import do with one they keep.
func placeHybridIdentity(t *testing.T, path string) string {
	t.Helper()
	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(identity+"\n"), 0o400))
	return public
}

// initHybridOrigin creates a hybrid installation as an operator does, with
// `init --suite hybrid` and a hybrid recovery recipient (RFC 0077 §5.4).
func initHybridOrigin(t *testing.T, ctx context.Context, recoveryPub string) *machine {
	t.Helper()
	origin := newMachine(t, t.TempDir())
	_, err := ops.Init(ctx, origin.Deps, hybridInit(t, recoveryPub))
	require.NoError(t, err, "init --suite hybrid with a hybrid recovery key")
	return origin
}

func hybridInit(t *testing.T, recoveryPub string) ops.InitOptions {
	return ops.InitOptions{
		Product:           "demo",
		ReleasePath:       testBundlePath(t),
		Profiles:          []string{"embedded"},
		Domains:           []string{"demo.example"},
		RecoveryRecipient: recoveryPub,
		GenerateSecrets:   true,
		Suite:             agecrypt.SuiteHybrid,
	}
}

// requireHybridMachine is a machine whose own key is hybrid, whose secret
// state is encrypted to one hybrid set holding that key and the recovery key,
// and whose secrets open through it.
func requireHybridMachine(t *testing.T, ctx context.Context, m *machine, recoveryPub string) {
	t.Helper()
	machineKey, err := m.Secrets.IdentityPublicKey(ctx)
	require.NoError(t, err)
	_, suite, err := agecrypt.ParseRecipient(machineKey)
	require.NoError(t, err)
	assert.Equal(t, agecrypt.SuiteHybrid, suite, "the machine key")

	recipients, err := m.Deps.Secrets.Recipients(ctx)
	require.NoError(t, err)
	keys := make([]string, 0, len(recipients))
	for _, r := range recipients {
		keys = append(keys, r.PublicKey)
	}
	assert.ElementsMatch(t, []string{machineKey, recoveryPub}, keys)
	set, err := agecrypt.ValidateSet(keys)
	require.NoError(t, err)
	assert.Equal(t, agecrypt.SuiteHybrid, set)

	values, err := m.Deps.Secrets.Load(ctx)
	require.NoError(t, err)
	value, ok := values.Get("db_password")
	require.True(t, ok, "the secret did not survive")
	assert.Equal(t, "a-value", value.Reveal())
}

// init --suite hybrid mints a hybrid machine key, and the first write of the
// secret state is already one hybrid set (RFC 0077 §5.4).
func TestInitWithSuiteHybridStartsOnHybridKeys(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	_, recoveryPub := hybridIdentityFile(t)
	m := initHybridOrigin(t, ctx, recoveryPub)
	require.NoError(t, m.Deps.Secrets.Set(ctx, "db_password", domain.NewSecret("a-value")))
	requireHybridMachine(t, ctx, m, recoveryPub)
}

func exportOf(t *testing.T, ctx context.Context, m *machine) (string, domain.InstallationExport) {
	t.Helper()
	require.NoError(t, m.Deps.Secrets.Set(ctx, "db_password", domain.NewSecret("a-value")))
	path := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err := ops.Export(ctx, m.Deps, ops.ExportOptions{Path: path})
	require.NoError(t, err)
	export, err := ops.LoadExport(path)
	require.NoError(t, err)
	return path, export
}

// requireNothingCreated is an import refused before its first step: no
// directory, no identity, no record, no journal entry.
func requireNothingCreated(t *testing.T, m *machine) {
	t.Helper()
	for _, path := range []string{
		m.Paths.InstallationFile(), m.Paths.AgeIdentityFile(), m.Paths.SecretsFile(), m.Paths.JournalFile(),
	} {
		assert.NoFileExists(t, path, "a refused import left this behind")
	}
}

// A hybrid export imports onto a machine whose key is minted hybrid, so the set
// adopted is one suite (RFC 0077 decision 17).
func TestImportOfAHybridExportMintsAHybridMachineKey(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := hybridIdentityFile(t)
	origin := initHybridOrigin(t, ctx, recoveryPub)
	exportPath, export := exportOf(t, ctx, origin)

	rebuilt := newMachine(t, t.TempDir())
	_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
	})
	require.NoError(t, err, "import of a hybrid export")
	requireHybridMachine(t, ctx, rebuilt, recoveryPub)
}

// failedProbe is the real store on a host whose sops failed the probe.
type failedProbe struct{ ports.RecoverableSecretStore }

func (failedProbe) ProbeHybrid(context.Context) ports.SOPSProbe {
	return ports.SOPSProbe{Problem: "sops did not decrypt through a hybrid identity: boom"}
}

// A hybrid init or import on a host whose sops fails the probe is refused
// before anything is created, naming the step and the floor (RFC 0077 §5.4,
// decision 21). An X25519 import does not ask.
func TestAFailedProbeRefusesAHybridKeyBeforeAnythingIsCreated(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := hybridIdentityFile(t)
	refused := func(t *testing.T, err error, m *machine) {
		t.Helper()
		require.Error(t, err)
		assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err), "refused as %v", err)
		assert.Contains(t, domain.AsError(err).Message, "boom")
		assert.Contains(t, domain.AsError(err).Hint, "3.13.3")
		requireNothingCreated(t, m)
	}

	t.Run("init --suite hybrid", func(t *testing.T) {
		m := newMachine(t, t.TempDir())
		m.Deps.Secrets = failedProbe{m.Secrets}
		_, err := ops.Init(ctx, m.Deps, hybridInit(t, recoveryPub))
		refused(t, err, m)
	})

	t.Run("import of a hybrid export", func(t *testing.T) {
		exportPath, export := exportOf(t, ctx, initHybridOrigin(t, ctx, recoveryPub))
		rebuilt := newMachine(t, t.TempDir())
		rebuilt.Deps.Secrets = failedProbe{rebuilt.Secrets}
		_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
			SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
		})
		refused(t, err, rebuilt)
	})

	t.Run("init keeping a hybrid identity, without --suite", func(t *testing.T) {
		m := newMachine(t, t.TempDir())
		placeHybridIdentity(t, m.Paths.AgeIdentityFile())
		m.Deps.Secrets = failedProbe{m.Secrets}
		opts := hybridInit(t, recoveryPub)
		opts.Suite = ""
		_, err := ops.Init(ctx, m.Deps, opts)
		require.Error(t, err)
		assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err), "refused as %v", err)
		assert.NoFileExists(t, m.Paths.InstallationFile())
		assert.NoFileExists(t, m.Paths.JournalFile())
	})

	t.Run("an X25519 import goes on", func(t *testing.T) {
		classicalPath, classicalPub := generateRecoveryKey(t)
		exportPath, export := exportOf(t, ctx, initOriginMachine(t, ctx, classicalPub))
		rebuilt := newMachine(t, t.TempDir())
		rebuilt.Deps.Secrets = failedProbe{rebuilt.Secrets}
		_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
			SourcePath: exportPath, Export: export, IdentityFile: classicalPath,
		})
		require.NoError(t, err)
	})
}

// sopsEncryptTo encrypts a small document to keys with the sops binary itself,
// which takes a list of mixed suites without complaint.
func sopsEncryptTo(t *testing.T, keys ...string) string {
	t.Helper()
	cmd := osexec.Command("sops", "--encrypt", "--age", strings.Join(keys, ","),
		"--input-type", "json", "--output-type", "yaml", "--encrypted-regex", "^(values)$", "/dev/stdin")
	cmd.Stdin = strings.NewReader(`{"values":{"db_password":"a-value"}}`)
	out, err := cmd.Output()
	require.NoError(t, err)
	return string(out)
}

// An export whose recipient list or whose SOPS header mixes suites is refused
// before anything is created, judged on both lists together (log, E13). Before
// RFC 0077 P1 the mixture surfaced at adopt-secret-state, after the new
// machine's key existed.
func TestImportRefusesAMixedExportBeforeCreatingAnything(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)
	exportPath, export := exportOf(t, ctx, origin)
	pq := hybridKey(t)

	for name, mix := range map[string]func(e *domain.InstallationExport){
		"the header": func(e *domain.InstallationExport) {
			keys := []string{pq}
			for _, r := range e.Secrets.Recipients {
				keys = append(keys, r.PublicKey)
			}
			e.Secrets.State = sopsEncryptTo(t, keys...)
		},
		"the recipient list": func(e *domain.InstallationExport) {
			e.Secrets.Recipients = append(e.Secrets.Recipients,
				domain.ExportedRecipient{PublicKey: pq, Kind: domain.RecipientKindOperator})
		},
	} {
		t.Run(name, func(t *testing.T) {
			mixed := export
			mixed.Secrets.Recipients = append([]domain.ExportedRecipient(nil), export.Secrets.Recipients...)
			mix(&mixed)
			rebuilt := newMachine(t, t.TempDir())
			_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
				SourcePath: exportPath, Export: mixed, IdentityFile: recoveryPath,
			})
			require.ErrorIs(t, err, agecrypt.ErrMixedSuites)
			requireNothingCreated(t, rebuilt)
		})
	}
}

// --force over a machine whose identity is hybrid, with a classical export, is
// refused: create-identity keeps the identity it finds, and the set adoption
// writes would mix suites. The identity is left as it was.
func TestImportRefusesAClassicalExportOverAHybridIdentity(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)
	exportPath, export := exportOf(t, ctx, origin)

	rebuilt := newMachine(t, t.TempDir())
	placeHybridIdentity(t, rebuilt.Paths.AgeIdentityFile())
	before, err := os.ReadFile(rebuilt.Paths.AgeIdentityFile())
	require.NoError(t, err)

	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath, Options: ops.Options{Force: true},
	})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Message, "identity is "+string(agecrypt.SuiteHybrid))
	after, err := os.ReadFile(rebuilt.Paths.AgeIdentityFile())
	require.NoError(t, err)
	assert.Equal(t, string(before), string(after), "the hybrid identity was replaced")
	assert.NoFileExists(t, rebuilt.Paths.InstallationFile())
	assert.NoFileExists(t, rebuilt.Paths.JournalFile())
}

// init refuses, before anything is created, a recovery recipient of another
// suite than the machine key it keeps: the one --suite names, X25519 without
// it, or the suite of an identity already at the path (log, E4 of P1 and P2).
// A recovery key's suite never chooses the machine key's.
func TestInitRefusesARecoveryRecipientOfTheOtherSuite(t *testing.T) {
	ctx := context.Background()
	_, classicalRecovery := generateRecoveryKey(t)

	for name, tc := range map[string]struct {
		hybridIdentity bool
		suite          agecrypt.Suite
		recovery       string
		hint           string
	}{
		"a hybrid recovery key for the X25519 key init mints": {false, "", hybridKey(t), "--suite hybrid"},
		"an X25519 recovery key over a hybrid identity":       {true, "", classicalRecovery, "move the identity"},
		"an X25519 recovery key for the key --suite hybrid mints": {
			false, agecrypt.SuiteHybrid, classicalRecovery, "generate-recovery-key --suite hybrid",
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t, t.TempDir())
			if tc.hybridIdentity {
				placeHybridIdentity(t, m.Paths.AgeIdentityFile())
			}
			_, err := ops.Init(ctx, m.Deps, ops.InitOptions{
				Product:           "demo",
				ReleasePath:       testBundlePath(t),
				Profiles:          []string{"embedded"},
				Domains:           []string{"demo.example"},
				RecoveryRecipient: tc.recovery,
				Suite:             tc.suite,
			})
			require.Error(t, err)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "refused as %v", err)
			msg := domain.AsError(err).Message
			assert.Contains(t, msg, string(agecrypt.SuiteX25519))
			assert.Contains(t, msg, string(agecrypt.SuiteHybrid))
			assert.Contains(t, domain.AsError(err).Hint, tc.hint)
			assert.NoFileExists(t, m.Paths.InstallationFile())
			assert.NoFileExists(t, m.Paths.SecretsFile())
			assert.NoFileExists(t, m.Paths.JournalFile())
			if !tc.hybridIdentity {
				assert.NoFileExists(t, m.Paths.AgeIdentityFile())
			}
		})
	}
}

// --suite names the machine key's suite, so an identity of the other suite
// already at the path is refused rather than kept under a flag that said
// otherwise, and left as it was (log, E4).
func TestInitSuiteRefusesAnIdentityOfTheOtherSuite(t *testing.T) {
	ctx := context.Background()
	for name, tc := range map[string]struct {
		place func(t *testing.T, path string)
		suite agecrypt.Suite
	}{
		"--suite hybrid over an X25519 identity": {func(t *testing.T, path string) {
			_, err := sopsage.GenerateIdentity(path)
			require.NoError(t, err)
		}, agecrypt.SuiteHybrid},
		"--suite x25519 over a hybrid identity": {func(t *testing.T, path string) {
			placeHybridIdentity(t, path)
		}, agecrypt.SuiteX25519},
	} {
		t.Run(name, func(t *testing.T) {
			m := newMachine(t, t.TempDir())
			tc.place(t, m.Paths.AgeIdentityFile())
			before, err := os.ReadFile(m.Paths.AgeIdentityFile())
			require.NoError(t, err)
			_, err = ops.Init(ctx, m.Deps, ops.InitOptions{
				Product: "demo", ReleasePath: testBundlePath(t), Profiles: []string{"embedded"},
				Domains: []string{"demo.example"}, NoRecoveryKey: true, Suite: tc.suite,
			})
			require.Error(t, err)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "refused as %v", err)
			assert.Contains(t, domain.AsError(err).Message, "--suite "+ops.SuiteFlag(tc.suite))
			after, err := os.ReadFile(m.Paths.AgeIdentityFile())
			require.NoError(t, err)
			assert.Equal(t, string(before), string(after), "the identity was replaced")
			assert.NoFileExists(t, m.Paths.InstallationFile())
			assert.NoFileExists(t, m.Paths.JournalFile())
		})
	}
}

// An identity of the other suite made while init or import waited for the lock
// is refused under it, before anything is created, as it is before the lock
// (RFC 0077 decision 17): kept, it would leave the installation in a suite the
// operator did not ask for, or adoption writing a mixed set.
func TestASuiteIsCheckedAgainUnderTheLock(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	classicalIdentityAt := func(m *machine) *lockerThatRaces {
		return &lockerThatRaces{Locker: fakes.NewLocker(), at: func() {
			_, err := sopsage.GenerateIdentity(m.Paths.AgeIdentityFile())
			require.NoError(t, err)
		}}
	}

	t.Run("init --suite hybrid", func(t *testing.T) {
		m := newMachine(t, t.TempDir())
		m.Deps.Locker = classicalIdentityAt(m)
		opts := hybridInit(t, "")
		opts.RecoveryRecipient, opts.NoRecoveryKey = "", true
		_, err := ops.Init(ctx, m.Deps, opts)
		require.Error(t, err, "init kept an X25519 identity under --suite hybrid")
		assert.Contains(t, domain.AsError(err).Message, "--suite hybrid")
		assert.NoFileExists(t, m.Paths.InstallationFile())
	})

	t.Run("import of a hybrid export", func(t *testing.T) {
		recoveryPath, recoveryPub := hybridIdentityFile(t)
		exportPath, export := exportOf(t, ctx, initHybridOrigin(t, ctx, recoveryPub))
		rebuilt := newMachine(t, t.TempDir())
		rebuilt.Deps.Locker = classicalIdentityAt(rebuilt)
		_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
			SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
		})
		require.Error(t, err, "import adopted a hybrid set beside an X25519 identity")
		assert.Contains(t, domain.AsError(err).Message, "identity is "+string(agecrypt.SuiteX25519))
		assert.NoFileExists(t, rebuilt.Paths.InstallationFile())
		assert.NoFileExists(t, rebuilt.Paths.SecretsFile())
	})
}

// An identity import cannot read is refused before anything is created: import
// keeps the identity it finds, create-identity would pass over it, and
// adoption would fail on it after the record and the ciphertext were written.
func TestImportRefusesAnIdentityItCannotRead(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	exportPath, export := exportOf(t, ctx, initOriginMachine(t, ctx, recoveryPub))

	rebuilt := newMachine(t, t.TempDir())
	require.NoError(t, os.MkdirAll(filepath.Dir(rebuilt.Paths.AgeIdentityFile()), 0o700))
	require.NoError(t, os.WriteFile(rebuilt.Paths.AgeIdentityFile(), []byte("not an identity\n"), 0o400))
	_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
	})
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "aside to import onto a new one")
	assert.NoFileExists(t, rebuilt.Paths.InstallationFile())
	assert.NoFileExists(t, rebuilt.Paths.SecretsFile())
	assert.NoFileExists(t, rebuilt.Paths.JournalFile())
}

// olderSops is the harness's tools with sops at 3.12.0, which reads hybrid
// keys and is below the floor CI tests (decision 6).
type olderSops struct{ toolsHere }

func (r olderSops) Run(ctx context.Context, cmd infraexec.Command) (infraexec.Result, error) {
	if cmd.Argv[0] == "/usr/bin/sops" {
		return infraexec.Result{Stdout: "sops 3.12.0 (latest)\n"}, nil
	}
	return r.toolsHere.Run(ctx, cmd)
}

// sops below the floor is a warning, never a refusal: X25519 state works on
// any sops, and init goes on.
func TestASopsBelowTheFloorWarnsAndInitGoesOn(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.Deps.Tools = tools.NewRegistry(olderSops{toolsHere{infraexec.New()}})

	report, err := ops.Doctor(ctx, h.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "tools.sops")
	assert.Equal(t, string(events.CheckWarn), check.Status, check.Message)
	assert.Contains(t, check.Message, "3.12.0")
	assert.Contains(t, check.Remedy, "3.13.3")

	h.Events.Reset()
	// Past its preflight and into its steps. The fake store writes no
	// identity file, so create-identity's verify ends the run there.
	_, err = ops.Init(ctx, h.Deps, ops.InitOptions{Product: "demo", NoRecoveryKey: true, ReleasePath: testBundlePath(t)})
	require.NotErrorIs(t, err, domain.ErrPreflight, "init refused a sops below the floor")
	var warned bool
	for _, e := range h.Events.OfKind(events.KindCheck) {
		warned = warned || (e.Check.ID == "tools.sops" && e.Check.Status == events.CheckWarn)
	}
	assert.True(t, warned, "init's preflight did not say sops is below the floor")
}

// probingStore is the fake store with sops' probe answered as a test says.
type probingStore struct {
	*fakes.SecretStore
	probe ports.SOPSProbe
	runs  *int
}

func (s probingStore) ProbeHybrid(context.Context) ports.SOPSProbe {
	*s.runs++
	return s.probe
}

// doctor runs the probe once on either path, and a failed probe is a warning
// naming the step, never a failure.
func TestDoctorProbesSopsWithAHybridKeyOnce(t *testing.T) {
	for name, installed := range map[string]bool{"no installation": false, "an installation": true} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			if installed {
				h.install()
			}
			runs := 0
			h.Deps.Secrets = probingStore{h.Secrets, ports.SOPSProbe{Problem: "sops did not decrypt through a hybrid identity: boom"}, &runs}

			report, err := ops.Doctor(context.Background(), h.Deps)
			require.NoError(t, err)
			check := findCheck(t, report, "secrets.sops-hybrid")
			assert.Equal(t, string(events.CheckWarn), check.Status)
			assert.Contains(t, check.Message, "did not decrypt")
			assert.NotEmpty(t, check.Remedy)
			assert.Equal(t, 1, runs, "the probe ran %d times in one doctor run", runs)

			h.Deps.Secrets = probingStore{h.Secrets, ports.SOPSProbe{Verified: true}, &runs}
			report, err = ops.Doctor(context.Background(), h.Deps)
			require.NoError(t, err)
			assert.Equal(t, string(events.CheckOK), findCheck(t, report, "secrets.sops-hybrid").Status)
		})
	}
}

// The real probe against the real sops, named for contract-strict.
func TestSecretStoreContract_DoctorProbesSopsWithAHybridKey(t *testing.T) {
	requireSOPS(t)
	m := newMachine(t, t.TempDir())
	report, err := ops.Doctor(context.Background(), m.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "secrets.sops-hybrid")
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	assert.Contains(t, check.Message, "sops 3.")
}

// doctor reads a hybrid machine identity, and shows its key abbreviated.
func TestSecretStoreContract_DoctorReadsAHybridMachineIdentity(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	_, recoveryPub := hybridIdentityFile(t)
	origin := initHybridOrigin(t, ctx, recoveryPub)
	machine, err := origin.Secrets.IdentityPublicKey(ctx)
	require.NoError(t, err)

	report, err := ops.Doctor(ctx, origin.Deps)
	require.NoError(t, err)
	identity := findCheck(t, report, "secrets.identity")
	assert.Equal(t, string(events.CheckOK), identity.Status, identity.Message)
	assert.Equal(t, domain.DisplayKey(machine), identity.Message)
	decryptable := findCheck(t, report, "secrets.decryptable")
	assert.Equal(t, string(events.CheckOK), decryptable.Status, decryptable.Message)
}

// A hybrid installation's backups are encrypted to its hybrid keys, and the
// export inside one opens through the hybrid recovery identity and imports onto
// a hybrid machine key (RFC 0077 decision 17).
func TestABackupOfAHybridInstallationImportsOntoAHybridKey(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := hybridIdentityFile(t)
	origin := initHybridOrigin(t, ctx, recoveryPub)
	require.NoError(t, origin.Deps.Secrets.Set(ctx, "db_password", domain.NewSecret("a-value")))

	origin.wireBackupEngine(ctx)
	ref, err := origin.Deps.Backup.Create(ctx, ports.Scope{Components: ports.AllComponents, Reason: "manual"}, nil)
	require.NoError(t, err, "a hybrid installation's backup")
	rescued := t.TempDir()
	copyTree(t, ref.Path, filepath.Join(rescued, ref.ID))

	rebuilt := newMachine(t, t.TempDir())
	stageBackups(t, rebuilt, rescued)
	found, err := ops.ExportFromBackup(rebuilt.Paths, ops.ExportFromBackupOptions{IdentityFile: recoveryPath})
	require.NoError(t, err, "the hybrid recovery identity did not open the backup's export")

	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: "backup " + ref.ID, Export: found.Export, IdentityFile: recoveryPath,
	})
	require.NoError(t, err, "import of a hybrid installation's backup")
	requireHybridMachine(t, ctx, rebuilt, recoveryPub)
}

// An age identity typed where a recipient belongs is refused at every way in
// without its bech32 body in the message, the hint or the chain (T29). Each
// suite's key line, and two near misses a prefix test does not see: the key
// file pasted whole, whose first line is age-keygen's comment, and the key in
// the quotes a JSON or YAML file wraps it in.
func TestNoRecipientRefusalRepeatsAnIdentity(t *testing.T) {
	ctx := context.Background()
	type typed struct{ name, text, body string }
	var inputs []typed
	for _, s := range []agecrypt.Suite{agecrypt.SuiteX25519, agecrypt.SuiteHybrid} {
		identity, public, err := agecrypt.GenerateIdentity(s)
		require.NoError(t, err)
		body := identityBody(identity)
		inputs = append(inputs,
			typed{string(s) + " key", identity, body},
			typed{string(s) + " key file", "# created: 2026-12-07T00:00:00Z\n# public key: " + public + "\n" + identity + "\n", body},
			typed{string(s) + " quoted key", `"` + identity + `"`, body},
		)
	}

	machine := newMachine(t, t.TempDir())
	h := newHarness(t)
	h.install()
	authority := newAuthorityRig(t)
	for way, try := range map[string]func(string) error{
		"ParseRecipient": func(k string) error {
			_, _, err := agecrypt.ParseRecipient(k)
			return err
		},
		"secret recipients add": func(k string) error {
			return machine.Deps.Secrets.AddRecipient(ctx, ports.Recipient{PublicKey: k, Kind: ports.RecipientRecovery})
		},
		"init --recovery-recipient": func(k string) error {
			_, err := ops.Init(ctx, machine.Deps, ops.InitOptions{
				Product: "demo", ReleasePath: testBundlePath(t), Profiles: []string{"embedded"},
				Domains: []string{"demo.example"}, RecoveryRecipient: k,
			})
			return err
		},
		"state publish --recipient": func(k string) error {
			opts := authority.publishOpts("parameters:\n  log_level: debug\n")
			opts.Serial, opts.Recipients = 100, []string{k}
			_, err := authority.statePublish(t, opts)
			return err
		},
		"config set sync.recipient": func(k string) error {
			return setSettings(t, h, map[string]string{"sync.recipient": k})
		},
	} {
		for _, in := range inputs {
			t.Run(way+"/"+in.name, func(t *testing.T) {
				err := try(in.text)
				require.Error(t, err, "an identity was taken as a recipient")
				refusal := domain.AsError(err)
				for _, text := range []string{err.Error(), refusal.Message, refusal.Hint} {
					assert.NotContains(t, text, in.body, "the refusal repeats the identity")
				}
				assert.Contains(t, refusal.Message, "private key", "the refusal does not say what it was given")
			})
		}
	}
	assert.NoFileExists(t, machine.Paths.InstallationFile())
}
