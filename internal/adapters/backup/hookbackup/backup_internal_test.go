package hookbackup

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/internal/release"
)

// Two backups within the same second share a timestamp ID. The directory is
// the backup's identity, so a collision must allocate a new name rather than
// silently merging two backups into one directory -- the second run used to
// overwrite the first's manifest and components in place.
func TestABackupIDCollisionAllocatesANewDirectory(t *testing.T) {
	e := New(Config{
		Paths: domain.PathsUnder(t.TempDir(), "demo"),
		// The frozen clock every same-second pair of backups sees.
		NewID: func() string { return "20260807T120000Z" },
	})

	first, firstDir, err := e.createDir()
	if err != nil {
		t.Fatal(err)
	}
	second, secondDir, err := e.createDir()
	if err != nil {
		t.Fatal(err)
	}

	if first != "20260807T120000Z" {
		t.Errorf("first backup got id %q", first)
	}
	if second == first {
		t.Fatalf("two backups in the same second share the directory %q", secondDir)
	}
	for _, dir := range []string{firstDir, secondDir} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatal(err)
		}
		if perm := info.Mode().Perm(); perm != 0o700 {
			t.Errorf("%s has mode %04o, want 0700", dir, perm)
		}
	}

	// A third run keeps allocating rather than tripping over the suffix it
	// used last time.
	third, _, err := e.createDir()
	if err != nil {
		t.Fatal(err)
	}
	if third == first || third == second {
		t.Errorf("the third backup reused id %q", third)
	}
}

// A SIGKILL mid-restore strands decrypted plaintext in a .restore-* staging
// directory that only an in-process defer used to clean, and Prune never
// touches: the backup being restored is typically the newest. The sweep at
// the start of backup and restore operations is what bounds that exposure.
func TestOrphanedRestoreStagingIsSwept(t *testing.T) {
	e := New(Config{Paths: domain.PathsUnder(t.TempDir(), "demo")})

	backup := filepath.Join(e.paths.BackupsDir(), "20260807T000000Z")
	orphan := filepath.Join(backup, ".restore-abc123")
	if err := os.MkdirAll(orphan, 0o700); err != nil {
		t.Fatal(err)
	}
	plaintext := filepath.Join(orphan, "database.dump")
	if err := os.WriteFile(plaintext, []byte("the entire database, decrypted"), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := e.sweepStagedPlaintext(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(orphan); !os.IsNotExist(err) {
		t.Fatal("the orphaned plaintext staging directory survived the sweep")
	}
	if _, err := os.Stat(backup); err != nil {
		t.Error("the sweep must remove only the staging debris, not the backup itself")
	}
}

// TestABackupDirectoryWithNoManifestIsReclaimed.
//
// The manifest is written last, so a power cut mid-capture leaves components
// under a directory nothing will ever restore from. `backup list` skips it --
// correctly, it is not a backup -- which also means retention never counts it
// and never prunes it, and a failed dump of a large database sits on the disk
// it was meant to protect until somebody notices.
func TestABackupDirectoryWithNoManifestIsReclaimed(t *testing.T) {
	e := New(Config{Paths: domain.PathsUnder(t.TempDir(), "demo")})

	wreck := filepath.Join(e.paths.BackupsDir(), "20260807T000000Z")
	if err := os.MkdirAll(wreck, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wreck, "database.sql.age"),
		[]byte("half a database"), 0o600); err != nil {
		t.Fatal(err)
	}

	// A real backup beside it, which must survive untouched.
	good := filepath.Join(e.paths.BackupsDir(), "20260807T000001Z")
	if err := os.MkdirAll(good, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(good, ports.BackupManifest{ID: "20260807T000001Z"}); err != nil {
		t.Fatal(err)
	}

	e.sweepManifestlessDirectories()

	if _, err := os.Stat(wreck); !os.IsNotExist(err) {
		t.Error("a directory no restore can ever use was left occupying the disk")
	}
	if _, err := os.Stat(filepath.Join(good, ManifestFileName)); err != nil {
		t.Errorf("a real backup was swept: %v", err)
	}
}

// A manifest that cannot be *read* is evidence, not debris: an unreadable file
// is a different fault from an absent one, and deleting the components under it
// would destroy the only copy of whatever it names.
func TestAnUnreadableManifestIsNotTreatedAsAbsent(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores file permissions")
	}
	e := New(Config{Paths: domain.PathsUnder(t.TempDir(), "demo")})

	dir := filepath.Join(e.paths.BackupsDir(), "20260807T000002Z")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := writeManifest(dir, ports.BackupManifest{ID: "20260807T000002Z"}); err != nil {
		t.Fatal(err)
	}
	// Unreadable by way of its parent, which is what a stat cannot see
	// through either.
	if err := os.Chmod(dir, 0o000); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })

	e.sweepManifestlessDirectories()

	if _, err := os.Stat(dir); err != nil {
		t.Errorf("a backup whose manifest could not be read was swept: %v", err)
	}
}

