package suite

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/klauspost/compress/zstd"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/backup/hookbackup"
	"github.com/morzecrew/morzer/internal/adapters/secrets/sopsage"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/ports"
)

// RFC 0081: every component a restore stages is compressed with zstd before it
// is encrypted, and a restore bounds what it inflates, because the manifest
// that says how large a component is was not necessarily written by this
// manager.

// compressibleDump is a database dump that compresses, so a stored size
// smaller than the logical one is evidence that compression happened.
var compressibleDump = bytes.Repeat([]byte("INSERT INTO customers VALUES (1, 'katherine');\n"), 4096)

// dumpHooks writes compressibleDump as the backup's database and records what
// the restore hook was handed.
type dumpHooks struct{ recordingHooks }

func (h *dumpHooks) Run(
	ctx context.Context, rel domain.Release, cmd []string, env ports.HookEnv, timeout time.Duration,
) (ports.HookOutcome, error) {
	if env.Phase == ports.PhaseRestore {
		return h.recordingHooks.Run(ctx, rel, cmd, env, timeout)
	}
	h.ran++
	if err := os.WriteFile(filepath.Join(env.BackupDir, "database.sql"), compressibleDump, 0o600); err != nil {
		return ports.HookOutcome{}, err
	}
	return ports.HookOutcome{Result: ports.HookResult{
		Artifacts: []ports.HookArtifact{{Name: "db", Path: "database.sql"}},
	}}, nil
}

// compressionFixture is the volume fixture with a hook, the configuration, the
// release manifest and an export, so a backup holds every kind of component.
// free is the free space the engine reads, changeable between the backup and
// the restore.
type compressionFixture struct {
	*volumeFixture
	hook *dumpHooks
	free int64
	err  error
	// measure, when set, answers in place of free and err.
	measure func() (int64, error)
}

func newCompressionFixture(t *testing.T) *compressionFixture {
	t.Helper()

	f := &compressionFixture{hook: &dumpHooks{}, free: 1 << 40}
	recovery, err := sopsage.GenerateIdentity(filepath.Join(t.TempDir(), "recovery.key"))
	require.NoError(t, err)
	releaseRoot := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(releaseRoot, "manifest.yaml"),
		[]byte("metadata:\n  name: demo\n"), 0o600))

	f.volumeFixture = newVolumeFixtureWithHook(t, domain.BackupSpec{}, true, &f.hook.recordingHooks,
		func(string) (int64, error) {
			if f.measure != nil {
				return f.measure()
			}
			return f.free, f.err
		},
		func(cfg *hookbackup.Config) {
			cfg.Hooks = f.hook
			cfg.Release.Root = releaseRoot
			cfg.Export = func(context.Context) (domain.InstallationExport, bool, error) {
				return domain.InstallationExport{Secrets: domain.ExportedSecrets{
					Recipients: []domain.ExportedRecipient{
						{PublicKey: recovery, Kind: domain.RecipientKindRecovery},
					},
				}}, true, nil
			}
		})

	require.NoError(t, os.MkdirAll(filepath.Dir(f.paths.InstallationFile()), 0o700))
	require.NoError(t, os.WriteFile(f.paths.InstallationFile(), []byte("id: inst-volumes\n"), 0o600))
	require.NoError(t, os.WriteFile(f.paths.ApplicationFile(), []byte("{}\n"), 0o600))
	return f
}

func (f *compressionFixture) backup(t *testing.T) (ports.BackupRef, ports.BackupManifest) {
	t.Helper()
	ctx := context.Background()
	ref, err := f.engine.Create(ctx, ports.Scope{}, nil)
	require.NoError(t, err)
	manifest, err := f.engine.Inspect(ctx, ref)
	require.NoError(t, err)
	return ref, manifest
}

// restore stops what mounts the volumes, as `morzer restore` does, and
// restores everything.
func (f *compressionFixture) restore(t *testing.T, ref ports.BackupRef) error {
	t.Helper()
	ctx := context.Background()
	require.NoError(t, f.runtime.Stop(ctx, ports.RuntimeConfig{}, nil, 0))
	return f.engine.Restore(ctx, ref, ports.RestoreOptions{
		IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
	})
}

// assertNothingRestored is what every refusal below owes: no staging directory
// left with plaintext in it, no volume written, and no restore hook run.
func (f *compressionFixture) assertNothingRestored(t *testing.T, ref ports.BackupRef) {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(ref.Path, ".restore-*"))
	require.NoError(t, err)
	assert.Empty(t, staged, "the refused restore left a staging directory behind")
	for _, call := range f.runtime.Calls {
		assert.False(t, strings.HasPrefix(call, "RestoreVolume:"),
			"the refused restore wrote a volume: %s", call)
	}
	assert.Nil(t, f.hook.restored, "the refused restore ran the restore hook")
}

