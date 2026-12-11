package contract

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/morzecrew/morzer/internal/ports"
)

// BackupTargetHarness is one adapter under test, plus enough to see what it
// actually did.
type BackupTargetHarness struct {
	Target ports.BackupTarget

	// Ref points somewhere with no backups in it; the suite pushes its own.
	Ref ports.TargetRef

	// Keys lists the raw objects on the target.
	//
	// The suite needs this because Push and Fetch are not inverses: Fetch is
	// driven by the manifest, so a Push that uploaded something the manifest
	// does not name would be invisible to any assertion made by fetching.
	// The gap between the two is exactly where a plaintext database dump
	// would hide, so the suite looks at the target directly.
	Keys func() []string
}

// BackupTargetFactory builds a harness over an empty target.
//
// The same indirection as ReleaseSourceFactory, for the same reason: every
// adapter is handed the same backup and must answer the same questions about
// it. A transport that dropped a component, reordered the upload, or changed a
// byte would fail here rather than during a restore on a machine where the
// original no longer exists.
type BackupTargetFactory func(t *testing.T) BackupTargetHarness

// RunBackupTargetSuite runs every BackupTarget contract test.
func RunBackupTargetSuite(t *testing.T, newTarget BackupTargetFactory) {
	t.Helper()

	t.Run("declares at least one scheme", func(t *testing.T) {
		schemes := newTarget(t).Target.Schemes()
		require.NotEmpty(t, schemes,
			"a target that declares no scheme can never be selected by a registry")
		for _, s := range schemes {
			assert.NotEmpty(t, s, "an empty scheme string would match a malformed URL")
		}
	})

	t.Run("an empty target lists nothing rather than failing", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref

		manifests, err := target.List(context.Background(), ref)
		require.NoError(t, err,
			"a target with no backups yet is the state before the first push; "+
				"`backup list --remote` has to be able to answer it")
		assert.Empty(t, manifests)
	})

	// RFC 0062: an installation's backups live under a prefix of the
	// target, which the lifecycle layer addresses as a target of its own.
	t.Run("an installation's prefix lists nothing before its first push", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref

		manifests, err := target.List(context.Background(), ref.Under("backups/demo/inst_01NEVERPUSHED"))
		require.NoError(t, err,
			"an installation's prefix before its first push is an empty listing; "+
				"failing here would fail every installation's first backup on a shared target")
		assert.Empty(t, manifests)
	})

	t.Run("a backup under a prefix is listed there and not at the root", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()
		under := ref.Under("backups/demo/inst_01PREFIXED")

		local := writeBackup(t, "20260101T000000Z", map[string]string{"db.sql.age": "bytes"})
		remote, err := target.Push(ctx, under, local, "20260101T000000Z")
		require.NoError(t, err)

		listed, err := target.List(ctx, under)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		assert.Equal(t, "20260101T000000Z", listed[0].ID)

		atRoot, err := target.List(ctx, ref)
		require.NoError(t, err)
		assert.Empty(t, atRoot,
			"a backup under a prefix sits two levels down; a root listing that "+
				"offered it would read every installation's backups as its own")

		back := filepath.Join(t.TempDir(), "fetched")
		require.NoError(t, target.Fetch(ctx, remote, back))
		assertSameTree(t, local, back)
	})

	t.Run("a pushed backup comes back byte for byte", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age":   "not really age, but it is bytes and they must survive",
			"secrets.sops.yaml":  "sops: encrypted",
			"nested/artifact.gz": "a hook artifact in a subdirectory",
		})

		remote, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)
		assert.Equal(t, "20260101T000000Z", remote.ID)

		back := filepath.Join(t.TempDir(), "fetched")
		require.NoError(t, target.Fetch(ctx, remote, back))

		// This is the assertion the whole port rests on. A backup that
		// came back different from what went out is not a backup, and
		// the moment anyone finds out is during a restore.
		assertSameTree(t, local, back)
	})

	// RFC 0081: a target carries a compressed backup as it carries any other,
	// stored bytes and a manifest, and the two fields that say how each
	// component is read come back from both the listing and the fetch.
	t.Run("a compressed backup's records survive the target", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()
		const id, name, logicalSize = "20260101T000000Z", "volumes/pgdata.tar.zst.age", int64(185816064)

		local := writeBackup(t, id, map[string]string{name: "a zstd stream inside age, as far as a target knows"})
		path := filepath.Join(local, ports.BackupManifestFileName)
		data, err := os.ReadFile(path)
		require.NoError(t, err)
		var manifest ports.BackupManifest
		require.NoError(t, json.Unmarshal(data, &manifest))
		manifest.SchemaVersion = 5
		manifest.Components[0].Compression = ports.CompressionZstd
		manifest.Components[0].LogicalSize = func(n int64) *int64 { return &n }(logicalSize)
		data, err = json.MarshalIndent(manifest, "", "  ")
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(path, data, 0o600))

		remote, err := target.Push(ctx, ref, local, id)
		require.NoError(t, err)

		listed, err := target.List(ctx, ref)
		require.NoError(t, err)
		require.Len(t, listed, 1)
		require.Len(t, listed[0].Components, 1)
		got := listed[0].Components[0]
		assert.Equal(t, ports.CompressionZstd, got.Compression,
			"the listing dropped the record's compression, so a restore would read a zstd stream as the dump")
		require.NotNil(t, got.LogicalSize, "the listing dropped the record's logical size")
		assert.Equal(t, logicalSize, *got.LogicalSize)

		back := filepath.Join(t.TempDir(), "fetched")
		require.NoError(t, target.Fetch(ctx, remote, back))
		assertSameTree(t, local, back)
	})

	t.Run("list reports the manifest of every backup, newest first", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		for _, id := range []string{"20260101T000000Z", "20260103T000000Z", "20260102T000000Z"} {
			local := writeBackup(t, id, map[string]string{"database.sql.age": "data " + id})
			_, err := target.Push(ctx, ref, local, id)
			require.NoError(t, err)
		}

		manifests, err := target.List(ctx, ref)
		require.NoError(t, err)
		require.Len(t, manifests, 3)

		ids := []string{manifests[0].ID, manifests[1].ID, manifests[2].ID}
		assert.Equal(t, []string{"20260103T000000Z", "20260102T000000Z", "20260101T000000Z"}, ids,
			"newest first, because that is the order `backup list` prints and the "+
				"order retention walks")

		// The manifest is what makes a listing useful without a key: an
		// operator staring at a bucket has to be able to tell which
		// backup is which.
		assert.NotEmpty(t, manifests[0].Product)
		assert.False(t, manifests[0].CreatedAt.IsZero())
	})

	t.Run("pushing the same backup twice leaves one copy", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{"database.sql.age": "data"})

		_, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)
		_, err = target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err, "a re-push is the documented remedy for a push that failed halfway")

		manifests, err := target.List(ctx, ref)
		require.NoError(t, err)
		assert.Len(t, manifests, 1,
			"a second copy under a second name would make retention count wrong, and "+
				"retention deciding what to delete on a wrong count is how the last "+
				"good backup goes")
	})

	t.Run("a manifest naming a component outside the backup is not pushed", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref

		// Only half the story: this is the push side. Where a *fetch*
		// writes is decided by a manifest already on the target, which
		// this suite cannot plant through the port -- that guard is
		// tested directly in the blob package, and end to end against
		// localdir.
		local := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age": "ciphertext",
		})
		rewriteComponentPath(t, local, "database.sql.age", "../../escaped.age")

		_, err := target.Push(context.Background(), ref, local, "20260101T000000Z")
		require.Error(t, err, "a backup naming a component outside itself was pushed")
	})

	t.Run("verify reads the backup back and checks it", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age":   "ciphertext",
			"nested/artifact.gz": "more ciphertext",
		})
		remote, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)

		require.NoError(t, target.Verify(ctx, remote),
			"a backup that was just pushed must verify against its own manifest")

		// Verifying something that is not there is not-found rather than a
		// pass: a scheduled verification that reports success against an
		// empty target is worse than one that does not run.
		err = target.Verify(ctx, ports.RemoteRef{Target: ref, ID: "20991231T235959Z"})
		require.Error(t, err)
		assert.True(t, errors.Is(err, domain.ErrNotFound), "got: %v", err)
	})

	t.Run("a manifest naming a component that was never uploaded is refused", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age": "ciphertext",
		})
		remote, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)

		// Pushing a second backup under the same id, with a manifest naming
		// a component that was never uploaded, is the shape a partially
		// deleted or partially rotted backup has.
		damaged := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age": "ciphertext",
			"absent.age":       "this one is removed before the push",
		})
		require.NoError(t, os.Remove(filepath.Join(damaged, "absent.age")))
		// Push refuses it outright, which is the first line of defence.
		_, err = target.Push(ctx, ref, damaged, "20260101T000000Z")
		require.Error(t, err, "a backup naming a component that is not there was pushed")

		// And the good one still verifies, so the failed push did not
		// damage what was already there.
		require.NoError(t, target.Verify(ctx, remote))
	})

	t.Run("removing one backup leaves the others", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		for _, id := range []string{"20260101T000000Z", "20260102T000000Z"} {
			local := writeBackup(t, id, map[string]string{"database.sql.age": "data " + id})
			_, err := target.Push(ctx, ref, local, id)
			require.NoError(t, err)
		}

		require.NoError(t, target.Remove(ctx,
			ports.RemoteRef{Target: ref, ID: "20260101T000000Z"}))

		manifests, err := target.List(ctx, ref)
		require.NoError(t, err)
		require.Len(t, manifests, 1,
			"retention removes one backup at a time; a Remove that took its "+
				"neighbours with it would empty a target on the first prune")
		assert.Equal(t, "20260102T000000Z", manifests[0].ID)

		// And what survived is still whole, not just still listed.
		back := filepath.Join(t.TempDir(), "fetched")
		require.NoError(t, target.Fetch(ctx,
			ports.RemoteRef{Target: ref, ID: "20260102T000000Z"}, back))
	})

	t.Run("removing a backup does not take a neighbour whose id shares its prefix", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		// Ids this manager writes are fixed-length timestamps, so this
		// cannot arise from its own output. It can arise from a manifest
		// on the target -- which is a file this manager may not have
		// written, and which is what Remove is driven by. A listing
		// prefix is a string match, not a path one.
		// writeBackup always stamps the manifest with a parseable timestamp
		// id, while Push stores under `id` -- so the `-copy` variant is a
		// backup whose stored name differs from its recorded one, which is
		// exactly the shape a hand-placed backup has.
		for _, id := range []string{"20260101T000000Z", "20260101T000000Z-copy"} {
			local := writeBackup(t, "20260101T000000Z", map[string]string{"database.sql.age": id})
			_, err := target.Push(ctx, ref, local, id)
			require.NoError(t, err)
		}

		require.NoError(t, target.Remove(ctx,
			ports.RemoteRef{Target: ref, ID: "20260101T000000Z"}))

		back := filepath.Join(t.TempDir(), "fetched")
		require.NoError(t, target.Fetch(ctx,
			ports.RemoteRef{Target: ref, ID: "20260101T000000Z-copy"}, back),
			"removing one backup deleted a component of another whose id merely "+
				"started with the same characters")
	})

	t.Run("remove deletes a backup and is safe to repeat", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{
			"database.sql.age":   "data",
			"nested/artifact.gz": "more data",
		})
		remote, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)

		require.NoError(t, target.Remove(ctx, remote))
		require.NoError(t, target.Remove(ctx, remote),
			"removal is retried after a partial failure, so removing what is already "+
				"gone must succeed rather than fail the retention pass")

		manifests, err := target.List(ctx, ref)
		require.NoError(t, err)
		assert.Empty(t, manifests)
	})

	t.Run("fetching a backup that is not there is not found", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref

		err := target.Fetch(context.Background(),
			ports.RemoteRef{Target: ref, ID: "20991231T235959Z"},
			filepath.Join(t.TempDir(), "nothing"))
		require.Error(t, err, "a fetch of nothing must be an error, not an empty success")
		assert.True(t, errors.Is(err, domain.ErrNotFound),
			"the refusal must be not-found, so a caller can tell it from an "+
				"unreachable target: one means look somewhere else, the other "+
				"means fix the network. got: %v", err)
	})

	t.Run("pushing something that is not a backup is refused", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref

		// A directory with no manifest. Pushing it would put something
		// on the target that List cannot describe and restore cannot
		// use.
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "stray.txt"), []byte("x"), 0o600))

		_, err := target.Push(context.Background(), ref, dir, "20260101T000000Z")
		require.Error(t, err)
	})

	t.Run("only what the manifest names is pushed", func(t *testing.T) {
		h := newTarget(t)
		target, ref := h.Target, h.Ref
		ctx := context.Background()

		local := writeBackup(t, "20260101T000000Z", map[string]string{"database.sql.age": "ciphertext"})

		// An interrupted restore leaves exactly this: a staging
		// directory of *decrypted* components beside the encrypted ones.
		// A push that copied everything it found would carry a plaintext
		// database dump to a second machine, which is the one thing
		// encrypting backups was for.
		staging := filepath.Join(local, ".restore-abc123")
		require.NoError(t, os.MkdirAll(staging, 0o700))
		require.NoError(t, os.WriteFile(filepath.Join(staging, "database.sql"),
			[]byte("PLAINTEXT DUMP"), 0o600))

		_, err := target.Push(ctx, ref, local, "20260101T000000Z")
		require.NoError(t, err)

		// Asserted against the target itself rather than against a fetch.
		// Fetch is manifest-driven too, so it would bring back exactly the
		// components whatever Push uploaded -- and the plaintext would sit
		// on the target unnoticed by any test that only round-trips.
		keys := h.Keys()
		require.NotEmpty(t, keys, "the harness reported nothing on the target after a push")
		for _, key := range keys {
			assert.NotContains(t, key, ".restore-",
				"a plaintext dump left by an interrupted restore reached the target: %s", key)
			assert.False(t, strings.HasSuffix(key, "database.sql"),
				"an unencrypted component reached the target: %s", key)
		}
	})

	runObjectStoreCases(t, newTarget)
}

