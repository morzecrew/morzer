package suite

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// newProofRig is a machine that follows an authority, as discovery finds it.
func newProofRig(t *testing.T) *syncRig {
	t.Helper()
	r := newSyncRig(t)
	r.discoverable(t)
	return r
}

// discoverable leaves the file an installation is found on the machine by.
func (r *syncRig) discoverable(t *testing.T) {
	t.Helper()
	marker := filepath.Join(r.h.Paths.EtcDir, domain.InstallationFileName)
	require.NoError(t, os.MkdirAll(filepath.Dir(marker), 0o755))
	require.NoError(t, os.WriteFile(marker, nil, 0o600))
}

// prove is the rig's one installation's part of the proof, which must write
// nothing under the root.
func (r *syncRig) prove(t *testing.T) ports.InstallationProof {
	t.Helper()
	before := fakes.Tree(t, r.h.Paths.Root())
	proof, err := ops.ProveManager(context.Background(), r.h.Deps,
		func(context.Context, string) (*ops.Deps, error) { return r.h.Deps, nil })
	require.NoError(t, err)
	assert.Equal(t, before, fakes.Tree(t, r.h.Paths.Root()), "the proof changed the machine")
	require.Len(t, proof.Installations, 1)
	assert.Equal(t, r.inst.Product, proof.Installations[0].Product)
	return proof.Installations[0]
}