func recordAt(t *testing.T, m ports.BackupManifest, path string) ports.ComponentRecord {
	t.Helper()
	for _, c := range m.Components {
		if c.Path == path {
			return c
		}
	}
	t.Fatalf("no component %q in the backup", path)
	return ports.ComponentRecord{}
}

// rewriteBackupManifest edits backup.json in place: a manifest somebody else
// wrote, which is what the restore's bounds exist for.
func rewriteBackupManifest(t *testing.T, dir string, edit func(*ports.BackupManifest)) {
	t.Helper()
	path := filepath.Join(dir, hookbackup.ManifestFileName)
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	var m ports.BackupManifest
	require.NoError(t, json.Unmarshal(data, &m))
	edit(&m)
	out, err := json.MarshalIndent(m, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, append(out, '\n'), 0o600))
}

func editRecord(m *ports.BackupManifest, path string, edit func(*ports.ComponentRecord)) {
	for i := range m.Components {
		if m.Components[i].Path == path {
			edit(&m.Components[i])
		}
	}
}

func logical(n int64) *int64 { return &n }

// openComponent decrypts a stored component and, when its record says so,
// decompresses it: what a by-hand recovery does with age and zstd.
func openComponent(t *testing.T, dir string, rec ports.ComponentRecord, identity string) []byte {
	t.Helper()
	sealed, err := os.Open(filepath.Join(dir, rec.Path))
	require.NoError(t, err)
	defer func() { _ = sealed.Close() }()

	var plain bytes.Buffer
	require.NoError(t, agecrypt.Decrypt(&plain, sealed, identity))
	if rec.Compression != ports.CompressionZstd {
		return plain.Bytes()
	}
	dec, err := zstd.NewReader(&plain)
	require.NoError(t, err)
	defer dec.Close()
	out, err := io.ReadAll(dec)
	require.NoError(t, err)
	return out
}

// sealComponent encrypts stream to public in place of rec's stored file, and
// records the stored size and digest the way the engine would, so the
// replacement passes verification and only the restore's bounds stand in its
// way.
func sealComponent(t *testing.T, dir string, rec *ports.ComponentRecord, stream []byte, public string) {
	t.Helper()
	var sealed bytes.Buffer
	require.NoError(t, agecrypt.Encrypt(&sealed, bytes.NewReader(stream), []string{public}))
	path := filepath.Join(dir, rec.Path)
	require.NoError(t, os.WriteFile(path, sealed.Bytes(), 0o600))
	sum, err := atomicfs.DigestFile(path)
	require.NoError(t, err)
	rec.Size = int64(sealed.Len())
	rec.SHA256 = sum
}

// downgradeToSchemaFour rewrites a backup into the shape every manager before
// RFC 0081 wrote: each component encrypted as it was written, named `.age`,
// with no compression and no logical size, under schema 4. The export is left
// as it is, since it was never compressed and only the recovery key opens it.
func downgradeToSchemaFour(t *testing.T, dir, identity, public string) {
	t.Helper()
	rewriteBackupManifest(t, dir, func(m *ports.BackupManifest) {
		for i, c := range m.Components {
			if c.Compression == ports.CompressionNone {
				continue
			}
			plain := openComponent(t, dir, c, identity)
			require.NoError(t, os.Remove(filepath.Join(dir, c.Path)))
			old := ports.ComponentRecord{
				Component: c.Component, Encryption: ports.EncryptionAge, Volume: c.Volume,
				Path: strings.TrimSuffix(strings.TrimSuffix(c.Path, agecrypt.Extension), ".zst") +
					agecrypt.Extension,
			}
			sealComponent(t, dir, &old, plain, public)
			m.Components[i] = old
		}
		m.SchemaVersion = 4
	})
}

// zstdFrameAskingFor is a zstd frame whose header declares a window of 1<<log
// bytes, followed by one raw block of one byte. Built by hand, so the window it
// asks for does not depend on what an encoder chooses to declare.
func zstdFrameAskingFor(log uint) []byte {
	return []byte{
		0x28, 0xb5, 0x2f, 0xfd, // magic
		0x00,              // no content size, no checksum, no dictionary, not single-segment
		byte(log-10) << 3, // window descriptor: exponent, mantissa 0
		0x09, 0x00, 0x00,  // last block, raw, one byte
		'x',
	}
}

