// Package contract holds the shared test suites every port implementation
// must pass.
//
// The point is that adding an adapter is a bounded amount of work with a
// bounded amount of risk: implement the interface, pass this suite, register
// the name. A suite that only the fake passes would be worthless, so every
// assertion here is about behaviour the lifecycle layer actually relies on --
// idempotence, permission bits, refusal to lock oneself out.
package contract

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// SecretStoreFactory builds a store for one test, plus a cleanup function.
//
// Each test gets a fresh store: a suite whose cases depend on each other's
// leftovers cannot tell you which case actually broke.
type SecretStoreFactory func(t *testing.T) ports.SecretStore

// RunSecretStoreSuite runs every SecretStore contract test, against a store
// whose machine key is of suite: every recipient a case adds is of that suite
// too, since a set of recipients holds keys of one (RFC 0077 §5.2).
func RunSecretStoreSuite(t *testing.T, suite agecrypt.Suite, newStore SecretStoreFactory) {
	t.Helper()

	// recipient is a fresh key of suite, or of the other one.
	recipient := func(t *testing.T, s agecrypt.Suite) string {
		t.Helper()
		_, public, err := agecrypt.GenerateIdentity(s)
		require.NoError(t, err)
		return public
	}
	other := agecrypt.SuiteHybrid
	if suite == agecrypt.SuiteHybrid {
		other = agecrypt.SuiteX25519
	}

	t.Run("empty store loads without error", func(t *testing.T) {
		store := newStore(t)
		set, err := store.Load(context.Background())
		require.NoError(t, err, "an uninitialised store must load as empty, not error")
		assert.Equal(t, 0, set.Len())
	})

	t.Run("set then load round-trips the value", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "db_password", domain.NewSecret("hunter2-and-then-some")))

		set, err := store.Load(ctx)
		require.NoError(t, err)

		got, ok := set.Get("db_password")
		require.True(t, ok, "the secret must be present after Set")
		assert.Equal(t, "hunter2-and-then-some", got.Reveal())
	})

	t.Run("set refuses an empty value", func(t *testing.T) {
		store := newStore(t)
		err := store.Set(context.Background(), "empty", domain.NewSecret(""))
		require.Error(t, err, "an empty value must be refused; removal is a separate operation")
	})

	t.Run("set overwrites an existing value", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "key", domain.NewSecret("first-value-here")))
		require.NoError(t, store.Set(ctx, "key", domain.NewSecret("second-value-here")))

		set, err := store.Load(ctx)
		require.NoError(t, err)
		got, _ := set.Get("key")
		assert.Equal(t, "second-value-here", got.Reveal())
	})

	t.Run("restore puts back the value and the change time given", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		// A config apply that fails puts a secret back as it was. Through
		// Set it would be stamped now, and doctor would read a credential
		// nobody rotated as freshly rotated.
		was := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
		require.NoError(t, store.Set(ctx, "db_password", domain.NewSecret("the-replacement-value")))
		require.NoError(t, store.Restore(ctx, "db_password", domain.NewSecret("the-original-value"), was))

		set, err := store.Load(ctx)
		require.NoError(t, err)
		got, _ := set.Get("db_password")
		assert.Equal(t, "the-original-value", got.Reveal())
		assert.True(t, was.Equal(lastChanged(t, store, "db_password")),
			"a restored secret carries the change time it was given, %s; this one carries %s",
			was, lastChanged(t, store, "db_password"))
	})

	t.Run("restore refuses an empty value", func(t *testing.T) {
		store := newStore(t)
		err := store.Restore(context.Background(), "empty", domain.NewSecret(""), time.Now())
		require.Error(t, err, "an empty value is a removal, which Remove makes")
	})

	t.Run("remove is idempotent", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "gone", domain.NewSecret("temporary-value")))
		require.NoError(t, store.Remove(ctx, "gone"))

		// Removing an absent secret must not error: the postcondition
		// the caller wanted already holds.
		require.NoError(t, store.Remove(ctx, "gone"),
			"removing an absent secret must be a no-op, not an error")

		set, err := store.Load(ctx)
		require.NoError(t, err)
		assert.False(t, set.Has("gone"))
	})

	t.Run("generate refuses to overwrite without permission", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		spec := ports.GenSpec{Generator: domain.Generator{Kind: domain.GeneratorPassword, Length: 24}}

		require.NoError(t, store.Generate(ctx, "api_key", spec))

		err := store.Generate(ctx, "api_key", spec)
		require.Error(t, err,
			"silently regenerating a live credential is how a product goes down at the next restart")

		spec.Overwrite = true
		require.NoError(t, store.Generate(ctx, "api_key", spec))
	})

	t.Run("generated values are distinct", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		spec := ports.GenSpec{Generator: domain.Generator{Kind: domain.GeneratorPassword, Length: 32}}

		require.NoError(t, store.Generate(ctx, "a", spec))
		require.NoError(t, store.Generate(ctx, "b", spec))

		set, err := store.Load(ctx)
		require.NoError(t, err)
		a, _ := set.Get("a")
		b, _ := set.Get("b")

		assert.NotEqual(t, a.Reveal(), b.Reveal(),
			"two generated secrets sharing a value would mean the generator is not random")
	})

	t.Run("rotate replaces an existing value and refuses a missing one", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		spec := ports.GenSpec{Generator: domain.Generator{Kind: domain.GeneratorPassword, Length: 24}}

		require.NoError(t, store.Generate(ctx, "rotating", spec))

		before, err := store.Load(ctx)
		require.NoError(t, err)
		oldValue, _ := before.Get("rotating")

		require.NoError(t, store.Rotate(ctx, "rotating", spec))

		after, err := store.Load(ctx)
		require.NoError(t, err)
		newValue, _ := after.Get("rotating")

		assert.NotEqual(t, oldValue.Reveal(), newValue.Reveal(), "rotation must change the value")

		require.Error(t, store.Rotate(ctx, "never-existed", spec),
			"rotating a secret that does not exist must fail rather than create one")
	})

	t.Run("concurrent writers lose nothing", func(t *testing.T) {
		// Each write changes the state as a whole. Two at once -- an
		// operator's `secret set` while an update generates the secret its
		// release adds -- must both land, rather than the later save
		// dropping what the earlier one wrote.
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "seed", domain.NewSecret("seed-value")))
		spec := ports.GenSpec{Generator: domain.Generator{Kind: domain.GeneratorPassword, Length: 24}}

		const writers = 6
		names := make([]string, writers)
		errs := make([]error, writers)
		// Released together, so the writes overlap rather than each
		// finishing before the next goroutine is scheduled.
		start := make(chan struct{})
		var wg sync.WaitGroup
		for i := range writers {
			names[i] = fmt.Sprintf("writer_%d", i)
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				if i%2 == 0 {
					errs[i] = store.Set(ctx, names[i], domain.NewSecret("set-"+names[i]))
				} else {
					errs[i] = store.Generate(ctx, names[i], spec)
				}
			}()
		}
		close(start)
		wg.Wait()
		for i, err := range errs {
			require.NoError(t, err, names[i])
		}

		set, err := store.Load(ctx)
		require.NoError(t, err)
		for _, name := range append(names, "seed") {
			assert.True(t, set.Has(name), "%s was written and then lost to a concurrent write", name)
		}
	})

	t.Run("render writes 0400 files inside a 0700 directory", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "db_password", domain.NewSecret("a-real-password")))
		require.NoError(t, store.Set(ctx, "session_key", domain.NewSecret("a-real-session-key")))

		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "db_password", Required: true},
			{Name: "session_key", Required: true},
		}}

		targetDir := filepath.Join(t.TempDir(), "secrets")
		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 2)

		// The permissions are the security property, so they are the
		// assertion. Everything else about rendering is convenience.
		dirInfo, err := os.Stat(targetDir)
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o700), dirInfo.Mode().Perm(),
			"the render directory must be 0700: anything wider exposes every secret in it")

		for _, f := range files {
			info, err := os.Stat(f.Path)
			require.NoError(t, err, "rendered file %s must exist", f.Path)
			assert.Equal(t, os.FileMode(0o400), info.Mode().Perm(),
				"rendered secret %s must be 0400", f.Name)
		}

		content, err := os.ReadFile(filepath.Join(targetDir, "db_password"))
		require.NoError(t, err)
		assert.Equal(t, "a-real-password", string(content))
	})

	// RFC 0032. A process can give a file to its own uid and to any group it
	// belongs to without privilege, so a supplementary group is what makes
	// "the store set the owner" observable outside root: a store that never
	// chowns leaves the file in the primary group. As root, any owner is.
	t.Run("render gives each file to its declared owner, on every render", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		owner, observable := ownerThisProcessCanGive()
		if !observable {
			t.Log("this process is not root and belongs to no second group, so a store " +
				"that ignored owner would pass the assertions below")
		}
		uid, gid := owner.IDs()

		require.NoError(t, store.Set(ctx, "backend_key", domain.NewSecret("first-value")))
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "backend_key", Required: true, Owner: owner},
		}}
		targetDir := filepath.Join(t.TempDir(), "secrets")
		path := filepath.Join(targetDir, "backend_key")

		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assertOwner(t, path, uid, gid)
		assert.Equal(t, [2]int{uid, gid}, [2]int{files[0].UID, files[0].GID},
			"the rendered file reports the owner it was given")

		// A rotation writes a new temp file, which has to be given away
		// again.
		require.NoError(t, store.Set(ctx, "backend_key", domain.NewSecret("second-value")))
		_, err = store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		assertOwner(t, path, uid, gid)

		// A release that drops owner renders the file back to the manager.
		_, err = store.Render(ctx, targetDir, domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "backend_key", Required: true},
		}})
		require.NoError(t, err)
		assertOwner(t, path, os.Geteuid(), os.Getegid())
	})

	// Compose mounts each file into the containers that read it, and through
	// Docker Desktop's file sharing a container no longer finds a file the
	// host replaced, until it restarts (.telltale/logs/macos-host.md,
	// 2026-11-19T05:55:52Z). Every apply renders, and most change nothing.
	t.Run("a render that changes nothing leaves each file in place", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "db_password", domain.NewSecret("a-value")))
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "db_password", Required: true},
		}}
		targetDir := filepath.Join(t.TempDir(), "secrets")
		path := filepath.Join(targetDir, "db_password")
		render := func() os.FileInfo {
			t.Helper()
			_, err := store.Render(ctx, targetDir, schema)
			require.NoError(t, err)
			info, err := os.Lstat(path)
			require.NoError(t, err)
			return info
		}

		first := render()
		assert.True(t, os.SameFile(first, render()),
			"a render that changed nothing replaced the file, which a container on a Mac then no longer finds")

		// A file that differs from the store, in its value or its mode, is
		// written again. Its owner is the case above.
		require.NoError(t, os.Chmod(path, 0o600))
		require.NoError(t, os.WriteFile(path, []byte("edited by hand"), 0o600))
		require.NoError(t, os.Chmod(path, 0o400))
		render()
		content, err := os.ReadFile(path)
		require.NoError(t, err)
		assert.Equal(t, "a-value", string(content), "a file edited by hand was left as it was")

		require.NoError(t, os.Chmod(path, 0o444))
		assert.Equal(t, os.FileMode(0o400), render().Mode().Perm(), "a file made 0444 was left so")
	})

	t.Run("render refuses an owner it cannot give the file to", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("root can give a file to anyone")
		}
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "backend_key", domain.NewSecret("a-value")))

		other := uint32(65532)
		if os.Geteuid() == int(other) {
			other++
		}
		targetDir := filepath.Join(t.TempDir(), "secrets")
		_, err := store.Render(ctx, targetDir, domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "backend_key", Required: true, Owner: domain.SecretOwner{UID: other, Set: true}},
		}})
		require.Error(t, err, "a file the manager kept would render and be refused inside the container")
		assert.Equal(t, domain.ExitSecrets, domain.ExitCode(err))
		assert.Contains(t, err.Error(), `"backend_key"`)
		assert.NoFileExists(t, filepath.Join(targetDir, "backend_key"),
			"no file exists at the final name with the wrong owner")
	})

	t.Run("render prunes files no declaration backs", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		targetDir := filepath.Join(t.TempDir(), "secrets")

		require.NoError(t, store.Set(ctx, "kept", domain.NewSecret("still-needed-value")))
		require.NoError(t, store.Set(ctx, "dropped", domain.NewSecret("no-longer-needed")))

		full := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "kept", Required: true},
			{Name: "dropped", Required: true},
		}}
		_, err := store.Render(ctx, targetDir, full)
		require.NoError(t, err)
		require.FileExists(t, filepath.Join(targetDir, "dropped"))

		// The release drops a secret. Its rendered file must go with
		// it: a stale credential on disk with nobody responsible for
		// rotating it is a leak waiting to happen.
		reduced := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "kept", Required: true},
		}}
		_, err = store.Render(ctx, targetDir, reduced)
		require.NoError(t, err)

		assert.NoFileExists(t, filepath.Join(targetDir, "dropped"),
			"a secret file with no backing declaration must be pruned")
		assert.FileExists(t, filepath.Join(targetDir, "kept"))
	})

	t.Run("render fails when a required secret is missing", func(t *testing.T) {
		store := newStore(t)
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "absolutely_required", Required: true},
		}}

		_, err := store.Render(context.Background(), filepath.Join(t.TempDir(), "s"), schema)
		require.Error(t, err, "a missing required secret must fail before anything starts")
		assert.Equal(t, domain.ExitSecrets, domain.ExitCode(err),
			"the error must map to the secrets exit code")
	})

	// An unset optional secret is an empty file, 0400 like every other, so a
	// service that mounts it starts and reads "not set" from an empty file
	// rather than a generated placeholder (#318).
	t.Run("render writes an unset optional secret as an empty file", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "present", domain.NewSecret("a-present-value")))

		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "present", Required: true},
			{Name: "absent", Required: false},
		}}

		targetDir := filepath.Join(t.TempDir(), "secrets")
		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 2, "an unset optional secret rendered no file")

		var absent ports.RenderedFile
		for _, f := range files {
			if f.Name == "absent" {
				absent = f
			}
		}
		require.Equal(t, "absent", absent.Name)
		assert.Zero(t, absent.Size)
		assert.Equal(t, uint32(0o400), absent.Mode)

		info, err := os.Stat(filepath.Join(targetDir, "absent"))
		require.NoError(t, err)
		assert.Zero(t, info.Size(), "the file holds something for a secret that is not set")
		assert.Equal(t, os.FileMode(0o400), info.Mode().Perm())

		// Set later, the same file takes the value; removed, it is empty
		// again rather than gone.
		require.NoError(t, store.Set(ctx, "absent", domain.NewSecret("now-set")))
		_, err = store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		data, err := os.ReadFile(filepath.Join(targetDir, "absent"))
		require.NoError(t, err)
		assert.Equal(t, "now-set", string(data))

		require.NoError(t, store.Remove(ctx, "absent"))
		_, err = store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		info, err = os.Stat(filepath.Join(targetDir, "absent"))
		require.NoError(t, err, "a removed optional secret's file was pruned rather than emptied")
		assert.Zero(t, info.Size())
	})

	t.Run("metadata never carries values", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		const value = "a-very-distinctive-secret-value"
		require.NoError(t, store.Set(ctx, "watched", domain.NewSecret(value)))

		metadata, err := store.Metadata(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, metadata)

		for _, m := range metadata {
			assert.NotContains(t, m.Fingerprint, value,
				"a fingerprint that contains the value is not a fingerprint")
			assert.NotEmpty(t, m.Fingerprint, "every secret needs a fingerprint to be comparable")
		}
	})

	t.Run("refuses to remove the machine recipient", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		recipients, err := store.Recipients(ctx)
		require.NoError(t, err)
		require.NotEmpty(t, recipients, "an initialised store must have at least one recipient")

		var machine ports.Recipient
		for _, r := range recipients {
			if r.Kind == ports.RecipientMachine {
				machine = r
			}
		}
		require.NotEmpty(t, machine.PublicKey, "the machine's own key must be identifiable")

		err = store.RemoveRecipient(ctx, machine)
		require.Error(t, err,
			"removing the machine's own key would lock the manager out of its own state")
	})

	t.Run("refuses to remove the last recipient", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		recipients, err := store.Recipients(ctx)
		require.NoError(t, err)

		// Remove everything removable; the machine key and the last one
		// must both survive.
		for _, r := range recipients {
			_ = store.RemoveRecipient(ctx, r)
		}

		remaining, err := store.Recipients(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, remaining,
			"the secret state must never become undecryptable through recipient removal")
	})

	t.Run("adding a recipient twice is a no-op", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		recipient := ports.Recipient{
			PublicKey: recipient(t, suite),
			Kind:      ports.RecipientRecovery,
		}

		require.NoError(t, store.AddRecipient(ctx, recipient))
		before, err := store.Recipients(ctx)
		require.NoError(t, err)

		require.NoError(t, store.AddRecipient(ctx, recipient),
			"re-adding an existing recipient must be idempotent")

		after, err := store.Recipients(ctx)
		require.NoError(t, err)
		assert.Len(t, after, len(before), "the recipient must not be duplicated")
	})

	t.Run("a recipient added before the first secret joins the machine's key", func(t *testing.T) {
		// `init` adds the offline recovery key whether or not the release
		// gave it a secret to write. On state that does not exist yet the
		// key has to join the machine's rather than replace it, and still
		// be there once the first secret is written.
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.AddRecipient(ctx, ports.Recipient{
			PublicKey: recipient(t, suite),
			Kind:      ports.RecipientRecovery,
		}))
		require.NoError(t, store.Set(ctx, "first", domain.NewSecret("a-value-to-encrypt")))

		set, err := store.Load(ctx)
		require.NoError(t, err, "the machine can no longer read its own state")
		assert.True(t, set.Has("first"))

		recipients, err := store.Recipients(ctx)
		require.NoError(t, err)
		kinds := map[ports.RecipientKind]bool{}
		for _, r := range recipients {
			kinds[r.Kind] = true
		}
		assert.True(t, kinds[ports.RecipientMachine], "the machine's own key is not a recipient")
		assert.True(t, kinds[ports.RecipientRecovery], "the recovery key did not survive the first write")
	})

	// ReencryptFor is the method recovery is built on. These cases assert
	// the recipient *set* it produces; that the named keys can actually
	// decrypt afterwards is a question about cryptography, which a fake
	// cannot answer, and is asserted end to end against real age keys by
	// TestRecoveryRebuildsAMachineFromAnOfflineKey in test/suite.

	t.Run("reencrypt replaces the recipient set exactly", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()

		require.NoError(t, store.Set(ctx, "kept", domain.NewSecret("a-value-to-encrypt")))

		machine, err := store.EnsureIdentity(ctx, string(suite))
		require.NoError(t, err)

		// Two keys the store has never seen, so a set that merely
		// merged would be visibly larger than one that replaced.
		require.NoError(t, store.AddRecipient(ctx, ports.Recipient{
			PublicKey: recipient(t, suite),
			Kind:      ports.RecipientOperator,
		}))

		recovery := ports.Recipient{
			PublicKey: recipient(t, suite),
			Kind:      ports.RecipientRecovery,
			Comment:   "offline key",
		}
		require.NoError(t, store.ReencryptFor(ctx, []ports.Recipient{
			{PublicKey: machine, Kind: ports.RecipientMachine},
			recovery,
		}))

		after, err := store.Recipients(ctx)
		require.NoError(t, err)

		keys := make([]string, 0, len(after))
		for _, r := range after {
			keys = append(keys, r.PublicKey)
		}
		assert.ElementsMatch(t, []string{machine, recovery.PublicKey}, keys,
			"ReencryptFor replaces the set; a recipient absent from the list must lose access")

		// The state must still be readable by the machine, which is in
		// the new set. A re-encryption that lost the values would be a
		// far worse bug than one that kept the wrong recipients.
		set, err := store.Load(ctx)
		require.NoError(t, err)
		got, ok := set.Get("kept")
		require.True(t, ok, "re-encryption must preserve the values")
		assert.Equal(t, "a-value-to-encrypt", got.Reveal())
	})

	t.Run("reencrypt refuses an empty recipient set", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		err := store.ReencryptFor(ctx, nil)
		require.Error(t, err,
			"an empty recipient set would make the state permanently undecryptable")

		after, err := store.Recipients(ctx)
		require.NoError(t, err)
		assert.NotEmpty(t, after, "a refused re-encryption must leave the recipients untouched")
	})

	t.Run("reencrypt refuses a malformed key before writing anything", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		before, err := store.Recipients(ctx)
		require.NoError(t, err)

		machine, err := store.EnsureIdentity(ctx, string(suite))
		require.NoError(t, err)

		err = store.ReencryptFor(ctx, []ports.Recipient{
			{PublicKey: machine, Kind: ports.RecipientMachine},
			{PublicKey: "not-an-age-key", Kind: ports.RecipientOperator},
		})
		require.Error(t, err, "a malformed recipient must be caught before the state is rewritten")

		after, err := store.Recipients(ctx)
		require.NoError(t, err)
		assert.Len(t, after, len(before),
			"a validation failure must not partially apply the new recipient set")
	})

	t.Run("the header names the machine's whole key, as the machine's", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))
		machine, err := store.EnsureIdentity(ctx, string(suite))
		require.NoError(t, err)
		_, got, err := agecrypt.ParseRecipient(machine)
		require.NoError(t, err)
		require.Equal(t, suite, got, "the store's machine key is not of the suite under test")

		recipients, err := store.Recipients(ctx)
		require.NoError(t, err)
		require.Len(t, recipients, 1)
		assert.Equal(t, machine, recipients[0].PublicKey, "the key was not read back whole")
		assert.Equal(t, ports.RecipientMachine, recipients[0].Kind)
	})

	t.Run("a key of the other suite is refused, and nothing is written", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "kept", domain.NewSecret("a-value-to-encrypt")))
		machine, err := store.EnsureIdentity(ctx, string(suite))
		require.NoError(t, err)
		before, err := store.Recipients(ctx)
		require.NoError(t, err)
		stranger := ports.Recipient{PublicKey: recipient(t, other), Kind: ports.RecipientRecovery}

		err = store.AddRecipient(ctx, stranger)
		require.ErrorIs(t, err, agecrypt.ErrMixedSuites, "adding a key of the other suite")
		err = store.ReencryptFor(ctx, []ports.Recipient{{PublicKey: machine, Kind: ports.RecipientMachine}, stranger})
		require.ErrorIs(t, err, agecrypt.ErrMixedSuites, "re-encrypting for both suites")

		after, err := store.Recipients(ctx)
		require.NoError(t, err)
		assert.Equal(t, before, after, "a refused set changed the recipients")
		set, err := store.Load(ctx)
		require.NoError(t, err)
		got, ok := set.Get("kept")
		require.True(t, ok)
		assert.Equal(t, "a-value-to-encrypt", got.Reveal())
	})

	t.Run("reencrypt may drop the machine key, unlike RemoveRecipient", func(t *testing.T) {
		store := newStore(t)
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "anything", domain.NewSecret("a-value-to-encrypt")))

		machine, err := store.EnsureIdentity(ctx, string(suite))
		require.NoError(t, err)

		// This is the asymmetry the method exists for: rebuilding a
		// machine means encrypting for keys that do not include the one
		// belonging to the host that is gone.
		recovery := ports.Recipient{
			PublicKey: recipient(t, suite),
			Kind:      ports.RecipientRecovery,
		}
		require.NoError(t, store.ReencryptFor(ctx, []ports.Recipient{recovery}),
			"recovery must be able to drop a machine key whose host no longer exists")

		after, err := store.Recipients(ctx)
		require.NoError(t, err)
		for _, r := range after {
			assert.NotEqual(t, machine, r.PublicKey,
				"the old machine key must be gone from the recipient set")
		}
	})
}

