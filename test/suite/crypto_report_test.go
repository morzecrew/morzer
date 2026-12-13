package suite

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/managerfeed/signed"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// The §5.4 report (RFC 0076 P1): what protects each purpose, in doctor, read
// from local state. A purpose is `compatible` until a crypto section exists,
// so nothing is required, and there the report's one non-ok outcome is a
// secret state whose keys are of more than one suite. A hybrid secrets floor
// requires its evidence.

// cryptoIDs are the report's checks, in the order doctor runs them.
var cryptoIDs = []string{"crypto.secrets", "crypto.release", "crypto.manager", "crypto.machine", "crypto.authority"}

// headerStore is the fake store with the recipients its header names given by
// a test, as a header no write of this manager produced may name them.
type headerStore struct {
	*fakes.SecretStore
	recipients []ports.Recipient
}

func (s headerStore) Recipients(context.Context) ([]ports.Recipient, error) {
	return s.recipients, nil
}

func ageKey(t *testing.T, suite agecrypt.Suite) string {
	t.Helper()
	_, public, err := agecrypt.GenerateIdentity(suite)
	require.NoError(t, err)
	return public
}

// keyID is a key's suite and id, as the report names it.
func keyID(t *testing.T, key string) string {
	t.Helper()
	k, err := domain.ParsePublicKey(key)
	require.NoError(t, err)
	return string(k.Suite) + " " + k.ID()
}

func saveInstallation(t *testing.T, h *harness, change func(*domain.Installation)) {
	t.Helper()
	ctx := context.Background()
	inst, err := h.Deps.State.LoadInstallation(ctx)
	require.NoError(t, err)
	change(&inst)
	require.NoError(t, h.Deps.State.SaveInstallation(ctx, inst))
}

func TestTheCryptoReportIsFiveChecksThatDoNotOverclaim(t *testing.T) {
	h := newHarness(t)
	h.install()
	recovery := ageKey(t, agecrypt.SuiteX25519)
	require.NoError(t, h.Secrets.AddRecipient(context.Background(), ports.Recipient{PublicKey: recovery, Kind: ports.RecipientRecovery}))

	report, err := ops.Doctor(context.Background(), h.Deps)
	require.NoError(t, err)
	var ids []string
	for _, r := range report.Results {
		if r.Category == "crypto" || strings.HasPrefix(r.ID, "crypto.") {
			ids = append(ids, r.ID)
			assert.Equal(t, "crypto", r.Category, r.ID)
			lower := strings.ToLower(r.Message + r.Description)
			assert.NotContains(t, lower, "quantum-safe", r.ID)
			assert.NotContains(t, lower, "quantum safe", r.ID)
			// Counts, kinds, suites and key ids: never a whole recipient,
			// and never an identity.
			assert.NotContains(t, r.Message, recovery, r.ID)
			assert.NotContains(t, r.Message, "AGE-SECRET-KEY", r.ID)
			assert.True(t, strings.HasPrefix(r.Message, "configured compatible ("), "%s: %s", r.ID, r.Message)
		}
	}
	assert.Equal(t, cryptoIDs, ids)

	// Nothing to report on without an installation.
	bare := newHarness(t)
	report, err = ops.Doctor(context.Background(), bare.Deps)
	require.NoError(t, err)
	for _, r := range report.Results {
		assert.NotEqual(t, "crypto", r.Category, r.ID)
	}
}

func TestTheCryptoReportCountsTheSecretStatesKeys(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.install()
	for kind, key := range map[ports.RecipientKind]string{
		ports.RecipientRecovery: ageKey(t, agecrypt.SuiteX25519),
		ports.RecipientOperator: ageKey(t, agecrypt.SuiteX25519),
	} {
		require.NoError(t, h.Secrets.AddRecipient(ctx, ports.Recipient{PublicKey: key, Kind: kind}))
	}

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Equal(t, "configured compatible (no crypto section); "+
		"found 3 recipients: 1 machine, 1 recovery, 1 operator, all age-x25519; "+
		"verified unknown (nothing probed sops in this run); "+
		"recovery proved not recorded", check.Message)
}

func TestTheCryptoReportNamesAHybridSecretState(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Secrets.SetMachineRecipient(ageKey(t, agecrypt.SuiteHybrid))
	require.NoError(t, h.Secrets.AddRecipient(context.Background(),
		ports.Recipient{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientRecovery}))

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "found 2 recipients: 1 machine, 1 recovery, all age-mlkem768x25519;")
}