func TestEveryComponentARestoreStagesIsStoredCompressed(t *testing.T) {
	f := newCompressionFixture(t)
	ref, manifest := f.backup(t)

	plain := map[string]int{
		"database.sql":        len(compressibleDump),
		"installation.yaml":   len("id: inst-volumes\n"),
		"application.yaml":    len("{}\n"),
		"manifest.yaml":       len("metadata:\n  name: demo\n"),
		"volumes/uploads.tar": len(f.runtime.VolumeContents["demo_uploads"]),
		"volumes/pgdata.tar":  len(f.runtime.VolumeContents["demo_pgdata"]),
		"volumes/cache.tar":   len(f.runtime.VolumeContents["demo_cache"]),
	}
	var export *ports.ComponentRecord
	for _, c := range manifest.Components {
		if c.Component == ports.ComponentExport {
			export = &c
			continue
		}
		name := strings.TrimSuffix(c.Path, ".zst"+agecrypt.Extension)
		want, ok := plain[name]
		require.True(t, ok, "%s is stored as %s, not as <name>.zst.age", name, c.Path)
		delete(plain, name)

		assert.Equal(t, ports.EncryptionAge, c.Encryption, c.Path)
		assert.Equal(t, ports.CompressionZstd, c.Compression, "%s is not recorded as compressed", c.Path)
		require.NotNil(t, c.LogicalSize, "%s records no logical size", c.Path)
		assert.Equal(t, int64(want), *c.LogicalSize,
			"%s records a logical size other than what it decompresses to", c.Path)

		info, err := os.Stat(filepath.Join(ref.Path, c.Path))
		require.NoError(t, err)
		assert.Equal(t, info.Size(), c.Size, "size is no longer the stored bytes for %s", c.Path)
	}
	assert.Empty(t, plain, "these components were not in the backup")

	require.NotNil(t, export, "the fixture's backup carries no export")
	assert.Equal(t, hookbackup.ExportFileName+agecrypt.Extension, export.Path)
	assert.Equal(t, ports.CompressionNone, export.Compression, "the export was compressed")
	assert.Nil(t, export.LogicalSize, "the export records a logical size")

	dump := recordAt(t, manifest, "database.sql.zst.age")
	assert.Less(t, dump.Size, *dump.LogicalSize/10,
		"the dump is stored at %d bytes of %d, so it was not compressed", dump.Size, *dump.LogicalSize)

	// Byte for byte, through the same restore an operator runs.
	before := map[string]string{}
	for volume, contents := range f.runtime.VolumeContents {
		before[volume] = contents
		f.runtime.VolumeContents[volume] = "written since the backup"
	}
	require.NoError(t, f.restore(t, ref))
	assert.Equal(t, compressibleDump, f.hook.restored,
		"the restore hook was not handed the dump the backup hook wrote")
	assert.Equal(t, before, f.runtime.VolumeContents, "a volume did not come back as it was")
}

func TestABackupThisManagerWritesDeclaresSchemaFive(t *testing.T) {
	f := newCompressionFixture(t)
	_, manifest := f.backup(t)

	assert.Equal(t, 5, hookbackup.BackupManifestSchemaVersion)
	assert.Equal(t, 5, manifest.SchemaVersion,
		"a compressed backup that declares an older schema is restored by an older "+
			"manager, which hands the restore hook a zstd stream as its dump")
}

// The same code an older manager runs, with its own number in place of this
// one's: what RFC 0081 relies on for a manager that predates it.
func TestABackupFromANewerManagerIsRefusedByVersion(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		m.SchemaVersion = hookbackup.BackupManifestSchemaVersion + 1
	})

	for name, run := range map[string]func() error{
		"restore": func() error { return f.restore(t, ref) },
		"verify":  func() error { return f.engine.Verify(context.Background(), ref) },
	} {
		err := run()
		require.Error(t, err, name)
		assert.ErrorIs(t, err, domain.ErrIncompatible, name)
		assert.Contains(t, err.Error(), "written by a newer manager", name)
		assert.Contains(t, domain.AsError(err).Hint, "upgrade the manager", name)
	}
	f.assertNothingRestored(t, ref)
}

func TestABackupFromBeforeCompressionStillRestores(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	downgradeToSchemaFour(t, ref.Path, f.identity, f.public)

	manifest, err := f.engine.Inspect(context.Background(), ref)
	require.NoError(t, err)
	require.Equal(t, 4, manifest.SchemaVersion)
	dump := recordAt(t, manifest, "database.sql.age")
	require.Equal(t, ports.CompressionNone, dump.Compression)

	before := map[string]string{}
	for volume, contents := range f.runtime.VolumeContents {
		before[volume] = contents
		f.runtime.VolumeContents[volume] = "written since the backup"
	}
	require.NoError(t, f.restore(t, ref), "a backup taken before compression could not be restored")
	assert.Equal(t, compressibleDump, f.hook.restored)
	assert.Equal(t, before, f.runtime.VolumeContents)
}

