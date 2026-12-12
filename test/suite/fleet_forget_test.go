package suite

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/state"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// `fleet forget` (#726): the authority's way to delete a gone machine's row,
// facts and signatures from a target, which acts on no machine and refuses
// one that may still publish.

const goneID = "inst_01K2Z9QW8ERT6YH3VXNBM5GONE"

// goneObjects are every object a machine publishes beside its row, the
// identity object among them.
var goneObjects = []string{"status.json", "status.json.sigs", "status.json.minisig",
	"facts.age", "facts.age.sigs", "facts.age.minisig", domain.IdentityFileName}

// forgetRig is a facts rig whose row, facts and signatures are copied under
// goneID, as a machine that was rebuilt leaves them; published is when.
type forgetRig struct {
	*factsRig
	gone      string // goneID's directory on the target
	published time.Time
}

func newForgetRig(t *testing.T) *forgetRig {
	t.Helper()
	f := newFactsRig(t)
	withPQKey(t, f.h)
	authorityStates(t, f.h, f.key, domain.FleetSetsSchema)
	row := f.publishRow(t)
	own := filepath.Join(f.offsite, "fleet", f.inst.Product, f.inst.ID)
	require.NoError(t, os.WriteFile(filepath.Join(own, domain.IdentityFileName), []byte("{}\n"), 0o644))
	r := &forgetRig{factsRig: f, gone: filepath.Join(f.offsite, "fleet", f.inst.Product, goneID),
		published: row.PublishedAt.Time}
	require.NoError(t, os.MkdirAll(r.gone, 0o755))
	for _, name := range goneObjects {
		data, err := os.ReadFile(filepath.Join(own, name))
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(r.gone, name), data, 0o644))
	}
	return r
}

// at sets the clock to after the row was published.
func (r *forgetRig) at(after time.Duration) {
	r.h.Deps.Now = func() time.Time { return r.published.Add(after) }
}

func (r *forgetRig) forget(t *testing.T, id string, change func(*ops.FleetForgetOptions)) (ops.FleetForgetReport, error) {
	t.Helper()
	opts := ops.FleetForgetOptions{
		TargetOptions: ops.TargetOptions{URL: r.target}, Product: r.inst.Product, InstallationID: id,
	}
	if change != nil {
		change(&opts)
	}
	return ops.FleetForget(context.Background(), r.h.Deps, opts)
}

// left is the objects still in dir, of those a machine publishes.
func left(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	for _, name := range goneObjects {
		if _, err := os.Stat(filepath.Join(dir, name)); err == nil {
			out = append(out, name)
		}
	}
	return out
}

// A machine gone for longer than --stale-after has its row, facts, every
// signature and its identity object deleted, the row first, and nothing of
// another installation's is touched.
func TestFleetForgetDeletesAGoneMachinesObjects(t *testing.T) {
	r := newForgetRig(t)
	r.at(48 * time.Hour)

	report, err := r.forget(t, goneID, nil)
	require.NoError(t, err)
	assert.Empty(t, left(t, r.gone), "objects of the gone machine stayed")
	assert.Len(t, left(t, filepath.Join(r.offsite, "fleet", r.inst.Product, r.inst.ID)), len(goneObjects),
		"another installation's objects were deleted")

	require.Len(t, report.Keys, len(goneObjects))
	assert.Equal(t, "fleet/"+r.inst.Product+"/"+goneID+"/status.json", report.Keys[0], "the row is not deleted first")
	require.NotNil(t, report.RowPublishedAt)
	assert.True(t, r.published.Equal(report.RowPublishedAt.Time))
	assert.False(t, report.DryRun)
}

// A dry run deletes nothing and lists what it would.
func TestFleetForgetDryRunDeletesNothing(t *testing.T) {
	r := newForgetRig(t)
	r.at(48 * time.Hour)
	report, err := r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.DryRun = true })
	require.NoError(t, err)
	assert.True(t, report.DryRun)
	assert.Len(t, report.Keys, len(goneObjects))
	assert.Len(t, left(t, r.gone), len(goneObjects), "a dry run deleted")
}

// A row published within --stale-after, 24h unless given, may be a machine
// that still publishes: refused, unless --force.
func TestFleetForgetRefusesARowStillPublished(t *testing.T) {
	r := newForgetRig(t)
	r.at(2 * time.Hour)

	_, err := r.forget(t, goneID, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "may still publish")
	assert.Len(t, left(t, r.gone), len(goneObjects), "a row still published was forgotten")

	// Shorter than the row's age, and than its heartbeat.
	_, err = r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.StaleAfter = 90 * time.Minute })
	require.NoError(t, err)
	assert.Empty(t, left(t, r.gone))
}