// sops writes a mixed set without complaint, and it opens through its
// classical keys alone (RFC 0077 decision 1). No write of this manager makes
// one, so the header here is one somebody else wrote.
func TestTheCryptoReportWarnsOfAMixedSecretState(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Deps.Secrets = headerStore{h.Secrets, []ports.Recipient{
		{PublicKey: ageKey(t, agecrypt.SuiteX25519), Kind: ports.RecipientMachine},
		{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientRecovery},
		{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientOperator},
	}}

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckWarn, check.Status, check.Message)
	assert.Contains(t, check.Message, "found 3 recipients: 1 machine, 1 recovery, 1 operator; 1 age-x25519, 2 age-mlkem768x25519;")
	assert.Contains(t, check.Remedy, "morzer secret recipients remove")
}

// A key that only looks like a suite's is counted as unknown, not dropped and
// not guessed, and alone it is no problem while nothing is required.
func TestTheCryptoReportCountsAKeyItCannotParse(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Deps.Secrets = headerStore{h.Secrets, []ports.Recipient{
		{PublicKey: ageKey(t, agecrypt.SuiteX25519), Kind: ports.RecipientMachine},
		{PublicKey: "age1pq1" + strings.Repeat("q", 60), Kind: ports.RecipientRecovery},
	}}

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "found 2 recipients: 1 machine, 1 recovery; 1 age-x25519, 1 unknown;")
}

func TestTheCryptoReportSaysWhenTheRecipientsCannotBeRead(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Secrets.Fail["Recipients"] = domain.SecretsError(errors.New("boom"), "the secret state is unreadable")

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "found unknown (cannot read the recipients: the secret state is unreadable);")
}

// verified is the outcome of secrets.sops-hybrid in the same run, read and
// never re-run.
func TestTheCryptoReportReadsTheSopsProbe(t *testing.T) {
	h := newHarness(t)
	h.install()
	runs := 0

	h.Deps.Secrets = probingStore{h.Secrets, ports.SOPSProbe{Verified: true}, &runs}
	check := doctorCheck(t, h, "crypto.secrets")
	assert.Contains(t, check.Message, "; verified sops 3.13.3 round-trips a hybrid age key;")
	assert.Equal(t, 1, runs, "the probe ran %d times in one doctor run", runs)

	h.Deps.Secrets = probingStore{h.Secrets, ports.SOPSProbe{Problem: "sops did not decrypt through a hybrid identity: boom"}, &runs}
	check = doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "; verified failed: sops did not decrypt through a hybrid identity: boom;")
	assert.Equal(t, 2, runs)
}

// Under a hybrid floor the report judges its evidence (RFC 0076 §5.1, 5):
// keys that do not meet the floor, or a probe that failed, fail; evidence it
// could not gather warns. Only hybrid keys and a probe that passed are ok.
func TestTheCryptoReportHoldsTheSecretStateToAHybridFloor(t *testing.T) {
	verified := ports.SOPSProbe{Verified: true}
	failed := ports.SOPSProbe{Problem: "sops did not decrypt through a hybrid identity: boom"}
	hybridKeys := func(t *testing.T, h *harness) {
		h.Secrets.SetMachineRecipient(ageKey(t, agecrypt.SuiteHybrid))
		require.NoError(t, h.Secrets.AddRecipient(context.Background(),
			ports.Recipient{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientRecovery}))
	}

	for name, tc := range map[string]struct {
		setup func(*testing.T, *harness)
		probe *ports.SOPSProbe
		want  events.CheckStatus
	}{
		"hybrid keys, probe passed": {setup: hybridKeys, probe: &verified, want: events.CheckOK},
		"classical keys": {
			setup: func(t *testing.T, h *harness) {
				require.NoError(t, h.Secrets.AddRecipient(context.Background(),
					ports.Recipient{PublicKey: ageKey(t, agecrypt.SuiteX25519), Kind: ports.RecipientRecovery}))
			},
			probe: &verified, want: events.CheckFail,
		},
		"mixed keys": {
			setup: func(t *testing.T, h *harness) {
				h.Deps.Secrets = headerStore{h.Secrets, []ports.Recipient{
					{PublicKey: ageKey(t, agecrypt.SuiteX25519), Kind: ports.RecipientMachine},
					{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientRecovery},
				}}
			},
			want: events.CheckFail,
		},
		"a key it cannot parse": {
			setup: func(t *testing.T, h *harness) {
				h.Deps.Secrets = headerStore{h.Secrets, []ports.Recipient{
					{PublicKey: ageKey(t, agecrypt.SuiteHybrid), Kind: ports.RecipientMachine},
					{PublicKey: "age1pq1" + strings.Repeat("q", 60), Kind: ports.RecipientRecovery},
				}}
			},
			want: events.CheckFail,
		},
		"hybrid keys, probe failed":   {setup: hybridKeys, probe: &failed, want: events.CheckFail},
		"hybrid keys, nothing probed": {setup: hybridKeys, want: events.CheckWarn},
		"recipients unreadable": {
			setup: func(t *testing.T, h *harness) {
				h.Secrets.Fail["Recipients"] = domain.SecretsError(errors.New("boom"), "the secret state is unreadable")
			},
			probe: &verified, want: events.CheckWarn,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			h.install()
			saveInstallation(t, h, func(i *domain.Installation) {
				i.Crypto = &domain.Crypto{Secrets: &domain.CryptoSecrets{
					Mode: domain.CryptoHybrid, Since: domain.NewTime(h.Deps.Now()),
				}}
			})
			tc.setup(t, h)
			if tc.probe != nil {
				runs := 0
				h.Deps.Secrets = probingStore{h.Secrets, *tc.probe, &runs}
			}

			check := doctorCheck(t, h, "crypto.secrets")
			assert.Equal(t, tc.want, check.Status, check.Message)
			assert.True(t, strings.HasPrefix(check.Message, "configured hybrid;"), check.Message)
		})
	}
}