// The size step: a stream that inflates past what its record says is refused
// at the byte after it, whatever it would have gone on to write.
func TestAComponentThatInflatesPastItsRecordIsRefused(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "volumes/uploads.tar.zst.age", func(c *ports.ComponentRecord) {
			*c.LogicalSize--
		})
	})

	err := f.restore(t, ref)
	require.Error(t, err, "a component larger than its record was restored")
	assert.Contains(t, err.Error(), "inflates past", "the refusal is not the size step's")
	assert.Contains(t, err.Error(), "volumes/uploads.tar.zst.age")
	f.assertNothingRestored(t, ref)
}

func TestAComponentThatEndsShortOfItsRecordIsRefused(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "database.sql.zst.age", func(c *ports.ComponentRecord) {
			*c.LogicalSize++
		})
	})

	err := f.restore(t, ref)
	require.Error(t, err, "a component shorter than its record was restored")
	assert.Contains(t, err.Error(), "short of", "the refusal is not the size step's")
	assert.Contains(t, err.Error(), "database.sql.zst.age")
	f.assertNothingRestored(t, ref)
}

// A component that decrypts but is not a zstd stream, such as an uncompressed
// one whose record was rewritten to claim compression, is refused as the
// damage it is, and nothing of it reaches a volume.
func TestAComponentThatIsNotAZstdStreamIsRefused(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "volumes/uploads.tar.zst.age", func(c *ports.ComponentRecord) {
			plain := []byte("a tarball that was never compressed")
			sealComponent(t, ref.Path, c, plain, f.public)
			c.LogicalSize = logical(int64(len(plain)))
		})
	})

	err := f.restore(t, ref)
	require.Error(t, err, "a component that is not a zstd stream was restored")
	assert.Contains(t, err.Error(), "cannot decompress volumes/uploads.tar.zst.age")
	assert.Contains(t, domain.AsError(err).Hint, "damaged")
	f.assertNothingRestored(t, ref)
}

// The window step: a frame that asks for more than 64 MiB of window is refused
// before the decoder allocates it, whatever its record says.
func TestAComponentAskingForAWindowOverTheCapIsRefused(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "volumes/uploads.tar.zst.age", func(c *ports.ComponentRecord) {
			sealComponent(t, ref.Path, c, zstdFrameAskingFor(27), f.public)
			c.LogicalSize = logical(1)
		})
	})

	err := f.restore(t, ref)
	require.Error(t, err, "a frame asking for a 128 MiB window was decoded")
	assert.Contains(t, err.Error(), "window", "the refusal is not the window step's")
	assert.Contains(t, err.Error(), "volumes/uploads.tar.zst.age")
	f.assertNothingRestored(t, ref)
}

// ...and a frame inside the cap is read, so the refusal above is about the
// window and not about a hand-built frame.
func TestAComponentAskingForAWindowInsideTheCapIsRead(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "volumes/uploads.tar.zst.age", func(c *ports.ComponentRecord) {
			sealComponent(t, ref.Path, c, zstdFrameAskingFor(26), f.public)
			c.LogicalSize = logical(1)
		})
	})

	require.NoError(t, f.restore(t, ref))
	assert.Equal(t, "x", f.runtime.VolumeContents["demo_uploads"])
}

// The disk step: what a restore stages is summed before anything is staged.
func TestARestoreThatWillNotFitIsRefusedBeforeItStagesAnything(t *testing.T) {
	f := newCompressionFixture(t)
	ref, manifest := f.backup(t)

	var stored int64
	for _, c := range manifest.Components {
		stored += c.Size
	}
	// More than every stored byte, less than what the dump inflates to:
	// the figure that has to be compared is the logical one.
	f.free = stored + 1

	err := f.restore(t, ref)
	require.Error(t, err, "a restore larger than the free space went ahead")
	message := err.Error()
	assert.Contains(t, message, "stages about", "the refusal does not say how much it needs")
	assert.Contains(t, message, "is free on", "the refusal does not say how much there is")
	assert.Contains(t, message, domain.ByteSize(f.free).String())
	assert.Contains(t, domain.AsError(err).Hint, "--component",
		"the refusal does not say how to stage less")
	f.assertNothingRestored(t, ref)
}

func TestARestoreIsRefusedWhenTheFreeSpaceCannotBeMeasured(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	f.err = os.ErrPermission

	err := f.restore(t, ref)
	require.Error(t, err, "a restore whose free space nobody measured went ahead")
	assert.Contains(t, err.Error(), "cannot measure")
	f.assertNothingRestored(t, ref)
}