// --force forgets a row still published.
func TestFleetForgetForcesARowStillPublished(t *testing.T) {
	r := newForgetRig(t)
	r.at(time.Minute)
	_, err := r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.Force = true })
	require.NoError(t, err)
	assert.Empty(t, left(t, r.gone))
}

// The installation on this machine is refused, however old its row: its own
// removal deletes it, and its next publish would write it again. --force
// forgets the row and leaves the installation.
func TestFleetForgetRefusesAnInstallationOnThisMachine(t *testing.T) {
	r := newForgetRig(t)
	r.h.Deps.StateFor = func(p domain.Paths) ports.StateStore { return state.New(p) }
	r.at(48 * time.Hour)
	own := filepath.Join(r.offsite, "fleet", r.inst.Product, r.inst.ID)

	_, err := r.forget(t, r.inst.ID, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "installed on this machine")
	assert.Len(t, left(t, own), len(goneObjects))

	_, err = r.forget(t, r.inst.ID, func(o *ops.FleetForgetOptions) { o.Force = true })
	require.NoError(t, err)
	assert.Empty(t, left(t, own))
	installation(t, r.h)
}

// An installation record this machine has and cannot read may be the
// installation's: refused, naming it, unless --force. One that is not there
// refuses nothing.
func TestFleetForgetRefusesARecordItCannotRead(t *testing.T) {
	for name, tc := range map[string]struct {
		skipAsRoot bool // root reads it anyway
		spoil      func(record string) error
	}{
		"a record that is not JSON": {spoil: func(record string) error {
			return os.WriteFile(record, []byte("not json"), 0o600)
		}},
		"a record it cannot open": {skipAsRoot: true, spoil: func(record string) error {
			return os.Chmod(record, 0)
		}},
		"a directory it cannot open": {skipAsRoot: true, spoil: func(record string) error {
			return os.Chmod(filepath.Dir(record), 0)
		}},
		"a record that links to nothing": {spoil: func(record string) error {
			if err := os.Remove(record); err != nil {
				return err
			}
			return os.Symlink(record+".unmounted", record)
		}},
		// A state directory moved to a volume that is not mounted.
		"a state directory that links to nothing": {spoil: func(record string) error {
			state := filepath.Dir(filepath.Dir(record))
			if err := os.Rename(state, state+".away"); err != nil {
				return err
			}
			return os.Symlink(state+".unmounted", state)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			if tc.skipAsRoot && os.Geteuid() == 0 {
				t.Skip("root reads a file whatever its mode")
			}
			r := newForgetRig(t)
			r.h.Deps.StateFor = func(p domain.Paths) ports.StateStore { return state.New(p) }
			r.at(48 * time.Hour)
			record := r.h.Deps.Paths.For(r.inst.Product).InstallationState()
			require.NoError(t, tc.spoil(record))
			t.Cleanup(func() {
				_ = os.Chmod(filepath.Dir(record), 0o755)
				_ = os.Chmod(record, 0o600)
			})

			_, err := r.forget(t, goneID, nil)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "cannot tell whether "+r.inst.Product+" "+goneID+" is installed on this machine")
			assert.Contains(t, domain.AsError(err).Hint, record)
			assert.Len(t, left(t, r.gone), len(goneObjects), "a row was forgotten over a record it could not read")

			_, err = r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.DryRun = true })
			require.Error(t, err, "a dry run did not refuse it")

			_, err = r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.Force = true })
			require.NoError(t, err)
			assert.Empty(t, left(t, r.gone))
		})
	}

	for name, moved := range map[string]bool{"no record": false, "no record, its state directory moved behind a link": true} {
		t.Run(name, func(t *testing.T) {
			r := newForgetRig(t)
			r.h.Deps.StateFor = func(p domain.Paths) ports.StateStore { return state.New(p) }
			r.at(48 * time.Hour)
			record := r.h.Deps.Paths.For(r.inst.Product).InstallationState()
			require.NoError(t, os.Remove(record))
			if moved {
				state := filepath.Dir(filepath.Dir(record))
				require.NoError(t, os.Rename(state, state+".moved"))
				require.NoError(t, os.Symlink(state+".moved", state))
			}

			_, err := r.forget(t, goneID, nil)
			require.NoError(t, err)
			assert.Empty(t, left(t, r.gone))
		})
	}
}

