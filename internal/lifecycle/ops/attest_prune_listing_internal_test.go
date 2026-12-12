package ops

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	signer "github.com/morzecrew/morzer/internal/adapters/sign/minisign"
	"github.com/morzecrew/morzer/internal/adapters/target"
	"github.com/morzecrew/morzer/internal/adapters/target/localdir"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
)

// #721 part 3: the remote prune lists a target only when a prune there could
// be due, and reads only the installation's prefix of one holding none of
// its statements flat.

type listingHarness struct {
	d       *Deps
	inst    domain.Installation
	store   *listingStore
	offsite string
	prefix  string
	clock   time.Time
	ops     int
}

// newListingHarness is a machine with one file:// target not marked
// prefix-only, and retention.attestations_remote at bound.
func newListingHarness(t *testing.T, bound int) *listingHarness {
	t.Helper()
	root := t.TempDir()
	registry, err := target.NewRegistry(localdir.New())
	require.NoError(t, err)
	paths := domain.PathsUnder(root, "demo")
	require.NoError(t, os.MkdirAll(paths.ManagerDir(), 0o755))
	h := &listingHarness{
		store: &listingStore{ObjectStore: registry}, offsite: t.TempDir(),
		clock: time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC),
	}
	h.d = &Deps{
		Paths: paths, Signer: signer.New(paths.SigningKeyFile(), "demo"),
		Targets: registry, Objects: h.store, Now: func() time.Time { return h.clock },
	}
	h.inst = domain.Installation{
		Product: "demo", ID: "inst_01M942QNPMS0CDX1NHXW1BFXB3",
		Policy: domain.Policy{RetainAttestationsRemote: bound},
		Backup: domain.BackupConfig{Targets: []domain.BackupTargetConfig{{URL: "file://" + h.offsite}}},
	}
	h.prefix, err = domain.AttestationPrefix(h.inst.Product, h.inst.ID)
	require.NoError(t, err)
	return h
}

// operation files, pushes and prunes one statement, as every operation does,
// a minute after the last.
func (h *listingHarness) operation() string {
	h.ops++
	h.clock = h.clock.Add(time.Minute)
	at := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(h.ops) * time.Hour)
	rec := domain.OperationRecord{
		ID: NewOperationID(at), Type: domain.OpTypeApply, Status: domain.StatusSucceeded,
		StartedAt: domain.NewTime(at), FinishedAt: domain.NewTime(at.Add(time.Minute)),
	}
	emitAttestation(context.Background(), h.d, rec, domain.AttestationInputs{Installation: h.inst})
	return rec.ID + ".json"
}

// held is how many statements the target holds under the prefix.
func (h *listingHarness) held(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(h.offsite, filepath.FromSlash(h.prefix)))
	require.NoError(t, err)
	n := 0
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".json") {
			n++
		}
	}
	return n
}

// With a bound of 20 the slack is 2: every other operation lists the target,
// and the one between reads nothing, the order index included.
func TestTheRemotePruneListsATargetOnlyOnceAPruneCouldBeDue(t *testing.T) {
	h := newListingHarness(t, 20)
	for range 29 {
		h.operation()
	}
	assert.Len(t, h.store.listed, 15, "the target was listed on operations no prune could be due on")
	assert.Equal(t, 20, h.held(t), "the listing did not prune the target to its bound")

	require.NoError(t, os.Remove(h.d.Paths.AttestationOrderFile()))
	h.operation()
	assert.Len(t, h.store.listed, 15, "an operation between listings listed the target")
	assert.NoFileExists(t, h.d.Paths.AttestationOrderFile(), "an operation between listings read every statement")
	assert.Equal(t, 21, h.held(t), "the target holds more than the bound and the slack")
}

// However few statements were filed, a day after the last listing the next
// operation lists, and so does one after the bound changes.
func TestTheRemotePruneListsATargetADayAfterItLastDid(t *testing.T) {
	h := newListingHarness(t, 1000)
	h.operation()
	h.clock = h.clock.Add(23 * time.Hour)
	h.operation()
	require.Len(t, h.store.listed, 1, "the target was listed again within the day")

	h.clock = h.clock.Add(time.Hour)
	h.operation()
	assert.Len(t, h.store.listed, 2, "the target was not listed a day after it last was")

	h.inst.Policy.RetainAttestationsRemote = 900
	h.operation()
	assert.Len(t, h.store.listed, 3, "the target was not listed once the bound changed")
}

// A target whose listing of both layouts found none of this installation's
// statements flat is read under the prefix alone for a day; then both again.
func TestTheRemotePruneReadsThePrefixAloneOfATargetHoldingNothingFlat(t *testing.T) {
	h := newListingHarness(t, 1)
	h.operation()
	h.operation()
	h.clock = h.clock.Add(24 * time.Hour)
	h.operation()
	assert.Equal(t, []string{domain.AttestationsPrefix, h.prefix, domain.AttestationsPrefix}, h.store.listed)
}

// One that holds a statement flat is read in both layouts each time, so the
// prune removes it in either.
func TestTheRemotePruneReadsBothLayoutsOfATargetHoldingAStatementFlat(t *testing.T) {
	h := newListingHarness(t, 5)
	name := h.operation()
	body, err := os.ReadFile(filepath.Join(h.d.Paths.AttestationsDir(), name))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(h.offsite, domain.AttestationsPrefix, name), body, 0o644))
	h.clock = h.clock.Add(24 * time.Hour)
	h.operation()
	h.operation()
	assert.Equal(t, []string{domain.AttestationsPrefix, domain.AttestationsPrefix, domain.AttestationsPrefix},
		h.store.listed)
}

// A prune that stopped short lists the target at the next operation, which
// starts again from the oldest (RFC 0082 decision 12).
func TestARemotePruneThatStoppedShortListsAtTheNextOperation(t *testing.T) {
	h := newListingHarness(t, 0)
	for range 21 {
		h.operation()
	}
	h.inst.Policy.RetainAttestationsRemote = 20
	h.store.refuse.Store(1)
	h.operation()
	require.Equal(t, 22, h.held(t))
	h.operation()
	assert.Len(t, h.store.listed, 2, "the next operation did not list the target again")
	assert.Equal(t, 20, h.held(t))
}

// doctor warns once a target holds the slack past the bound, which a prune
// that lists it does not leave, and reports fewer without a warning.
func TestDoctorWarnsOnlyPastTheSlack(t *testing.T) {
	h := newListingHarness(t, 0)
	for range 21 {
		h.operation()
	}
	h.inst.Policy.RetainAttestationsRemote = 20
	check := h.d.checkAttestationsRetained(h.inst).Run(context.Background())
	assert.Equal(t, events.CheckOK, check.Status, check.Message)
	assert.Contains(t, check.Message, "1 past retention.attestations_remote=20, which the prune removes when it next lists")

	h.operation()
	h.inst.Policy.RetainAttestationsRemote = 19
	check = h.d.checkAttestationsRetained(h.inst).Run(context.Background())
	assert.Equal(t, events.CheckWarn, check.Status, check.Message)
}