func TestALogicalSizeNoRestoreCanUseIsRefusedByName(t *testing.T) {
	cases := map[string]func(m *ports.BackupManifest){
		"below zero": func(m *ports.BackupManifest) {
			editRecord(m, "database.sql.zst.age", func(c *ports.ComponentRecord) {
				c.LogicalSize = logical(-1)
			})
		},
		"at the top of the integer range": func(m *ports.BackupManifest) {
			editRecord(m, "database.sql.zst.age", func(c *ports.ComponentRecord) {
				c.LogicalSize = logical(math.MaxInt64)
			})
		},
	}
	for name, edit := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCompressionFixture(t)
			ref, _ := f.backup(t)
			rewriteBackupManifest(t, ref.Path, edit)

			err := f.restore(t, ref)
			require.Error(t, err)
			assert.Contains(t, err.Error(), "logical_size")
			assert.Contains(t, err.Error(), "database.sql.zst.age")
			f.assertNothingRestored(t, ref)
		})
	}
}

// Two figures that each fit an int64 and whose sum does not: a wrapped total
// would come out negative and compare as smaller than any free space.
func TestLogicalSizesWhoseSumOverflowsAreRefused(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		for _, path := range []string{"database.sql.zst.age", "volumes/uploads.tar.zst.age"} {
			editRecord(m, path, func(c *ports.ComponentRecord) {
				c.LogicalSize = logical(math.MaxInt64/2 + 1)
			})
		}
	})

	err := f.restore(t, ref)
	require.Error(t, err, "logical sizes summing past the integer range were restored")
	assert.Contains(t, err.Error(), "stages about")
	f.assertNothingRestored(t, ref)
}

// An uncompressed component is counted at the size of the file on disk, never
// at the manifest's figure, which verification skips when it is 0.
func TestAnUncompressedComponentIsCountedAtItsStoredSize(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	downgradeToSchemaFour(t, ref.Path, f.identity, f.public)

	var largest ports.ComponentRecord
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "database.sql.age", func(c *ports.ComponentRecord) {
			largest = *c
			c.Size = 0
		})
	})
	f.free = largest.Size - 1

	err := f.restore(t, ref)
	require.Error(t, err, "a manifest that records size 0 hid its component from the space check")
	assert.Contains(t, err.Error(), "stages about")
	f.assertNothingRestored(t, ref)
}

func TestARecordThisManagerCannotReadIsRefusedByName(t *testing.T) {
	cases := map[string]struct {
		edit func(*ports.ComponentRecord)
		want string
	}{
		"an unknown compression": {
			edit: func(c *ports.ComponentRecord) { c.Compression = "lz4" },
			want: `"lz4"`,
		},
		"zstd on an unencrypted record": {
			edit: func(c *ports.ComponentRecord) { c.Encryption = ports.EncryptionNone },
			want: "not encrypted with age",
		},
		// age is the only encryption a manager compresses inside; a value
		// it does not know is not staged at all, so it must not pass either.
		"zstd inside an encryption this manager does not know": {
			edit: func(c *ports.ComponentRecord) { c.Encryption = "rot13" },
			want: `encrypted with "rot13"`,
		},
		"zstd without a logical size": {
			edit: func(c *ports.ComponentRecord) { c.LogicalSize = nil },
			want: "no logical_size",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			f := newCompressionFixture(t)
			ref, _ := f.backup(t)
			rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
				editRecord(m, "database.sql.zst.age", tc.edit)
			})

			err := f.restore(t, ref)
			require.Error(t, err, "restore read a record it does not understand")
			assert.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "database.sql.zst.age")
			f.assertNothingRestored(t, ref)

			err = f.engine.Verify(context.Background(), ref)
			require.Error(t, err, "verify passed a record a restore refuses")
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

// An uncompressed record under an encryption this manager does not know is
// refused as well, by name. stage decrypts age alone, so the record was left
// out of the restore, or read in place as plaintext when nothing else was age
// (RFC 0076 §5.1, 3: unknown format is not plaintext).
func TestAnUncompressedRecordUnderAnUnknownEncryptionIsRefused(t *testing.T) {
	ctx := context.Background()
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	downgradeToSchemaFour(t, ref.Path, f.identity, f.public)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "database.sql.age", func(c *ports.ComponentRecord) { c.Encryption = "rot13" })
	})

	err := f.restore(t, ref)
	require.Error(t, err, "restore read a record under an encryption it does not know")
	assert.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), `database component database.sql.age as encrypted with "rot13"`)
	f.assertNothingRestored(t, ref)

	err = f.engine.Verify(ctx, ref)
	require.Error(t, err, "verify passed a record a restore refuses")
	assert.Contains(t, err.Error(), `"rot13"`)

	err = f.engine.CheckStagingSpace(ctx, ref, ports.RestoreOptions{Part: ports.RestoreHook})
	require.Error(t, err, "the staging check passed a record a restore refuses")
	assert.Contains(t, err.Error(), `"rot13"`)
}

