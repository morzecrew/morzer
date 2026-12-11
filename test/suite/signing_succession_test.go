package suite

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// Succession across a real rebuild, through the real export and import.
//
// The domain tests pin the transform, which is a different claim: they prove
// SucceedSigning does the right thing to a value somebody hands it. This proves
// the value actually reaches it -- that the public key rides out in an export,
// that the private key does not, and that the machine on the other side records
// a predecessor instead of claiming a key it cannot use.
//
// That last one is the failure worth the setup. A rebuilt machine that kept the
// dead machine's public key in state would sign with a key it just minted while
// publishing a key it does not hold, which is the disagreement `doctor` refuses
// -- manufactured by the import path itself.

func TestARebuiltMachineRecordsItsPredecessorAndNotItsKey(t *testing.T) {
	ctx := context.Background()

	requireSOPS(t)
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	// A machine that has signed: the key exists, state records it, and it
	// has a salt whose whole purpose is to survive this.
	inst, err := origin.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	originalKey := inst.Signing.PublicKey
	require.NotEmpty(t, originalKey, "init did not record a signing key")
	originalPQ := inst.Signing.PQKey
	require.NotEmpty(t, originalPQ, "init did not record an ML-DSA signing key")
	require.NotEmpty(t, inst.AttestationSalt, "init did not mint an attestation salt")

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err = ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)

	raw, err := os.ReadFile(exportPath)
	require.NoError(t, err)

	// The public half travels, because a verifier following a chain across
	// the rebuild has to find it somewhere.
	assert.Contains(t, string(raw), originalKey,
		"the export does not carry the public signing key, so a predecessor cannot be recorded")

	// The private half does not, and this is the assertion that matters
	// most: an export goes to a bucket, and a signing key inside one signs
	// as the machine for whoever finds it.
	secret, err := os.ReadFile(origin.Paths.SigningKeyFile())
	require.NoError(t, err)
	for _, line := range strings.Split(strings.TrimSpace(string(secret)), "\n") {
		if strings.HasPrefix(line, "untrusted comment:") {
			continue
		}
		require.NotEmpty(t, line)
		assert.NotContains(t, string(raw), line,
			"the export carries the private signing key")
	}
	seed, err := os.ReadFile(origin.Paths.SigningKeyPQFile())
	require.NoError(t, err)
	require.NotEmpty(t, strings.TrimSpace(string(seed)))
	// Not NotContains, whose failure message would print the seed.
	assert.False(t, strings.Contains(string(raw), strings.TrimSpace(string(seed))),
		"the export carries the private ML-DSA signing key")

	require.NoError(t, os.RemoveAll(origin.Root))

	rebuilt := newMachine(t, t.TempDir())
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath:   exportPath,
		Export:       export,
		IdentityFile: recoveryPath,
	})
	require.NoError(t, err)

	got, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)

	require.Len(t, got.Signing.PreviousKeys, 2,
		"the rebuilt machine did not record both keys of the predecessor it replaced")
	assert.Equal(t, originalKey, got.Signing.PreviousKeys[0].Key)
	assert.Equal(t, originalPQ, got.Signing.PreviousKeys[1].Key)
	for _, prev := range got.Signing.PreviousKeys {
		assert.Equal(t, domain.RetiredByRebuild, prev.Reason)
		assert.False(t, prev.RetiredAt.IsZero(),
			"a predecessor with no retirement time tells an operator nothing about their own timeline")
	}

	assert.NotEqual(t, originalKey, got.Signing.PublicKey,
		"the rebuilt machine claims a key whose private half died with the old one")
	assert.NotEmpty(t, got.Signing.PQKey, "the rebuilt machine minted no ML-DSA key")
	assert.NotEqual(t, originalPQ, got.Signing.PQKey,
		"the rebuilt machine claims an ML-DSA key whose private half died with the old one")

	// The salt is carried, not re-minted. A fresh one breaks the
	// configuration-digest chain on exactly the machine whose history most
	// needs to line up.
	assert.Equal(t, inst.AttestationSalt, got.AttestationSalt,
		"the rebuild re-minted the attestation salt and broke its own chain")
}

// schemaSpy fails a test whose installation write records an ML-DSA key at a
// schema that predates it.
type schemaSpy struct {
	ports.StateStore
	t *testing.T
}