func TestTheCryptoReportNamesTheReleaseKeys(t *testing.T) {
	ctx := context.Background()
	h := newHarness(t)
	h.install()

	check := doctorCheck(t, h, "crypto.release")
	assert.Equal(t, "configured compatible (no crypto section); found none; verified none recorded for the installed release", check.Message)

	_, minisignKey := minisignKeypair(t)
	_, pqKey := pqKeypair(t, 7)
	saveInstallation(t, h, func(i *domain.Installation) { i.Policy.SigningKeys = []string{minisignKey, pqKey} })
	current, err := h.Deps.State.CurrentRelease(ctx)
	require.NoError(t, err)
	minisignID := domain.MinisignKeyID(minisignKey)
	current.SignatureVerified = &domain.SignatureCheck{KeyID: minisignID, OperationID: "op_01STAGED"}
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))

	check = doctorCheck(t, h, "crypto.release")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Equal(t, "configured compatible (no crypto section); "+
		"found 2 keys: "+keyID(t, minisignKey)+", "+keyID(t, pqKey)+"; "+
		"verified minisign-ed25519 by "+minisignID+" when op_01STAGED staged it, mldsa65 not recorded", check.Message)
	assert.Contains(t, check.Message, "mldsa65 ", "a typed key's suite is named, not called unknown")

	// With no signature recorded, every trusted suite says so, minisign's too.
	current.SignatureVerified = nil
	require.NoError(t, h.Deps.State.SetCurrentRelease(ctx, current))
	check = doctorCheck(t, h, "crypto.release")
	assert.True(t, strings.HasSuffix(check.Message,
		"; verified minisign-ed25519 not recorded, mldsa65 not recorded"), check.Message)
}

func TestTheCryptoReportSaysWhenNoReleaseIsInstalled(t *testing.T) {
	h := newHarness(t)
	h.install()
	require.NoError(t, h.Deps.State.ClearCurrentRelease(context.Background()))

	check := doctorCheck(t, h, "crypto.release")
	assert.Contains(t, check.Message, "; verified unknown (no release is installed)")

	h.Deps.State = unreadableRelease{h.Deps.State}
	check = doctorCheck(t, h, "crypto.release")
	assert.Contains(t, check.Message, "; verified unknown (cannot read the release record)")
}

// unreadableRelease is a state store whose release record cannot be read.
type unreadableRelease struct{ ports.StateStore }

func (unreadableRelease) CurrentRelease(context.Context) (domain.ReleaseRecord, error) {
	return domain.ReleaseRecord{}, errors.New("unreadable")
}

func TestTheCryptoReportSaysWhenThereAreNoRecipients(t *testing.T) {
	h := newHarness(t)
	h.install()
	h.Deps.Secrets = headerStore{h.Secrets, nil}

	check := doctorCheck(t, h, "crypto.secrets")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "; found none; ")
}