// A damaged record on a component the restore excludes does not take away the
// rest, as damaged volume metadata does not.
func TestADamagedRecordOnAnExcludedComponentDoesNotBlockTheRest(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "volumes/uploads.tar.zst.age", func(c *ports.ComponentRecord) {
			c.Compression = "lz4"
		})
	})

	require.NoError(t, f.runtime.Stop(context.Background(), ports.RuntimeConfig{}, nil, 0))
	require.NoError(t, f.engine.Restore(context.Background(), ref, ports.RestoreOptions{
		IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
		Components: []ports.Component{ports.ComponentDatabase, ports.ComponentConfig},
	}))
	assert.Equal(t, compressibleDump, f.hook.restored)
}

// A compressed component opened with a key that was never a recipient fails at
// age, before the decoder has a byte: the operator is told what age says, and
// pointed at the recovery key, not told the backup is damaged.
func TestACompressedComponentOpenedWithTheWrongKeySaysSo(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	stranger := filepath.Join(t.TempDir(), "stranger.key")
	_, err := sopsage.GenerateIdentity(stranger)
	require.NoError(t, err)
	f.identity = stranger

	err = f.restore(t, ref)
	require.Error(t, err, "a backup opened with a key it was never encrypted to restored")
	assert.Contains(t, err.Error(), "no identity in")
	assert.NotContains(t, err.Error(), "cannot decompress",
		"a wrong key was reported as a damaged backup")
	assert.Contains(t, domain.AsError(err).Hint, "--identity")
	f.assertNothingRestored(t, ref)
}

// P2: what an operator sees of it (decisions 13 and 14), and the staging check
// made before the services stop (decision 26).

// listed is the backup the engine lists under ref's id.
func (f *compressionFixture) listed(t *testing.T, ref ports.BackupRef) ports.BackupRef {
	t.Helper()
	refs, err := f.engine.List(context.Background())
	require.NoError(t, err)
	for _, r := range refs {
		if r.ID == ref.ID {
			return r
		}
	}
	t.Fatalf("backup %s is not listed", ref.ID)
	return ports.BackupRef{}
}

// stagedByPart is what each part of a restore stages: the volumes' logical
// sizes, and the hook's components', the export being staged by neither.
func stagedByPart(m ports.BackupManifest) (volumes, hook int64) {
	for _, c := range m.Components {
		if c.Component == ports.ComponentExport || c.LogicalSize == nil {
			continue
		}
		if c.Component == ports.ComponentVolumes {
			volumes += *c.LogicalSize
			continue
		}
		hook += *c.LogicalSize
	}
	return volumes, hook
}

// A backup is listed, and returned to the summary after `backup`, with what its
// components decompress to beside what they are stored at; one from before
// compression is listed with no such figure, in plain and in JSON.
func TestABackupIsListedWithWhatItDecompressesTo(t *testing.T) {
	f := newCompressionFixture(t)
	ref, manifest := f.backup(t)

	var want int64
	for _, c := range manifest.Components {
		if c.LogicalSize != nil {
			want += *c.LogicalSize
			continue
		}
		want += c.Size
	}
	assert.Equal(t, want, ref.LogicalSize, "the backup that was just taken carries no logical size")
	listed := f.listed(t, ref)
	assert.Equal(t, want, listed.LogicalSize, "the listing is not the sum of what each component decompresses to")
	assert.Greater(t, listed.LogicalSize, listed.Size,
		"a backup of a compressible dump lists no larger before compression than after")

	downgradeToSchemaFour(t, ref.Path, f.identity, f.public)
	old := f.listed(t, ref)
	assert.Zero(t, old.LogicalSize, "a backup from before compression was given a logical size")
	encoded, err := json.Marshal(old)
	require.NoError(t, err)
	assert.NotContains(t, string(encoded), "logical_size")
}

// A backup holding the export alone compressed nothing, the export being the one
// component never compressed, and the summary must not say what it held "before
// compression".
func TestABackupThatCompressedNothingHasNoLogicalSize(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		var kept []ports.ComponentRecord
		for _, c := range m.Components {
			if c.Component == ports.ComponentExport {
				kept = append(kept, c)
			}
		}
		require.Len(t, kept, 1)
		m.Components = kept
	})
	assert.Zero(t, f.listed(t, ref).LogicalSize)
}

// The listing reads manifests without the record check, so a damaged figure is
// counted as `doctor` counts it (decision 28): a logical size below zero at the
// stored size, and a sum past the integer range at the top of it.
func TestADamagedLogicalSizeIsListedAsDoctorCountsIt(t *testing.T) {
	t.Run("below zero", func(t *testing.T) {
		f := newCompressionFixture(t)
		ref, manifest := f.backup(t)
		dump := recordAt(t, manifest, "database.sql.zst.age")
		rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
			editRecord(m, dump.Path, func(c *ports.ComponentRecord) { c.LogicalSize = logical(-1) })
		})
		assert.Equal(t, ref.LogicalSize-*dump.LogicalSize+dump.Size, f.listed(t, ref).LogicalSize)
	})
	t.Run("summing past the integer range", func(t *testing.T) {
		f := newCompressionFixture(t)
		ref, _ := f.backup(t)
		rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
			for _, path := range []string{"database.sql.zst.age", "volumes/uploads.tar.zst.age"} {
				editRecord(m, path, func(c *ports.ComponentRecord) { c.LogicalSize = logical(math.MaxInt64/2 + 1) })
			}
		})
		assert.Equal(t, int64(math.MaxInt64), f.listed(t, ref).LogicalSize, "the sum wrapped")
	})
}