// What a crash or a one-off publish leaves, the rest without a row or with
// one that does not say when it was published, is forgotten.
func TestFleetForgetForgetsWhatARowlessPublishLeft(t *testing.T) {
	for name, row := range map[string]func(path string) error{
		"no row":                os.Remove,
		"a row that is not one": func(path string) error { return os.WriteFile(path, []byte("not a row"), 0o644) },
	} {
		t.Run(name, func(t *testing.T) {
			r := newForgetRig(t)
			r.at(time.Minute)
			require.NoError(t, row(filepath.Join(r.gone, "status.json")))
			report, err := r.forget(t, goneID, nil)
			require.NoError(t, err)
			assert.Nil(t, report.RowPublishedAt)
			assert.Empty(t, left(t, r.gone))
		})
	}
}

// rowUnreadableHere answers every read of a row with a refusal, as a
// write-only credential does.
type rowUnreadableHere struct{ ports.ObjectStore }

func (u rowUnreadableHere) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if strings.HasSuffix(key, "/"+domain.FleetFileName) {
		return nil, errors.New("access denied")
	}
	return u.ObjectStore.GetObject(ctx, ref, key)
}

// A row it cannot read may be a machine that still publishes: refused, unless
// --force.
func TestFleetForgetRefusesARowItCannotRead(t *testing.T) {
	r := newForgetRig(t)
	r.at(48 * time.Hour)
	r.h.Deps.Objects = rowUnreadableHere{r.h.Deps.Objects}

	_, err := r.forget(t, goneID, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot tell whether its machine still publishes")
	assert.Len(t, left(t, r.gone), len(goneObjects))

	_, err = r.forget(t, goneID, func(o *ops.FleetForgetOptions) { o.Force = true })
	require.NoError(t, err)
	assert.Empty(t, left(t, r.gone))
}

// A target that refuses to delete the row keeps it whole, and the command
// fails saying nothing was deleted (RFC 0034 row 18).
func TestFleetForgetKeepsAWholeRowATargetWillNotDelete(t *testing.T) {
	r := newForgetRig(t)
	r.at(48 * time.Hour)
	r.h.Deps.Objects = refusingRow{r.h.Deps.Objects}

	_, err := r.forget(t, goneID, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nothing was deleted")
	assert.Len(t, left(t, r.gone), len(goneObjects), "a row the target kept lost its signatures or facts")
}

// Neither --target nor --product is guessed.
func TestFleetForgetNamesItsTargetAndProduct(t *testing.T) {
	r := newForgetRig(t)
	r.at(48 * time.Hour)
	for name, change := range map[string]func(*ops.FleetForgetOptions){
		"no target":  func(o *ops.FleetForgetOptions) { o.URL = "" },
		"no product": func(o *ops.FleetForgetOptions) { o.Product = "" },
	} {
		t.Run(name, func(t *testing.T) {
			_, err := r.forget(t, goneID, change)
			require.Error(t, err)
			assert.Equal(t, domain.ExitUsage, domain.ExitCode(err))
		})
	}
	assert.Len(t, left(t, r.gone), len(goneObjects))
}

// On a git target the forgotten installation's ref goes, so no listing reads
// it again.
func TestFleetForgetDeletesAGitRef(t *testing.T) {
	r, g := newGitSyncRig(t)
	ctx := context.Background()
	prefix := "fleet/" + r.inst.Product + "/" + goneID + "/"
	var changes []ports.ObjectChange
	for _, name := range goneObjects {
		data := []byte("sealed")
		if name == domain.FleetFileName {
			data = []byte(`{"schema":9,"published_at":"2026-01-01T00:00:00Z"}`)
		}
		changes = append(changes, ports.ObjectChange{Key: prefix + name, Data: data})
	}
	require.NoError(t, g.adapter().PutObjects(ctx, g.ref(), changes))

	report, err := ops.FleetForget(ctx, r.h.Deps, ops.FleetForgetOptions{
		TargetOptions: ops.TargetOptions{URL: g.url()}, Product: r.inst.Product, InstallationID: goneID,
	})
	require.NoError(t, err)
	assert.Len(t, report.Keys, len(goneObjects))
	assert.Empty(t, gitRun(t, g.dir, "for-each-ref", "refs/heads/"+strings.TrimSuffix(prefix, "/")),
		"the forgotten installation's ref stayed")
	_, err = g.adapter().GetObject(ctx, g.ref(), prefix+domain.FleetFileName)
	assert.ErrorIs(t, err, fs.ErrNotExist)
}