// OwnedSecretStoreFactory builds a store given a render owner, as the real one
// takes WithRenderOwner.
type OwnedSecretStoreFactory func(t *testing.T, owner func() (uid, gid int, err error)) ports.SecretStore

// RunRenderOwnerSuite is the contract of a store rendering for an engine that
// reads the host as one user (RFC 0055 decisions 17 and 19): that user gets
// every file and the directory, each declared owner set aside, and is asked
// at every render.
func RunRenderOwnerSuite(t *testing.T, newStore OwnedSecretStoreFactory) {
	t.Helper()

	t.Run("a render owner gets every file and the directory, whatever each declares", func(t *testing.T) {
		owner, observable := ownerThisProcessCanGive()
		if !observable {
			t.Log("this process is not root and belongs to no second group, so a store " +
				"that ignored the render owner would pass the group half of the assertions below")
		}
		uid, gid := owner.IDs()
		asked := 0
		store := newStore(t, func() (int, int, error) {
			asked++
			return uid, gid, nil
		})
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "backend_key", domain.NewSecret("a-value")))
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("another")))

		// A declared owner this process cannot give a file to, which a
		// store that honoured it would be refused (the case above).
		other := uint32(65532)
		if uid == int(other) {
			other++
		}
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "backend_key", Required: true, Owner: domain.SecretOwner{UID: other, Set: true}},
			{Name: "plain", Required: true},
		}}
		targetDir := filepath.Join(t.TempDir(), "secrets")

		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 2)
		assertOwner(t, targetDir, uid, gid)
		for _, f := range files {
			assertOwner(t, f.Path, uid, gid)
			assert.Equal(t, [2]int{uid, gid}, [2]int{f.UID, f.GID}, f.Name)
		}

		_, err = store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		assert.Equal(t, 2, asked, "the owner was not asked at every render")
	})

	// A runtime with no engine answers -1, -1: nothing is given away, and
	// each file is what it would be with no render owner (RFC 0074
	// decision 15).
	t.Run("a render owner of -1 gives nothing away", func(t *testing.T) {
		store := newStore(t, func() (int, int, error) { return -1, -1, nil })
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("a-value")))
		targetDir := filepath.Join(t.TempDir(), "secrets")

		files, err := store.Render(ctx, targetDir, domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "plain", Required: true},
		}})
		require.NoError(t, err)
		require.Len(t, files, 1)
		uid, gid := os.Getuid(), os.Getgid()
		assertOwner(t, targetDir, uid, gid)
		assertOwner(t, files[0].Path, uid, gid)
	})

	t.Run("a render owner that cannot be read refuses before anything is written", func(t *testing.T) {
		store := newStore(t, func() (int, int, error) {
			return 0, 0, domain.RuntimeError(nil, "no engine socket")
		})
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("a-value")))
		targetDir := filepath.Join(t.TempDir(), "secrets")

		_, err := store.Render(ctx, targetDir, domain.SecretSchema{Secrets: []domain.SecretDeclaration{
			{Name: "plain", Required: true},
		}})
		require.ErrorContains(t, err, "no engine socket")
		assert.NoDirExists(t, targetDir)
	})
}