// One stuck removal must fail the operation -- proceeding would report success
// over decrypted product data -- but it must not stop the sweep: every sibling
// is still attempted, and the error names what remains.
func TestSweepAttemptsEveryDirectoryAndNamesTheStuck(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores directory permissions")
	}
	e := New(Config{Paths: domain.PathsUnder(t.TempDir(), "demo")})

	stuck := filepath.Join(e.paths.BackupsDir(), "20260807T000001Z", ".restore-stuck")
	swept := filepath.Join(e.paths.BackupsDir(), "20260807T000002Z", ".restore-ok")
	for _, dir := range []string{stuck, swept} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	// The parent loses the write bit, so the staging dir cannot be unlinked.
	parent := filepath.Dir(stuck)
	if err := os.Chmod(parent, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(parent, 0o700) })

	err := e.sweepStagedPlaintext()
	if err == nil {
		t.Fatal("a sweep that left plaintext behind reported success")
	}
	if _, statErr := os.Stat(swept); !os.IsNotExist(statErr) {
		t.Error("the removable sibling was not swept")
	}
	if _, statErr := os.Stat(stuck); statErr != nil {
		t.Error("the stuck directory should still exist, that is the point of the error")
	}
}

// TestAFetchInProgressIsNotSweptAsDebris.
//
// `backup fetch` writes into <id>.fetching and adds the manifest last, and it
// runs outside the deployment lock -- so to this sweep an active download looks
// exactly like an interrupted backup. Erasing it would delete the recovery an
// operator is in the middle of, at the moment they need it most.
func TestAFetchInProgressIsNotSweptAsDebris(t *testing.T) {
	e := New(Config{Paths: domain.PathsUnder(t.TempDir(), "demo")})

	fetching := filepath.Join(e.paths.BackupsDir(), "20260807T000000Z"+ports.FetchStagingSuffix)
	if err := os.MkdirAll(fetching, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fetching, "database.sql.age"),
		[]byte("half a download"), 0o600); err != nil {
		t.Fatal(err)
	}

	// And a genuine wreck beside it, so this is about the name rather than
	// about the sweep having stopped working.
	wreck := filepath.Join(e.paths.BackupsDir(), "20260807T000001Z")
	if err := os.MkdirAll(wreck, 0o700); err != nil {
		t.Fatal(err)
	}

	e.sweepManifestlessDirectories()

	if _, err := os.Stat(fetching); err != nil {
		t.Errorf("a download in progress was erased: %v", err)
	}
	if _, err := os.Stat(wreck); !os.IsNotExist(err) {
		t.Error("the interrupted backup beside it was left behind")
	}
}

// A backup or restore hook reads `<PRODUCT>_COMPOSE_PROJECT` like any other
// hook, and this engine builds their environment itself rather than through the
// lifecycle layer. So the runtime's contribution has to be obtained here too --
// it used to come from the manifest's deprecated block, which returns nothing
// for a release on the `runtimes:` spelling.
//
// Two cases, because the capability is optional: a runtime that supplies
// variables, and one that supplies none. A backup that covers only what the
// hook produces is a supported configuration, and inventing a project name for
// it would be this adapter guessing another one's answer.
func TestBackupHooksGetTheRuntimesOwnVariables(t *testing.T) {
	e := New(Config{
		Paths:        domain.PathsUnder(t.TempDir(), "demo"),
		Installation: domain.Installation{Product: "demo", ID: "inst_01"},
		Runtime:      hookVarRuntime{project: "myapp"},
	})

	env := e.hookEnv(ports.PhaseBackup, "/backups/one", ports.HookContext{}, nil)
	if got := env.Extra["DEMO_COMPOSE_PROJECT"]; got != "myapp" {
		t.Errorf("hook env carries %q, want the runtime's project namespaced for the product", got)
	}

	quiet := New(Config{
		Paths:        domain.PathsUnder(t.TempDir(), "demo"),
		Installation: domain.Installation{Product: "demo", ID: "inst_01"},
	})
	if len(quiet.hookEnv(ports.PhaseBackup, "/backups/one", ports.HookContext{}, nil).Extra) != 0 {
		t.Error("with no runtime wired there is nothing to supply, and nothing may be invented")
	}
}