func TestTheSummaryAfterABackupSaysWhatItHoldsBeforeCompression(t *testing.T) {
	h, _ := hookedHarness(t, nil)
	result, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	ref, ok := result.Data.(ports.BackupRef)
	require.True(t, ok)
	require.NotZero(t, ref.LogicalSize)
	want := fmt.Sprintf("backup %s created (%s, %s before compression)",
		ref.ID, domain.ByteSize(ref.Size), domain.ByteSize(ref.LogicalSize))
	assert.True(t, strings.HasPrefix(result.Summary, want), "the summary reads %q", result.Summary)
}

// An engine that reports no logical size, as for a backup that compressed
// nothing, keeps the summary it always had.
func TestTheSummaryOfABackupWithNoLogicalSizeIsUnchanged(t *testing.T) {
	h := newHarness(t)
	h.install()
	applyBaseline(t, h)
	result, err := ops.Backup(context.Background(), h.Deps, ops.BackupOptions{Reason: "manual"})
	require.NoError(t, err)
	ref, ok := result.Data.(ports.BackupRef)
	require.True(t, ok)
	assert.True(t, strings.HasPrefix(result.Summary,
		fmt.Sprintf("backup %s created (%s)", ref.ID, domain.ByteSize(ref.Size))),
		"the summary reads %q", result.Summary)
	assert.NotContains(t, result.Summary, "before compression")
}

// The check stage makes, made with nothing staged, part by part: each part a
// restore stages is checked against the free space on its own, since the
// volumes' staging is removed before the hook's begins, and a restore that does
// not run the hook stages none of the hook's components.
func TestTheStagingCheckAsksWhatEachPartStages(t *testing.T) {
	ctx := context.Background()
	f := newCompressionFixture(t)
	ref, manifest := f.backup(t)

	volumes, hook := stagedByPart(manifest)
	check := func(part ports.RestorePart, components ...ports.Component) error {
		return f.engine.CheckStagingSpace(ctx, ref, ports.RestoreOptions{
			Part: part, Components: components, IdentityFile: f.identity,
			TargetInstallationID: "inst-volumes",
		})
	}

	f.free = volumes
	require.NoError(t, check(ports.RestoreVolumes), "the volumes fit exactly and were refused")
	f.free = volumes - 1
	err := check(ports.RestoreVolumes)
	require.Error(t, err, "the volumes do not fit and were let through")
	assert.Contains(t, err.Error(), "stages about "+domain.ByteSize(volumes).String())

	f.free = hook
	require.NoError(t, check(ports.RestoreHook), "the hook's components fit exactly and were refused")
	f.free = hook - 1
	err = check(ports.RestoreHook)
	require.Error(t, err, "the hook's components do not fit and were let through")
	assert.Contains(t, err.Error(), "stages about "+domain.ByteSize(hook).String())

	f.free = 0
	require.NoError(t, check(ports.RestoreVolumes, ports.ComponentDatabase),
		"a restore of the database alone stages no volume, and its volumes were counted")
	require.NoError(t, check(ports.RestoreHook, ports.ComponentVolumes),
		"a restore of the volumes alone runs no hook, and its hook part was counted")
	f.err = os.ErrPermission
	require.NoError(t, check(ports.RestoreHook, ports.ComponentVolumes),
		"a part that stages nothing measured the free space")
	f.err = nil

	// And stage agrees: a restore of the volumes alone that has room for them
	// and not for the hook's components goes through.
	f.free = volumes
	require.NoError(t, f.runtime.Stop(ctx, ports.RuntimeConfig{}, nil, 0))
	require.NoError(t, f.engine.Restore(ctx, ref, ports.RestoreOptions{
		IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
		Components: []ports.Component{ports.ComponentVolumes},
	}), "a restore of the volumes alone staged the hook's components it does not read")
	staged, err := filepath.Glob(filepath.Join(ref.Path, ".restore-*"))
	require.NoError(t, err)
	assert.Empty(t, staged, "the check left a staging directory behind")
}

// A record the check cannot use is refused by name before any figure is read.
func TestTheStagingCheckRefusesARecordNoRestoreCanBound(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		editRecord(m, "database.sql.zst.age", func(c *ports.ComponentRecord) { c.LogicalSize = nil })
	})
	err := f.engine.CheckStagingSpace(context.Background(), ref, ports.RestoreOptions{Part: ports.RestoreHook})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "no logical_size")
}