// runObjectStoreCases holds every transport to the ports.ObjectStore half.
//
// Part of this suite rather than a suite of its own, because it is the same
// three adapters answering about the same medium -- and because a rule enforced
// on two of three transports is a rule that holds or not depending on which one
// an operator happened to configure. Attestations go through here, so a
// transport that got this wrong would lose an audit record on exactly the
// installations that keep their backups furthest away.
func runObjectStoreCases(t *testing.T, newTarget BackupTargetFactory) {
	t.Helper()

	objects := func(t *testing.T) (ports.ObjectStore, BackupTargetHarness) {
		t.Helper()
		h := newTarget(t)
		store, ok := h.Target.(ports.ObjectStore)
		require.True(t, ok,
			"this transport cannot hold anything but backups, so attestations "+
				"pushed to it would be silently dropped")
		return store, h
	}

	t.Run("an object round-trips and can be listed", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		body := []byte(`{"_type":"https://in-toto.io/Statement/v1"}`)
		require.NoError(t, store.PutObject(ctx, h.Ref, "attestations/op_01.json", body))

		keys, err := store.ObjectKeys(ctx, h.Ref, "attestations")
		require.NoError(t, err)
		assert.Contains(t, keys, "attestations/op_01.json")
	})

	t.Run("a prefix that was never written lists nothing rather than failing", func(t *testing.T) {
		store, h := objects(t)

		// The state every installation is in before its first push, and
		// the state `doctor` asks about -- so an error here would put a
		// finding on every machine that has never pushed one.
		keys, err := store.ObjectKeys(context.Background(), h.Ref, "attestations")
		require.NoError(t, err)
		assert.Empty(t, keys)
	})

	t.Run("re-writing an object replaces it rather than duplicating it", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// `attest push` is meant to be safe from cron, which means
		// idempotent: a transport that appended a copy per run would
		// grow the target without bound.
		require.NoError(t, store.PutObject(ctx, h.Ref, "attestations/op_01.json", []byte("first")))
		require.NoError(t, store.PutObject(ctx, h.Ref, "attestations/op_01.json", []byte("second")))

		keys, err := store.ObjectKeys(ctx, h.Ref, "attestations")
		require.NoError(t, err)
		assert.Len(t, keys, 1)
	})

	t.Run("an object cannot be written outside the target", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// Keys are built from filenames read off a directory an operator
		// can put anything in, so a name that climbs out must not decide
		// what a push overwrites on the far side.
		for _, key := range []string{
			"../escaped.json",
			"attestations/../../escaped.json",
			"/etc/escaped.json",
			"",
		} {
			assert.Error(t, store.PutObject(ctx, h.Ref, key, []byte("x")),
				"%q was accepted as an object key", key)
		}
	})

	t.Run("a deleted object is absent, and deleting it again is not an error", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// A prune keeps the newest few desired-state pairs and removes
		// the rest (RFC 0057 decision 26), and one that stopped part way
		// is run again over objects it already removed.
		key, kept := "state/demo/inst/1.age", "state/demo/inst/2.age"
		require.NoError(t, store.PutObject(ctx, h.Ref, key, []byte("one")))
		require.NoError(t, store.PutObject(ctx, h.Ref, kept, []byte("two")))
		require.NoError(t, store.DeleteObject(ctx, h.Ref, key))

		_, err := store.GetObject(ctx, h.Ref, key)
		assert.ErrorIs(t, err, fs.ErrNotExist)
		keys, err := store.ObjectKeys(ctx, h.Ref, "state")
		require.NoError(t, err)
		assert.Equal(t, []string{kept}, keys, "a delete removed more, or less, than its key")
		assert.NoError(t, store.DeleteObject(ctx, h.Ref, key), "deleting an absent object was an error")
	})

	t.Run("an object cannot be deleted from outside the target", func(t *testing.T) {
		store, h := objects(t)
		for _, key := range []string{"../escaped.json", "state/../../escaped.json", "/etc/escaped.json", ""} {
			assert.Error(t, store.DeleteObject(context.Background(), h.Ref, key),
				"%q was accepted as an object key", key)
		}
	})

	t.Run("objects deleted together are absent, and an unsafe key stops the rest", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// The remote attestation prune removes a target's oldest
		// statements in batches (#701), absent keys among them when a
		// prune that stopped part way is run again.
		const dir = "attestations/demo/inst/"
		kept := dir + "3.json"
		for _, key := range []string{dir + "1.json.minisig", dir + "1.json", kept} {
			require.NoError(t, store.PutObject(ctx, h.Ref, key, []byte("x")))
		}
		n, err := store.DeleteObjects(ctx, h.Ref, []string{dir + "1.json.minisig", dir + "1.json", dir + "2.json"})
		require.NoError(t, err)
		assert.Equal(t, 3, n, "a delete did not count every key removed")
		keys, err := store.ObjectKeys(ctx, h.Ref, "attestations")
		require.NoError(t, err)
		assert.Equal(t, []string{kept}, keys, "a delete removed more, or less, than its keys")

		n, err = store.DeleteObjects(ctx, h.Ref, []string{kept, "../escaped.json", dir + "4.json"})
		assert.Error(t, err, "an unsafe key was accepted")
		assert.Equal(t, 1, n, "the count does not name the key that failed")
		keys, err = store.ObjectKeys(ctx, h.Ref, "attestations")
		require.NoError(t, err)
		assert.Empty(t, keys, "the key before the unsafe one was not removed")
	})

	t.Run("an object reads back byte for byte", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// A fleet row is verified before it is parsed, against a
		// detached signature over the bytes as published. A transport
		// that re-encoded on the way through -- a newline translation,
		// a trailing byte -- would break every signature it carried
		// while every other test still passed.
		body := []byte("{\"schema\":1}\r\n\x00trailing")
		require.NoError(t, store.PutObject(ctx, h.Ref, "fleet/demo/inst/status.json", body))

		got, err := store.GetObject(ctx, h.Ref, "fleet/demo/inst/status.json")
		require.NoError(t, err)
		assert.Equal(t, body, got)
	})

	t.Run("an object under a prefix that was never written is an absence too", func(t *testing.T) {
		store, h := objects(t)

		// The narrower case the test below leaves open: not a missing key
		// under a directory that exists, but a whole namespace nothing has
		// ever created. `fleet publish` reads before it writes, so this is
		// the very first thing every publisher does against a fresh target
		// -- and a transport reporting it as unreachable would make the
		// most ordinary run in the feature's life look like a fault.
		_, err := store.GetObject(context.Background(), h.Ref,
			"never/written/at/all/status.json")
		require.Error(t, err)
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("an object that is not there is an absence, not a fault", func(t *testing.T) {
		store, h := objects(t)

		// The distinction the port promises and every reader depends
		// on. `fleet ls` reports an installation whose row has never
		// been written differently from a bucket it cannot reach, and
		// the publisher's read-before-write treats the first as "go
		// ahead" and the second as "say so" -- so a transport that
		// flattened them would make the first publish to a new target
		// look like a target that had gone away.
		_, err := store.GetObject(context.Background(), h.Ref, "fleet/demo/inst/status.json")
		require.Error(t, err)
		assert.ErrorIs(t, err, fs.ErrNotExist)
	})

	t.Run("an object cannot be read from outside the target", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		// Wider input than PutObject's: `fleet ls` builds the keys it
		// reads from a listing of a bucket several machines write to,
		// so the names reaching this call are chosen by whoever can
		// write there.
		for _, key := range []string{
			"../escaped.json",
			"fleet/../../escaped.json",
			"/etc/escaped.json",
			"",
		} {
			_, err := store.GetObject(ctx, h.Ref, key)
			assert.Error(t, err, "%q was accepted as an object key", key)
		}
	})

	t.Run("an object larger than the bound is refused rather than truncated", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		oversized := bytes.Repeat([]byte("x"), ports.MaxObjectBytes+1)
		require.NoError(t, store.PutObject(ctx, h.Ref, "fleet/demo/inst/status.json", oversized))

		// Truncating would hand back bytes that parse as far as they
		// go and then fail a signature check, which reads to an
		// operator as tampering rather than as a target somebody else
		// is writing to.
		_, err := store.GetObject(ctx, h.Ref, "fleet/demo/inst/status.json")
		require.Error(t, err)
		assert.NotErrorIs(t, err, fs.ErrNotExist,
			"an oversized object was reported as an absent one")
		// Told apart from a failed read: a publisher pruning a prefix
		// others write to removes such an object rather than stopping.
		assert.ErrorIs(t, err, ports.ErrObjectTooLarge)
	})

	t.Run("objects are invisible to the backup listing", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		require.NoError(t, store.PutObject(ctx, h.Ref, "attestations/op_01.json", []byte("{}")))

		// The property RFC 0025 decision 5 wanted, asserted rather than
		// assumed: an attestation is not a backup, so `backup list` must
		// not offer it, `restore` must not be able to pick it, and
		// retention must not count it towards a policy that then prunes
		// a real one.
		manifests, err := h.Target.List(ctx, h.Ref)
		require.NoError(t, err)
		assert.Empty(t, manifests,
			"an attestation appeared in the backup listing")
	})

	// RFC 0082 P1 reads one listing of `attestations` on a target not
	// marked prefix-only, and finds in it both a statement an older
	// manager pushed flat and one under the installation's prefix, two
	// levels further down. A transport that listed one level would hide
	// every statement this manager pushes, and each would be sent again
	// on every `attest push`.
	t.Run("a listing holds every key below its prefix, however deep", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		flat, own := "attestations/op_01.json", "attestations/demo/inst_X/op_02.json"
		for _, key := range []string{flat, own} {
			require.NoError(t, store.PutObject(ctx, h.Ref, key, []byte("{}")))
		}
		keys, err := store.ObjectKeys(ctx, h.Ref, domain.AttestationsPrefix)
		require.NoError(t, err)
		assert.Contains(t, keys, flat)
		assert.Contains(t, keys, own, "a key two levels below the prefix was not listed")
	})

	// On a prefix-only target the installation's prefix is listed without
	// its slash, which is what a credential limited to it may ask for.
	// Every transport matches that as a string, so a neighbour whose id
	// starts with this one's characters comes back too; what the reader
	// relies on is that everything below the slashed prefix is this
	// installation's, and that nothing of it is missing.
	t.Run("a prefix listed without its slash holds everything below it", func(t *testing.T) {
		store, h := objects(t)
		ctx := context.Background()

		prefix, err := domain.AttestationPrefix("demo", "inst_X")
		require.NoError(t, err)
		own := []string{prefix + "/op_01.json", prefix + "/op_01.json.minisig"}
		for _, key := range append([]string{
			"attestations/demo/inst_X2/op_01.json", "attestations/op_01.json",
		}, own...) {
			require.NoError(t, store.PutObject(ctx, h.Ref, key, []byte("{}")))
		}

		keys, err := store.ObjectKeys(ctx, h.Ref, prefix)
		require.NoError(t, err)
		var below []string
		for _, key := range keys {
			require.True(t, strings.HasPrefix(key, prefix),
				"%q was listed under %q", key, prefix)
			if strings.HasPrefix(key, prefix+"/") {
				below = append(below, key)
			}
		}
		assert.ElementsMatch(t, own, below)
	})
}