// Backup and restore hooks are told the domains as every other hook is (#288),
// from the environment this engine builds itself.
func TestBackupHooksAreToldTheDomains(t *testing.T) {
	e := New(Config{
		Paths:        domain.PathsUnder(t.TempDir(), "demo"),
		Installation: domain.Installation{Product: "demo", ID: "inst_01", Domains: []string{"a.test", "b.test"}},
	})

	vars := ports.HookEnvVars(e.hookEnv(ports.PhaseRestore, "/backups/one", ports.HookContext{}, nil))
	if vars["DEMO_DOMAINS"] != "a.test,b.test" || vars["DEMO_URL"] != "https://a.test" {
		t.Errorf("a restore hook is told %q and %q", vars["DEMO_DOMAINS"], vars["DEMO_URL"])
	}
}

// Backup and restore hooks read their variables under the release's name, as
// every hook does, and are told the installation's own name as PRODUCT (#298).
func TestBackupHooksReadTheReleasesPrefix(t *testing.T) {
	e := New(Config{
		Paths:        domain.PathsUnder(t.TempDir(), "sandbox"),
		Installation: domain.Installation{Product: "sandbox", ID: "inst_01"},
		Release:      domain.Release{Manifest: domain.Manifest{Metadata: domain.Metadata{Name: "demo"}}},
		Runtime:      hookVarRuntime{project: "sandbox"},
	})

	env := e.hookEnv(ports.PhaseBackup, "/backups/one", ports.HookContext{}, map[string]string{"BACKUP_COMPONENTS": "volumes"})
	vars := ports.HookEnvVars(env)
	if vars["DEMO_BACKUP_COMPONENTS"] != "volumes" {
		t.Errorf("the backup's own variables are %v, want them under the release's prefix", env.Extra)
	}
	if vars["DEMO_PRODUCT"] != "sandbox" {
		t.Errorf("DEMO_PRODUCT is %q, want the installation's name", vars["DEMO_PRODUCT"])
	}
	if _, ok := vars["SANDBOX_PRODUCT"]; ok {
		t.Error("a variable is under the installation's name")
	}
	if env.Extra["DEMO_COMPOSE_PROJECT"] != "sandbox" {
		t.Errorf("the runtime's variable is %v, want DEMO_COMPOSE_PROJECT", env.Extra)
	}
}

// The installation's names of the backup's variables never replace one the
// ABI sets under the release's prefix. A release `demo-backup` installed as
// `demo` is the collision: DEMO_BACKUP_RELEASE_VERSION is its own release's
// version, and the restore's BACKUP_RELEASE_VERSION under the installation's
// prefix would say the backup's.
func TestTheInstallationsBackupNamesNeverReplaceTheReleases(t *testing.T) {
	e := New(Config{
		Paths:        domain.PathsUnder(t.TempDir(), "demo"),
		Installation: domain.Installation{Product: "demo", ID: "inst_01"},
		Release: domain.Release{Manifest: domain.Manifest{Metadata: domain.Metadata{
			Name: "demo-backup", Version: domain.MustParseVersion("1.2.0"),
		}}},
	})

	vars := ports.HookEnvVars(e.hookEnv(ports.PhaseRestore, "/backups/one", ports.HookContext{}, map[string]string{
		"BACKUP_ID": "b1", "BACKUP_RELEASE_VERSION": "1.1.0",
	}))
	if vars["DEMO_BACKUP_RELEASE_VERSION"] != "1.2.0" {
		t.Errorf("DEMO_BACKUP_RELEASE_VERSION is %q, want the release's version, 1.2.0", vars["DEMO_BACKUP_RELEASE_VERSION"])
	}
	if vars["DEMO_BACKUP_BACKUP_RELEASE_VERSION"] != "1.1.0" || vars["DEMO_BACKUP_ID"] != "b1" {
		t.Errorf("the backup's variables are not both under the release's and, where free, the installation's: %v", vars)
	}
}