// ModedSecretStoreFactory builds a store given a render directory mode, as the
// real one takes WithRenderDirMode.
type ModedSecretStoreFactory func(t *testing.T, mode func() fs.FileMode) ports.SecretStore

// RunRenderDirModeSuite is the contract of a store rendering for a runtime
// whose services open their files on the host, each as its own user
// (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15 attempt 2): the directory takes the mode
// asked at every render, and each file stays 0400.
func RunRenderDirModeSuite(t *testing.T, newStore ModedSecretStoreFactory) {
	t.Helper()

	t.Run("the directory takes the mode asked at every render", func(t *testing.T) {
		mode := fs.FileMode(0o711)
		store := newStore(t, func() fs.FileMode { return mode })
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("a-value")))
		targetDir := filepath.Join(t.TempDir(), "secrets")
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{{Name: "plain", Required: true}}}

		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assertMode(t, targetDir, 0o711)
		assertMode(t, files[0].Path, 0o400)

		mode = 0o700
		files, err = store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 1)
		assertMode(t, targetDir, 0o700)
		assertMode(t, files[0].Path, 0o400)
	})
}

func assertMode(t *testing.T, path string, want fs.FileMode) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	assert.Equal(t, want, info.Mode().Perm(), path)
}

// GatedSecretStoreFactory builds a store given a render gate, as the real one
// takes WithRenderGate.
type GatedSecretStoreFactory func(t *testing.T, gate func(context.Context) error) ports.SecretStore