// rewriteComponentPath edits a manifest to name a component somewhere else,
// without moving the file. It is how the suite builds a backup this manager
// would not have written.
func rewriteComponentPath(t *testing.T, dir, from, to string) {
	t.Helper()

	path := filepath.Join(dir, ports.BackupManifestFileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)

	var manifest ports.BackupManifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	for i, c := range manifest.Components {
		if c.Path == from {
			manifest.Components[i].Path = to
		}
	}

	out, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, out, 0o600))
}

// writeBackup builds a backup directory the way hookbackup does: components,
// plus the manifest that names them.
func writeBackup(t *testing.T, id string, files map[string]string) string {
	t.Helper()

	dir := filepath.Join(t.TempDir(), id)
	require.NoError(t, os.MkdirAll(dir, 0o700))

	manifest := ports.BackupManifest{
		SchemaVersion:  2,
		ID:             id,
		InstallationID: "inst_contract",
		Product:        "demo",
		ReleaseVersion: domain.MustParseVersion("1.0.0"),
		CreatedAt:      domain.NewTime(mustParseID(t, id)),
		ManagerVersion: "0.0.0",
		Reason:         "contract",
	}

	for name, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o700))
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))

		manifest.Components = append(manifest.Components, ports.ComponentRecord{
			Component:  ports.ComponentDatabase,
			Path:       name,
			Size:       int64(len(content)),
			Encryption: ports.EncryptionAge,
		})
	}

	data, err := json.MarshalIndent(manifest, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, ports.BackupManifestFileName),
		append(data, '\n'), 0o600))

	return dir
}

func mustParseID(t *testing.T, id string) time.Time {
	t.Helper()
	parsed, err := time.Parse("20060102T150405Z", id)
	require.NoError(t, err)
	return parsed
}

// assertSameTree compares two directories file by file.
//
// Only the files the manifest names are compared, because those are the only
// ones a push carries -- see the "only what the manifest names is pushed" case.
func assertSameTree(t *testing.T, want, got string) {
	t.Helper()

	data, err := os.ReadFile(filepath.Join(want, ports.BackupManifestFileName))
	require.NoError(t, err)
	var manifest ports.BackupManifest
	require.NoError(t, json.Unmarshal(data, &manifest))

	names := []string{ports.BackupManifestFileName}
	for _, c := range manifest.Components {
		names = append(names, c.Path)
	}

	for _, name := range names {
		wantBytes, err := os.ReadFile(filepath.Join(want, filepath.FromSlash(name)))
		require.NoError(t, err)
		gotBytes, err := os.ReadFile(filepath.Join(got, filepath.FromSlash(name)))
		require.NoError(t, err, "%s did not come back from the target", name)
		assert.Equal(t, string(wantBytes), string(gotBytes),
			"%s came back different from what was pushed", name)
	}
}