// hookVarRuntime is a ports.Runtime that answers only the capability under
// test. Embedding the interface rather than a fake keeps every other method
// nil: a test that reached one would panic rather than pass on a stub.
type hookVarRuntime struct {
	ports.Runtime
	project string
}

func (r hookVarRuntime) HookVars(ports.RuntimeConfig) map[string]string {
	return map[string]string{"COMPOSE_PROJECT": r.project}
}

// An artifact is the database when its name says so, in either spelling the
// docs and the hooks in the wild use, or when it has no name; anything else is
// files.
func TestAnArtifactIsFiledByWhatItsNameSays(t *testing.T) {
	dir := t.TempDir()
	for name, want := range map[string]ports.Component{
		"database":      ports.ComponentDatabase,
		"Main-Database": ports.ComponentDatabase,
		"db":            ports.ComponentDatabase,
		"pgdb-dump":     ports.ComponentDatabase,
		"":              ports.ComponentDatabase,
		"files":         ports.ComponentFiles,
		"uploads":       ports.ComponentFiles,
	} {
		if err := os.WriteFile(filepath.Join(dir, "artifact"), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
		records, err := recordArtifacts(dir, []ports.HookArtifact{{Name: name, Path: "artifact"}})
		if err != nil {
			t.Fatal(err)
		}
		if records[0].Component != want {
			t.Errorf("an artifact named %q was filed as %s, want %s", name, records[0].Component, want)
		}
	}
}

// timedHooks records the timeout each hook was run with.
type timedHooks map[string]time.Duration

func (h timedHooks) Run(
	_ context.Context, _ domain.Release, command []string, _ ports.HookEnv, timeout time.Duration,
) (ports.HookOutcome, error) {
	h[command[0]] = timeout
	return ports.HookOutcome{}, nil
}

// The hook ABI says a hook's timeout is `operations.<name>.timeout`, default
// 10m, and the manifest loader is what applies that default. The engine's own
// fallbacks, 60m for a backup and 120m for a restore, never reached a release
// that was loaded, and read as though they did.
func TestBackupAndRestoreHooksGetTheDocumentedDefaultTimeout(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "testdata", "bundle", "manifest.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	manifest := strings.NewReplacer("    timeout: 60m\n", "", "    timeout: 120m\n", "").Replace(string(raw))
	if strings.Contains(manifest, "timeout: 60m") || strings.Contains(manifest, "timeout: 120m") || manifest == string(raw) {
		t.Fatal("the example manifest no longer declares the timeouts this removes")
	}
	m, err := release.ParseManifest([]byte(manifest), "manifest.yaml")
	if err != nil {
		t.Fatal(err)
	}

	hooks := timedHooks{}
	e := New(Config{
		Hooks:        hooks,
		Release:      domain.Release{Root: t.TempDir(), Manifest: m},
		Installation: domain.Installation{Product: "demo", ID: "inst_01"},
		Paths:        domain.PathsUnder(t.TempDir(), "demo"),
		Recipients:   func(context.Context) ([]string, error) { return []string{"age1unused"}, nil },
	})
	ref, err := e.Create(context.Background(), ports.Scope{Components: []ports.Component{ports.ComponentDatabase}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.Restore(context.Background(), ref, ports.RestoreOptions{TargetInstallationID: "inst_01"}); err != nil {
		t.Fatal(err)
	}

	for _, hook := range []string{"hooks/backup", "hooks/restore"} {
		if got, ok := hooks[hook]; !ok || got != domain.DefaultOperationTimeout {
			t.Errorf("%s ran with a timeout of %v, want the documented %v", hook, got, domain.DefaultOperationTimeout)
		}
	}
}

// roundTrip compresses and encrypts a file of size bytes, all of them zeros,
// then stages it back through the restore's own reader, returning the record
// and what was staged.
func roundTrip(t *testing.T, size int64) (ports.ComponentRecord, os.FileInfo) {
	t.Helper()
	dir := t.TempDir()
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	identity := filepath.Join(t.TempDir(), "key")
	if err := os.WriteFile(identity, []byte(key.String()+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	plain := filepath.Join(dir, "volume.tar")
	f, err := os.Create(plain)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	_ = f.Close()

	stored := plain + CompressedExtension + agecrypt.Extension
	logicalSize, err := encryptFile(plain, stored, []string{key.Recipient().String()}, true)
	if err != nil {
		t.Fatal(err)
	}
	rec := ports.ComponentRecord{
		Path: filepath.Base(stored), Encryption: ports.EncryptionAge,
		Compression: ports.CompressionZstd, LogicalSize: &logicalSize,
	}

	staged := t.TempDir()
	if err := decryptComponent(dir, staged, rec, identity); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(filepath.Join(staged, "volume.tar"))
	if err != nil {
		t.Fatal(err)
	}
	return rec, info
}

// The 64 MiB cap is on the window a frame may ask for, never on how much a
// stream holds: a cap on the total would refuse every volume larger than it.
func TestAComponentLargerThanTheWindowCapRoundTrips(t *testing.T) {
	const size = decoderMaxWindow + decoderMaxWindow/4
	rec, staged := roundTrip(t, size)
	if *rec.LogicalSize != size {
		t.Errorf("the record says %d bytes for a %d-byte component", *rec.LogicalSize, int64(size))
	}
	if staged.Size() != size {
		t.Errorf("a %d-byte component staged as %d bytes", int64(size), staged.Size())
	}
}

// An empty component is legal, and its logical size of 0 is a figure, not an
// absence: written out, it must read back as present, or the reader refuses
// an honest backup as "compressed with no logical_size".
func TestAnEmptyComponentRecordsALogicalSizeOfZero(t *testing.T) {
	rec, staged := roundTrip(t, 0)
	if staged.Size() != 0 {
		t.Errorf("an empty component staged as %d bytes", staged.Size())
	}

	data, err := json.Marshal(rec)
	if err != nil {
		t.Fatal(err)
	}
	var back ports.ComponentRecord
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatal(err)
	}
	if back.LogicalSize == nil || *back.LogicalSize != 0 {
		t.Fatalf("an empty component's logical size did not survive the manifest: %s", data)
	}
	if err := (ports.BackupManifest{Components: []ports.ComponentRecord{back}}).CheckStorage(nil); err != nil {
		t.Errorf("a backup with an empty component is refused: %v", err)
	}
}

// A restore that needs exactly the free space fits: the check refuses only
// what would not.
func TestARestoreThatNeedsExactlyTheFreeSpaceFits(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "files.tar.age"), make([]byte, 10), 0o600); err != nil {
		t.Fatal(err)
	}
	logicalSize := int64(100)
	components := []ports.ComponentRecord{
		{Path: "database.sql.zst.age", Compression: ports.CompressionZstd, LogicalSize: &logicalSize},
		{Path: "files.tar.age"},
	}
	for free, fits := range map[int64]bool{110: true, 109: false} {
		e := &Engine{freeSpace: func(string) (int64, error) { return free, nil }}
		err := e.checkStagingSpace(dir, "20261206T030000Z", components)
		if fits && err != nil {
			t.Errorf("a restore of 110 bytes was refused with %d free: %v", free, err)
		}
		if !fits && err == nil {
			t.Errorf("a restore of 110 bytes went ahead with %d free", free)
		}
	}
}

// A plaintext that cannot be read fails the encoder, and age only sees its
// pipe close: the error names the compression, not the encryption, and leaves
// no partial file behind.
func TestAComponentThatCannotBeReadFailsAsACompression(t *testing.T) {
	key, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	// A directory opens and then refuses every read.
	src := t.TempDir()
	dst := filepath.Join(t.TempDir(), "volume.tar.zst.age")

	_, err = encryptFile(src, dst, []string{key.Recipient().String()}, true)
	if err == nil {
		t.Fatal("a component nobody could read was encrypted")
	}
	if !strings.Contains(err.Error(), "cannot compress") {
		t.Errorf("the failure does not name the compression: %v", err)
	}
	if _, statErr := os.Stat(dst); !os.IsNotExist(statErr) {
		t.Errorf("a failed component left %s behind", dst)
	}
}