// RunRenderGateSuite is the contract of the FileVault gate's place in the
// store (RFC 0055 decision 5): asked at every render, and a refusal writes
// nothing and changes nothing stored.
func RunRenderGateSuite(t *testing.T, newStore GatedSecretStoreFactory) {
	t.Helper()

	t.Run("a refusing gate renders nothing, and the stored values stay", func(t *testing.T) {
		refuse := true
		store := newStore(t, func(context.Context) error {
			if refuse {
				return domain.SecretsError(nil, "FileVault is off")
			}
			return nil
		})
		ctx := context.Background()
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("a-value")))
		schema := domain.SecretSchema{Secrets: []domain.SecretDeclaration{{Name: "plain", Required: true}}}
		targetDir := filepath.Join(t.TempDir(), "secrets")

		_, err := store.Render(ctx, targetDir, schema)
		require.ErrorContains(t, err, "FileVault is off")
		assert.NoDirExists(t, targetDir)

		refuse = false
		files, err := store.Render(ctx, targetDir, schema)
		require.NoError(t, err)
		require.Len(t, files, 1)
		content, err := os.ReadFile(files[0].Path)
		require.NoError(t, err)
		assert.Equal(t, "a-value", string(content))

		// Asked again at the next render, so a permission withdrawn is
		// refused, and the files rendered before stay as they were.
		refuse = true
		require.NoError(t, store.Set(ctx, "plain", domain.NewSecret("a-newer-value")))
		_, err = store.Render(ctx, targetDir, schema)
		require.ErrorContains(t, err, "FileVault is off")
		content, err = os.ReadFile(files[0].Path)
		require.NoError(t, err)
		assert.Equal(t, "a-value", string(content), "a refused render changed a file")
	})
}