// The keys a self-update verifies against are the unpacker's, roots included.
func TestTheCryptoReportNamesTheManagerKeys(t *testing.T) {
	h := newHarness(t)
	h.install()

	check := doctorCheck(t, h, "crypto.manager")
	assert.Equal(t, "configured compatible (compiled in); found none; verified unknown", check.Message)

	_, minisignKey := minisignKeypair(t)
	_, rootKey := pqKeypair(t, 3)
	root, err := domain.ParsePublicKey(rootKey)
	require.NoError(t, err)
	h.Deps.ManagerUnpacker = signed.ForKey("untrusted comment: a test key\n"+minisignKey+"\n", nil, root)

	check = doctorCheck(t, h, "crypto.manager")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Equal(t, "configured compatible (compiled in); found 2 keys: "+
		keyID(t, minisignKey)+", "+keyID(t, rootKey)+"; verified unknown", check.Message)
}

// The production unpacker reports the key morzer.pub holds, and the
// post-quantum root morzer.mldsa87.pub holds (RFC 0078 P2).
func TestTheBuildsManagerKeysAreTheOnesItShips(t *testing.T) {
	keys := signed.New(nil).Keys()
	require.Len(t, keys, 2)
	assert.Equal(t, "minisign-ed25519 6244CB37DB91DD52", keyID(t, keys[0]))
	assert.Equal(t, "mldsa87 "+signed.RootKey().ID(), keyID(t, keys[1]))
}

func TestTheCryptoReportNamesTheMachinesKey(t *testing.T) {
	h := newHarness(t)
	h.install()

	check := doctorCheck(t, h, "crypto.machine")
	assert.Equal(t, "configured compatible (no crypto section); found none; verified unknown", check.Message)

	_, key := minisignKeypair(t)
	saveInstallation(t, h, func(i *domain.Installation) { i.Signing.PublicKey = key })
	check = doctorCheck(t, h, "crypto.machine")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Equal(t, "configured compatible (no crypto section); found 1 key: "+keyID(t, key)+"; verified unknown", check.Message)
}

// An applied document counts only when its key is the one pinned now, the
// rule sync itself reads it by.
func TestTheCryptoReportNamesTheAuthoritysKey(t *testing.T) {
	h := newHarness(t)
	h.install()

	check := doctorCheck(t, h, "crypto.authority")
	assert.Equal(t, "configured compatible (no crypto section); found none; verified none", check.Message)

	_, key := minisignKeypair(t)
	id := domain.MinisignKeyID(key)
	at := domain.NewTime(h.Deps.Now())
	saveInstallation(t, h, func(i *domain.Installation) {
		i.Sync.Authority = domain.AuthorityKeys{key}
		i.Sync.Applied = &domain.SyncDocument{Serial: 7, AuthorityKeyID: id, At: at}
	})
	check = doctorCheck(t, h, "crypto.authority")
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Equal(t, "configured compatible (no crypto section); found 1 key: "+keyID(t, key)+
		"; verified document 7 by "+id+", applied 2026-08-03T12:00:00Z", check.Message)

	// Re-pinned: the applied document was another key's.
	saveInstallation(t, h, func(i *domain.Installation) {
		i.Sync.Applied = &domain.SyncDocument{Serial: 7, AuthorityKeyID: "0000000000000000", At: at}
	})
	check = doctorCheck(t, h, "crypto.authority")
	assert.Contains(t, check.Message, "; verified no document by this key applied")
}

// The real store: its header parsed, and the real probe read.
func TestSecretStoreContract_TheCryptoReportReadsTheRealStore(t *testing.T) {
	requireSOPS(t)
	ctx := context.Background()
	m := newMachine(t, t.TempDir())
	_, err := ops.Init(ctx, m.Deps, ops.InitOptions{
		Product:     "demo",
		ReleasePath: testBundlePath(t),
		Profiles:    []string{"embedded"},
		Domains:     []string{"demo.example"},

		RecoveryRecipient: ageKey(t, agecrypt.SuiteX25519),
	})
	require.NoError(t, err)
	report, err := ops.Doctor(ctx, m.Deps)
	require.NoError(t, err)
	check := findCheck(t, report, "crypto.secrets")
	assert.Equal(t, string(events.CheckOK), check.Status, check.Message)
	assert.Contains(t, check.Message, "; found 2 recipients: 1 machine, 1 recovery, all age-x25519; verified sops 3.")
}
