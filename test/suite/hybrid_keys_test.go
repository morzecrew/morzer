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
// operator would by hand before RFC 0077 P2 makes init mint one.
func placeHybridIdentity(t *testing.T, path string) string {
	t.Helper()
	identity, public, err := agecrypt.GenerateIdentity(agecrypt.SuiteHybrid)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
	require.NoError(t, os.WriteFile(path, []byte(identity+"\n"), 0o400))
	return public
}

// initHybridOrigin creates a hybrid installation: the identity placed by hand,
// and a hybrid recovery recipient, which init takes because it is the machine
// key's suite (log, E4).
func initHybridOrigin(t *testing.T, ctx context.Context, recoveryPub string) *machine {
	t.Helper()
	origin := newMachine(t, t.TempDir())
	placeHybridIdentity(t, origin.Paths.AgeIdentityFile())
	_, err := ops.Init(ctx, origin.Deps, ops.InitOptions{
		Product:           "demo",
		ReleasePath:       testBundlePath(t),
		Profiles:          []string{"embedded"},
		Domains:           []string{"demo.example"},
		RecoveryRecipient: recoveryPub,
		GenerateSecrets:   true,
	})
	require.NoError(t, err, "init over a hybrid identity with a hybrid recovery key")
	return origin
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

// A hybrid export is refused as incompatible before anything is created: this
// release reads hybrid keys, and importing a hybrid installation is RFC 0077
// P2's. The refusal names no version (log, E5).
func TestImportRefusesAHybridExportAsIncompatible(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	recoveryPath, recoveryPub := hybridIdentityFile(t)
	origin := initHybridOrigin(t, ctx, recoveryPub)
	exportPath, export := exportOf(t, ctx, origin)

	rebuilt := newMachine(t, t.TempDir())
	_, err := ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath: exportPath, Export: export, IdentityFile: recoveryPath,
	})
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err), "refused as %v", err)
	assert.Contains(t, domain.AsError(err).Message, "hybrid")
	assert.Contains(t, domain.AsError(err).Hint, "newer")
	requireNothingCreated(t, rebuilt)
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
// suite than the machine key it keeps: X25519, which it mints, or the suite of
// an identity already at the path (log, E4).
func TestInitRefusesARecoveryRecipientOfTheOtherSuite(t *testing.T) {
	ctx := context.Background()
	_, classicalRecovery := generateRecoveryKey(t)

	for name, tc := range map[string]struct {
		hybridIdentity bool
		recovery       string
	}{
		"a hybrid recovery key for the X25519 key init mints": {false, hybridKey(t)},
		"an X25519 recovery key over a hybrid identity":       {true, classicalRecovery},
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
			})
			require.Error(t, err)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err), "refused as %v", err)
			msg := domain.AsError(err).Message
			assert.Contains(t, msg, string(agecrypt.SuiteX25519))
			assert.Contains(t, msg, string(agecrypt.SuiteHybrid))
			assert.NoFileExists(t, m.Paths.InstallationFile())
			assert.NoFileExists(t, m.Paths.SecretsFile())
			assert.NoFileExists(t, m.Paths.JournalFile())
			if !tc.hybridIdentity {
				assert.NoFileExists(t, m.Paths.AgeIdentityFile())
			}
		})
	}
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
// export inside one opens through the hybrid recovery identity; importing it
// is then refused as incompatible, with nothing created.
func TestBackupsOfAHybridInstallationOpenAndImportIsRefused(t *testing.T) {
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
	require.Error(t, err)
	assert.Equal(t, domain.ExitIncompatible, domain.ExitCode(err), "refused as %v", err)
	requireNothingCreated(t, rebuilt)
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