func (s schemaSpy) SaveInstallation(ctx context.Context, i domain.Installation) error {
	if i.Signing.PQKey != "" && i.SchemaVersion != 0 && i.SchemaVersion < domain.InstallationSchemaVersion {
		s.t.Errorf("wrote signing.pq_key at schema %d", i.SchemaVersion)
	}
	return s.StateStore.SaveInstallation(ctx, i)
}

// An export from before schema 31 gains the ML-DSA key on import, and is
// written at the current schema with it: written at its own, a manager that
// predates the key would read the record and drop the key on its next write.
func TestAnOlderExportIsImportedAtTheCurrentSchema(t *testing.T) {
	ctx := context.Background()

	requireSOPS(t)
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)
	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err := ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(origin.Root))

	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	// As 0.25 wrote it: schema 30, and no ML-DSA key.
	export.Installation.SchemaVersion = 30
	export.Installation.Signing.PQKey = ""

	rebuilt := newMachine(t, t.TempDir())
	// Every write, not only the last: an import stopped between two of
	// them leaves the earlier one on disk.
	rebuilt.Deps.State = schemaSpy{StateStore: rebuilt.Deps.State, t: t}
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath:   exportPath,
		Export:       export,
		IdentityFile: recoveryPath,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(rebuilt.Paths.InstallationState())
	require.NoError(t, err)
	var env struct {
		SchemaVersion int `json:"schema_version"`
		Installation  struct {
			SchemaVersion int            `json:"schema_version"`
			Signing       domain.Signing `json:"signing"`
		} `json:"installation"`
	}
	require.NoError(t, json.Unmarshal(raw, &env))
	require.NotEmpty(t, env.Installation.Signing.PQKey)
	assert.Equal(t, domain.InstallationSchemaVersion, env.SchemaVersion,
		"the imported record holds an ML-DSA key at a schema that predates it")
	assert.Equal(t, domain.InstallationSchemaVersion, env.Installation.SchemaVersion)
}

// A rebuilt machine is finished when the import is, not when somebody runs `init
// --repair` afterwards. The import used to leave two things for `doctor` to find:
// a signing key that the first signature minted and state never recorded, and no
// units at all. `init` does both for a machine it creates, and an import is a
// creation too (#135).
func TestARebuiltMachineNeedsNoRepairAfterItsImport(t *testing.T) {
	ctx := context.Background()

	requireSOPS(t)
	recoveryPath, recoveryPub := generateRecoveryKey(t)
	origin := initOriginMachine(t, ctx, recoveryPub)

	exportPath := filepath.Join(t.TempDir(), "demo.export.yaml")
	_, err := ops.Export(ctx, origin.Deps, ops.ExportOptions{Path: exportPath})
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(origin.Root))

	rebuilt := newMachine(t, t.TempDir())
	export, err := ops.LoadExport(exportPath)
	require.NoError(t, err)
	_, err = ops.Import(ctx, rebuilt.Deps, ops.ImportOptions{
		SourcePath:   exportPath,
		Export:       export,
		IdentityFile: recoveryPath,
		InstallUnits: true,
	})
	require.NoError(t, err)

	// What the first `update` or `restore` does on the rebuilt machine: it
	// signs, and a signer with no key mints one.
	key, err := rebuilt.Deps.Signer.EnsureKey(ctx)
	require.NoError(t, err)

	got, err := rebuilt.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	assert.Equal(t, key.Line, got.Signing.PublicKey,
		"the rebuilt machine signs with a key its installation state does not record")

	report, err := ops.Doctor(ctx, rebuilt.Deps)
	require.NoError(t, err)
	for _, id := range []string{"secrets.signing-identity", "secrets.signing-identity-pq", "system.units"} {
		check := findCheck(t, report, id)
		assert.Equal(t, "ok", check.Status,
			"%s after an import: %s (remedy: %s)", id, check.Message, check.Remedy)
	}
}

// The key file's permissions are the security property, so they are asserted
// rather than assumed -- the same way `stepCreateIdentity` asserts the age
// identity's.
func TestTheSigningKeyAndItsDirectoryAreNotReadableByAnybodyElse(t *testing.T) {
	requireSOPS(t)
	_, recoveryPub := generateRecoveryKey(t)
	m := initOriginMachine(t, context.Background(), recoveryPub)

	info, err := os.Stat(m.Paths.SigningKeyFile())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o400), info.Mode().Perm(),
		"the signing key is readable by more than its owner")

	dir, err := os.Stat(m.Paths.SigningDir())
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o700), dir.Mode().Perm(),
		"the directory holding the signing key is not 0700")
}