// What a killed restore left staged is reclaimed before the check measures, as
// Restore reclaims it before it stages: a check that counted it as taken would
// refuse every restore after the one that died, the fresh one included.
func TestTheStagingCheckReclaimsWhatAKilledRestoreStaged(t *testing.T) {
	f := newCompressionFixture(t)
	ref, manifest := f.backup(t)
	volumes, _ := stagedByPart(manifest)
	stale := filepath.Join(ref.Path, ".restore-killed")
	require.NoError(t, os.MkdirAll(stale, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(stale, "pgdata.tar"), []byte("plaintext"), 0o600))
	f.measure = func() (int64, error) {
		if _, err := os.Stat(stale); err == nil {
			return volumes - 1, nil
		}
		return volumes, nil
	}

	err := f.engine.CheckStagingSpace(context.Background(), ref, ports.RestoreOptions{
		Part: ports.RestoreVolumes, IdentityFile: f.identity, TargetInstallationID: "inst-volumes",
	})

	require.NoError(t, err, "the space a killed restore left staged was counted as taken")
	assert.NoDirExists(t, stale, "the plaintext a killed restore staged was left on the disk")
}

// A manifest the check cannot read, such as a newer manager's, is refused as
// Restore refuses it, not taken for a backup with nothing to stage.
func TestTheStagingCheckRefusesAManifestItCannotRead(t *testing.T) {
	f := newCompressionFixture(t)
	ref, _ := f.backup(t)
	rewriteBackupManifest(t, ref.Path, func(m *ports.BackupManifest) {
		m.SchemaVersion = hookbackup.BackupManifestSchemaVersion + 1
	})
	err := f.engine.CheckStagingSpace(context.Background(), ref, ports.RestoreOptions{Part: ports.RestoreVolumes})
	require.Error(t, err, "a backup from a newer manager was found to fit")
	assert.ErrorIs(t, err, domain.ErrIncompatible)
}

// `morzer restore` checks what it will stage before it stops anything, so a
// restore that will not fit is refused with the product still serving
// (decision 26). Each part on its own: the volumes, the hook's components, and
// a free space that holds either but not both, which is a restore that fits.
func TestARestoreThatWillNotFitIsRefusedWithTheProductStillUp(t *testing.T) {
	for name, tc := range map[string]struct {
		volume  string
		free    func(volumes, hook int64) int64
		refused bool
	}{
		"the volumes do not fit": {
			volume:  strings.Repeat("uploaded ", 1<<17),
			free:    func(volumes, hook int64) int64 { return volumes - 1 },
			refused: true,
		},
		"the hook's components do not fit": {
			volume:  "x",
			free:    func(volumes, hook int64) int64 { return hook - 1 },
			refused: true,
		},
		"either fits, not both": {
			volume: strings.Repeat("uploaded ", 1<<17),
			free:   func(volumes, hook int64) int64 { return max(volumes, hook) },
		},
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			h, inst := hookedHarness(t, nil)
			h.Runtime.VolumeContents["demo_uploads"] = tc.volume
			result, err := ops.Backup(ctx, h.Deps, ops.BackupOptions{Reason: "manual"})
			require.NoError(t, err)
			ref, ok := result.Data.(ports.BackupRef)
			require.True(t, ok)
			manifest, err := h.Deps.Backup.Inspect(ctx, ref)
			require.NoError(t, err)
			volumes, hook := stagedByPart(manifest)
			free := tc.free(volumes, hook)
			if tc.refused {
				require.Less(t, free, max(volumes, hook), "the case does not leave one part without room")
				require.GreaterOrEqual(t, free, min(volumes, hook), "the case leaves both parts without room")
			} else {
				require.Less(t, free, volumes+hook, "the case has room for both parts at once")
			}
			h.Deps.FreeSpace = func(string) (int64, error) { return free, nil }
			h.Runtime.Calls = nil

			result, err = restoreAll(h, inst)

			if !tc.refused {
				require.NoError(t, err, "a restore whose parts each fit was refused for their sum")
				return
			}
			require.Error(t, err, "a restore that does not fit went ahead")
			assert.Contains(t, err.Error(), "stages about")
			assert.NotContains(t, h.Runtime.Calls, "Down", "the services were stopped for a restore that does not fit")
			steps := map[string]domain.StepStatus{}
			for _, step := range result.Record.Steps {
				steps[step.ID] = step.Status
			}
			assert.Equal(t, domain.StepFailed, steps["check-space"], "the refusal did not come from check-space")
			assert.Equal(t, domain.StepPending, steps["stop-services"], "the services were stopped first")
		})
	}
}