// ownerThisProcessCanGive is an owner a chown by this process succeeds for,
// and whether a store that ignored it would be seen to: root may give a file
// to anyone, and anybody else to their own uid and a group of theirs that is
// not their primary one.
func ownerThisProcessCanGive() (domain.SecretOwner, bool) {
	if os.Geteuid() == 0 {
		return domain.SecretOwner{UID: 65532, GID: 65532, HasGID: true, Set: true}, true
	}
	uid, primary := uint32(os.Geteuid()), os.Getegid()
	groups, _ := os.Getgroups()
	for _, g := range groups {
		if g != primary {
			return domain.SecretOwner{UID: uid, GID: uint32(g), HasGID: true, Set: true}, true
		}
	}
	return domain.SecretOwner{UID: uid, GID: uint32(primary), HasGID: true, Set: true}, false
}

func assertOwner(t *testing.T, path string, uid, gid int) {
	t.Helper()
	info, err := os.Stat(path)
	require.NoError(t, err)
	gotUID, gotGID := atomicfs.Owner(info)
	require.GreaterOrEqual(t, gotUID, 0, "this platform reports no owner")
	assert.Equal(t, [2]int{uid, gid}, [2]int{gotUID, gotGID}, "owner of %s", path)
}

// lastChanged is the change time the store reports for name.
func lastChanged(t *testing.T, store ports.SecretStore, name string) time.Time {
	t.Helper()
	meta, err := store.Metadata(context.Background())
	require.NoError(t, err)
	for _, m := range meta {
		if m.Name == name {
			return m.LastChanged.Time
		}
	}
	t.Fatalf("no metadata for %q", name)
	return time.Time{}
}