// The proof answers for the installation as it stands, and tells a target
// that did not answer from a state this manager cannot carry on (spec 0089
// §5.4).
func TestTheManagerProofOfAnInstallation(t *testing.T) {
	const good = "parameters:\n  log_level: debug\n"
	save := func(t *testing.T, r *syncRig, change func(*domain.Installation)) {
		t.Helper()
		inst := installation(t, r.h)
		change(&inst)
		require.NoError(t, r.h.Deps.State.SaveInstallation(context.Background(), inst))
	}
	for name, tc := range map[string]struct {
		given  func(t *testing.T, r *syncRig)
		result string
		says   string
	}{
		"nothing published": {given: func(*testing.T, *syncRig) {}, result: ports.ProofOK},
		"a document not applied yet": {
			given: func(t *testing.T, r *syncRig) { r.publish(t, 10, good) }, result: ports.ProofOK,
		},
		// Published again under the applied serial, as something this
		// manager cannot read: a cycle would never fetch it.
		"an applied document is read too": {
			given: func(t *testing.T, r *syncRig) {
				r.publish(t, 10, good)
				require.Equal(t, domain.SyncOK, r.syncOK(t).Result)
				r.publish(t, 10, "from_a_newer_morzer: {}\n")
			},
			result: ports.ProofFailed, says: "from_a_newer_morzer",
		},
		"an expired document that reads": {
			given: func(t *testing.T, r *syncRig) {
				r.publish(t, 10, good)
				later := r.h.Deps.Now().AddDate(1, 0, 0)
				r.h.Deps.Now = func() time.Time { return later }
			},
			result: ports.ProofOK,
		},
		"a document already refused": {
			given: func(t *testing.T, r *syncRig) {
				r.publish(t, 10, "from_a_newer_morzer: {}\n")
				require.Equal(t, domain.SyncInvalid, r.syncOK(t).Result)
			},
			result: ports.ProofOK,
		},
		// The target lost the applied one and kept an older: a cycle calls
		// it a replay, and never reads it.
		"a document older than the applied one": {
			given: func(t *testing.T, r *syncRig) {
				r.publish(t, 11, good)
				require.Equal(t, domain.SyncOK, r.syncOK(t).Result)
				require.NoError(t, os.RemoveAll(r.offsite))
				r.publish(t, 10, "from_a_newer_morzer: {}\n")
			},
			result: ports.ProofOK,
		},
		"a document that does not parse": {
			given:  func(t *testing.T, r *syncRig) { r.publish(t, 10, "from_a_newer_morzer: {}\n") },
			result: ports.ProofFailed, says: "from_a_newer_morzer",
		},
		"a document another key signed": {
			given: func(t *testing.T, r *syncRig) {
				r.put(t, 10, r.seal(t, r.envelope(10)+good, r.recipient), r.authority, "another comment")
			},
			result: ports.ProofFailed, says: "document 10 is not signed by sync.authority",
		},
		"a target that does not list": {
			given: func(t *testing.T, r *syncRig) {
				r.h.Deps.Objects = failingObjects{ObjectStore: r.h.Deps.Objects, list: errors.New("no route to host")}
			},
			result: ports.ProofUnreachable, says: "cannot list the sync target: no route to host",
		},
		"a target that does not serve the document": {
			given: func(t *testing.T, r *syncRig) {
				r.publish(t, 10, good)
				r.h.Deps.Objects = failingObjects{ObjectStore: r.h.Deps.Objects, get: errors.New("no route to host")}
			},
			result: ports.ProofUnreachable, says: "cannot fetch desired-state document 10",
		},
		"a target whose credential is missing": {
			given: func(t *testing.T, r *syncRig) {
				save(t, r, func(i *domain.Installation) { i.Sync.Credentials = "sync_s3_never_set" })
			},
			result: ports.ProofFailed, says: "sync_s3_never_set",
		},
		"an installation that does not sync asks no target": {
			given: func(t *testing.T, r *syncRig) {
				save(t, r, func(i *domain.Installation) { i.Sync.Enabled = false })
				r.h.Deps.Objects = failingObjects{ObjectStore: r.h.Deps.Objects, list: errors.New("asked")}
			},
			result: ports.ProofOK,
		},
		"a state this manager cannot read": {
			given: func(t *testing.T, r *syncRig) {
				require.NoError(t, os.WriteFile(r.h.Paths.InstallationState(), []byte("{ not state"), 0o600))
			},
			result: ports.ProofFailed, says: "not valid JSON",
		},
		"an installed release that changed": {
			given: func(t *testing.T, r *syncRig) {
				require.NoError(t, os.WriteFile(filepath.Join(r.h.Release.Root, "stray"), nil, 0o600))
			},
			result: ports.ProofFailed, says: "no longer matches the digest",
		},
		"a runtime this manager does not drive": {
			given: func(t *testing.T, r *syncRig) {
				save(t, r, func(i *domain.Installation) { i.Runtime = "quadlet" })
			},
			result: ports.ProofFailed, says: "cannot drive the quadlet runtime",
		},
		// apply finds the release through the link, and so must this.
		"a release only the current link names": {
			given: func(t *testing.T, r *syncRig) {
				require.NoError(t, r.h.Deps.State.SetCurrentRelease(context.Background(), domain.ReleaseRecord{}))
				require.NoError(t, os.WriteFile(filepath.Join(r.h.Release.Root, "manifest.yaml"), []byte("{"), 0o600))
			},
			result: ports.ProofFailed, says: "manifest",
		},
		// Read as it is migrated, and left as it was.
		"a state an older manager wrote": {
			given: func(t *testing.T, r *syncRig) {
				path := r.h.Paths.InstallationState()
				raw, err := os.ReadFile(path)
				require.NoError(t, err)
				now := fmt.Sprintf(`"schema_version": %d`, domain.InstallationSchemaVersion)
				require.Contains(t, string(raw), now)
				old := strings.ReplaceAll(string(raw), now, `"schema_version": 28`)
				require.NoError(t, os.WriteFile(path, []byte(old), 0o600))
			},
			result: ports.ProofOK,
		},
		"no release installed yet": {
			given: func(t *testing.T, r *syncRig) {
				require.NoError(t, r.h.Deps.State.SetCurrentRelease(context.Background(), domain.ReleaseRecord{}))
				require.NoError(t, os.Remove(r.h.Paths.CurrentLink()))
			},
			result: ports.ProofOK,
		},
	} {
		t.Run(name, func(t *testing.T) {
			r := newProofRig(t)
			tc.given(t, r)
			got := r.prove(t)
			assert.Equal(t, tc.result, got.Result, got.Message)
			if tc.says == "" {
				assert.Empty(t, got.Message)
			}
			assert.Contains(t, got.Message, tc.says)
		})
	}
}
