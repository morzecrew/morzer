// Package sopsage implements ports.SecretStore over the sops binary and age
// keys.
//
// SOPS is subprocessed rather than imported. The library drags in the AWS, GCP
// and Azure KMS SDKs -- tens of megabytes and a large attack surface for a
// deployment that only ever uses age. The port makes the decision reversible:
// if removing the install-time dependency ever matters more, the library goes
// behind this same interface and nothing above it changes.
//
// The rules this adapter exists to enforce:
//   - secret values never appear in argv (they go over stdin);
//   - the encrypted file is replaced atomically;
//   - rendered files are 0400 inside a 0700 directory, or 0711 where each
//     reader passes through it on the host (WithRenderDirMode);
//   - the age identity never leaves this process's environment.
package sopsage

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	goruntime "runtime"
	"sort"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// Name is the provider name a manifest selects with providers.secrets.name.
const Name = "sops-age"

// Store is the SOPS+age secret store.
type Store struct {
	runner exec.Runner

	// file is the encrypted state, /etc/<product>/secrets.sops.yaml.
	file string

	// identityFile holds the machine's age private key.
	identityFile string

	sopsBinary string

	// locker serialises writes to file; nil takes no lock. See exclusive.
	locker ports.Locker

	// renderOwner, when set, is who every rendered file belongs to. See
	// WithRenderOwner.
	renderOwner func() (uid, gid int, err error)

	// renderDirMode, when set, is the render directory's mode, asked at
	// each render. See WithRenderDirMode.
	renderDirMode func() fs.FileMode

	// renderGate, when set, may refuse a render before anything is read.
	// See WithRenderGate.
	renderGate func(context.Context) error

	// renderReaders, when set, names the accounts that may read a file the
	// services take. See WithRenderReaders.
	renderReaders func(ctx context.Context, services []string) ([]string, error)

	// now is injectable so metadata timestamps are deterministic in tests.
	now func() time.Time
}

type Option func(*Store)

func withSOPSBinary(path string) Option {
	return func(s *Store) { s.sopsBinary = path }
}

func withClock(now func() time.Time) Option {
	return func(s *Store) { s.now = now }
}

// WithLocker serialises every write to the state through locker. Every process
// that writes one installation's state has to share it, or the lock excludes
// nothing.
func WithLocker(l ports.Locker) Option {
	return func(s *Store) { s.locker = l }
}

// WithRenderOwner gives every rendered file, and the directory they are
// rendered into, to the user owner answers with at each render, setting each
// declared owner aside. It is for an engine that reads the host's files as one
// user whatever uid a container runs as: Docker Desktop on a Mac, where a
// container reads a secret only when the user who runs it can, and then every
// container uid can (RFC 0055 decisions 17 and 19). An answer of -1, -1 gives
// nothing away, for a runtime with no engine (RFC 0074 decision 15).
func WithRenderOwner(owner func() (uid, gid int, err error)) Option {
	return func(s *Store) { s.renderOwner = owner }
}

// WithRenderDirMode renders into a directory of the mode mode answers with at
// each render, instead of 0700: 0711 for a runtime whose services open their
// secret files on the host, each as its own user, and pass through the
// directory to reach one (.telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, decision 15 attempt 2).
func WithRenderDirMode(mode func() fs.FileMode) Option {
	return func(s *Store) { s.renderDirMode = mode }
}

// WithRenderGate asks gate first in every render, before the state is read or
// a file is written: the disk-encryption gate on a Mac and on Windows, where
// decrypted secrets land on a disk (RFC 0055 and 0079 decision 5). The store is the one place every render
// passes through, so no path that writes plaintext can miss it.
func WithRenderGate(gate func(context.Context) error) Option {
	return func(s *Store) { s.renderGate = gate }
}

// WithRenderReaders writes each file readable by the accounts readers names
// for its declaration's services, or for every service when it names none: a
// Windows service's virtual account, which no uid names (RFC 0079 decision 4).
func WithRenderReaders(readers func(ctx context.Context, services []string) ([]string, error)) Option {
	return func(s *Store) { s.renderReaders = readers }
}

// lockName is the lock a write to the state holds. Not the deployment lock:
// `secret set` does not take that one, and an update holds it for minutes
// while it generates the secrets its release adds.
const lockName = "secrets"

// exclusive holds the state's lock for one write.
//
// Every write loads the whole document, changes it and saves it whole, so two
// at once would each save what they loaded, and the later save would drop the
// earlier one's change. Reads take no lock: a save replaces the file
// atomically, so a reader sees one version or the other.
//
// While a migration's intent record exists every write refuses, after the lock
// is taken so a write that waited behind the migration sees the record it left
// (RFC 0077 §5.6).
func (s *Store) exclusive(ctx context.Context) (func(), error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, err
	}
	if pending, err := s.MigrationPending(); err != nil || pending {
		release()
		if err != nil {
			return nil, err
		}
		return nil, s.errMigrationPending()
	}
	return release, nil
}

// acquire takes the write lock, whatever a migration left.
func (s *Store) acquire(ctx context.Context) (func(), error) {
	if s.locker == nil {
		return func() {}, nil
	}
	release, err := s.locker.Acquire(ctx, lockName, ports.LockOptions{
		// A write takes a second or two, so waiting is always the
		// answer; a cancelled context still ends the wait.
		Wait: true,
		Owner: ports.LockOwner{
			PID:       os.Getpid(),
			Type:      lockName,
			StartedAt: domain.NewTime(s.now()),
		},
	})
	if err != nil {
		return nil, err
	}
	// Unlocking closes the descriptor whatever flock(2) answers, and a
	// closed descriptor holds no lock, so its error leaves nothing held.
	return func() { _ = release() }, nil
}

// New returns a secret store backed by file, decrypting with identityFile.
func New(runner exec.Runner, file, identityFile string, opts ...Option) *Store {
	s := &Store{
		runner:       runner,
		file:         file,
		identityFile: identityFile,
		sopsBinary:   "sops",
		now:          time.Now,
	}
	for _, o := range opts {
		o(s)
	}
	return s
}

var (
	_ ports.SecretStore            = (*Store)(nil)
	_ ports.RecoverableSecretStore = (*Store)(nil)
)

// document is the decrypted shape of the SOPS file.
//
// Values and metadata are separate maps rather than one map of structs,
// because SOPS encrypts leaf values: keeping `changed_at` out of the encrypted
// tree means metadata can be read without decrypting, and means a metadata
// update does not rewrite every ciphertext.
type document struct {
	Values map[string]string    `json:"values" yaml:"values"`
	Meta   map[string]entryMeta `json:"meta,omitempty" yaml:"meta,omitempty"`
}

type entryMeta struct {
	ChangedAt string `json:"changed_at,omitempty" yaml:"changed_at,omitempty"`
}

// sopsEnv builds the environment for a sops invocation.
//
// The age identity is passed by file path through SOPS_AGE_KEY_FILE rather
// than by value through SOPS_AGE_KEY: an environment variable is visible to
// anything that can read /proc/<pid>/environ, and the key is the one secret
// that decrypts all the others.
func (s *Store) sopsEnv() map[string]string {
	return map[string]string{
		"SOPS_AGE_KEY_FILE": s.identityFile,
		// SOPS phones home for version checks by default. An operation
		// on an air-gapped host must not stall on that.
		"SOPS_DISABLE_VERSION_CHECK": "true",
	}
}

func (s *Store) Initialized(ctx context.Context) (bool, error) {
	return atomicfs.Exists(s.file)
}

// Load decrypts the whole secret set.
func (s *Store) Load(ctx context.Context) (domain.SecretSet, error) {
	doc, err := s.load(ctx)
	if err != nil {
		return domain.SecretSet{}, err
	}
	values := make(map[string]domain.Secret, len(doc.Values))
	for k, v := range doc.Values {
		values[k] = domain.NewSecret(v)
	}
	return domain.NewSecretSet(values), nil
}

func (s *Store) load(ctx context.Context) (document, error) {
	exists, err := atomicfs.Exists(s.file)
	if err != nil {
		return document{}, err
	}
	if !exists {
		// An absent file is an empty store, not an error: `init` needs
		// to write the first secret into something.
		return document{Values: map[string]string{}, Meta: map[string]entryMeta{}}, nil
	}

	res, err := s.runner.Run(ctx, exec.Command{
		// The input type is named, not inferred from the extension: a
		// migration's staged state ends in `.staged` (RFC 0077 §5.5),
		// and every file this store writes is YAML.
		Argv:          []string{s.sopsBinary, "--decrypt", "--input-type", "yaml", "--output-type", "json", s.file},
		Env:           exec.BaseEnv(s.sopsEnv()),
		Timeout:       60 * time.Second,
		CaptureOutput: true,
	})
	if err != nil {
		return document{}, s.decryptError(err)
	}

	var doc document
	if err := json.Unmarshal([]byte(res.Stdout), &doc); err != nil {
		return document{}, domain.SecretsError(err,
			"the decrypted secret state is not in the expected format").
			WithHint("%s should contain a top-level `values` mapping", s.file)
	}
	if doc.Values == nil {
		doc.Values = map[string]string{}
	}
	if doc.Meta == nil {
		doc.Meta = map[string]entryMeta{}
	}
	return doc, nil
}

// decryptError turns SOPS's failure modes into messages that name a remedy.
func (s *Store) decryptError(err error) error {
	if notRunnable(err) {
		return s.missing(err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return domain.SecretsError(err, "cannot decrypt %s", s.file)
	}

	stderr := strings.ToLower(exitErr.Stderr)
	switch {
	case strings.Contains(stderr, "no identity matched") ||
		strings.Contains(stderr, "could not decrypt data key"):
		return domain.SecretsError(err,
			"cannot decrypt %s: this machine's age identity is not a recipient", s.file).
			WithHint("the identity at %s does not match any recipient of the file. "+
				"Restore the original identity, or re-encrypt using the offline recovery key.",
				s.identityFile)
	case strings.Contains(stderr, "no such file"):
		return domain.SecretsError(err,
			"cannot decrypt %s: the age identity at %s is missing", s.file, s.identityFile).
			WithHint("restore %s from your backup; without it the secret state cannot be read",
				s.identityFile)
	default:
		return domain.SecretsError(err, "cannot decrypt %s: %s", s.file, strings.TrimSpace(exitErr.Stderr)).
			WithHint("run `morzer doctor` to check the secret configuration")
	}
}

// encryptError names what stopped an encryption. The recipients hint goes only
// with a message of sops's that names a recipient: on a machine without sops
// it sent the operator to check keys that were fine (#486).
func (s *Store) encryptError(err error) error {
	if notRunnable(err) {
		return s.missing(err)
	}
	var exitErr *exec.ExitError
	if !errors.As(err, &exitErr) {
		return domain.SecretsError(err, "cannot encrypt the secret state")
	}
	said := strings.TrimSpace(exitErr.Stderr)
	if strings.Contains(strings.ToLower(said), "recipient") {
		return domain.SecretsError(err, "cannot encrypt the secret state: %s", said).
			WithHint("check that the recipients in %s are valid age public keys", s.file)
	}
	return domain.SecretsError(err, "cannot encrypt the secret state: %s", said)
}

// notRunnable is a sops that could not be started at all: not installed, not
// on PATH, or not where WithSopsBinary points.
func notRunnable(err error) bool {
	return errors.Is(err, domain.ErrToolMissing) || errors.Is(err, fs.ErrNotExist)
}

// missing reports a sops that could not be started.
func (s *Store) missing(err error) error {
	if s.sopsBinary != "sops" {
		return domain.SecretsError(err, "sops is not installed at %s", s.sopsBinary).
			WithHint("install sops there, or point the manager at the sops it should run")
	}
	return domain.SecretsError(err, "sops is not installed, or not on PATH").
		WithHint("%s", installSops())
}

// installSops says where sops goes: on Windows beside morzer.exe, where a
// task running as SYSTEM finds it too (RFC 0079 decision 24).
func installSops() string {
	if goruntime.GOOS == "windows" {
		return "put sops.exe in the folder morzer.exe is in, where every command finds it; `morzer doctor` checks it"
	}
	return "install sops where the manager runs, on the PATH of the user running it; `morzer doctor` checks it"
}

// save encrypts and writes the document atomically.
//
// The plaintext goes to sops over stdin and the ciphertext comes back over
// stdout, so at no point does a decrypted file exist on disk -- not even
// briefly in a temp file that a crash could leave behind.
func (s *Store) save(ctx context.Context, doc document, redact []string) error {
	return s.saveWithRecipients(ctx, doc, nil, redact)
}

// saveWithRecipients encrypts for an explicit recipient list. Passing nil
// reuses the file's current recipients, which is what every ordinary write
// wants: a `secret set` must never silently drop the offline recovery key.
func (s *Store) saveWithRecipients(ctx context.Context, doc document, recipients []string, redact []string) error {
	plaintext, err := json.Marshal(doc)
	if err != nil {
		return domain.Internal(err, "cannot serialise secret state")
	}

	if len(recipients) == 0 {
		recipients, err = s.recipientsForEncrypt(ctx)
		if err != nil {
			return err
		}
	}
	// One suite, so a write to a file somebody mixed by hand refuses rather
	// than re-encrypting to the mixture: sops takes it, and the file it
	// writes opens through the classical keys alone (RFC 0077 §5.2).
	recipients = agecrypt.Unique(recipients)
	if _, err := agecrypt.ValidateSet(recipients); err != nil {
		return err
	}

	argv := []string{
		s.sopsBinary, "--encrypt",
		"--age", strings.Join(recipients, ","),
		"--input-type", "json",
		"--output-type", "yaml",
		// Only leaf values under `values` are encrypted, leaving key
		// names and metadata readable. An operator can then see which
		// secrets exist without holding a key.
		"--encrypted-regex", "^(values)$",
		"/dev/stdin",
	}

	res, err := s.runner.Run(ctx, exec.Command{
		Argv:          argv,
		Env:           exec.BaseEnv(s.sopsEnv()),
		Stdin:         strings.NewReader(string(plaintext)),
		Timeout:       60 * time.Second,
		Redact:        redact,
		CaptureOutput: true,
	})
	if err != nil {
		return s.encryptError(err)
	}

	// 0600: the ciphertext is not readable by group or others. Encryption
	// is not a licence to widen filesystem permissions.
	return atomicfs.WriteFile(s.file, []byte(res.Stdout), 0o600)
}

// recipientsForEncrypt returns the age recipients to encrypt for.
//
// On an existing file the current recipient list is reused, so a `secret set`
// never silently drops the offline recovery key. On a new file the machine
// identity's own public key is used, and AddRecipient adds the rest.
func (s *Store) recipientsForEncrypt(ctx context.Context) ([]string, error) {
	existing, err := s.Recipients(ctx)
	if err != nil {
		return nil, err
	}
	if len(existing) > 0 {
		out := make([]string, 0, len(existing))
		for _, r := range existing {
			out = append(out, r.PublicKey)
		}
		return out, nil
	}

	pub, err := PublicKeyFromIdentityFile(s.identityFile)
	if err != nil {
		return nil, err
	}
	return []string{pub}, nil
}

func (s *Store) Set(ctx context.Context, name string, value domain.Secret) error {
	if err := validateName(name); err != nil {
		return err
	}
	if value.IsEmpty() {
		return domain.SecretsError(nil, "refusing to store an empty value for secret %q", name).
			WithHint("use `morzer secret remove %s` to delete it", name)
	}
	unlock, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	doc, err := s.load(ctx)
	if err != nil {
		return err
	}
	doc.Values[name] = value.Reveal()
	doc.Meta[name] = entryMeta{ChangedAt: s.now().UTC().Format(time.RFC3339)}

	return s.save(ctx, doc, []string{value.Reveal()})
}

func (s *Store) Restore(ctx context.Context, name string, value domain.Secret, changedAt time.Time) error {
	if err := validateName(name); err != nil {
		return err
	}
	if value.IsEmpty() {
		return domain.SecretsError(nil, "refusing to restore an empty value for secret %q", name)
	}
	unlock, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	doc, err := s.load(ctx)
	if err != nil {
		return err
	}
	doc.Values[name] = value.Reveal()
	meta := entryMeta{}
	if !changedAt.IsZero() {
		meta.ChangedAt = changedAt.UTC().Format(time.RFC3339)
	}
	doc.Meta[name] = meta

	return s.save(ctx, doc, []string{value.Reveal()})
}

func (s *Store) Generate(ctx context.Context, name string, spec ports.GenSpec) error {
	if err := validateName(name); err != nil {
		return err
	}
	unlock, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer unlock()
	return s.generate(ctx, name, spec)
}

// generate is Generate under a lock the caller holds.
func (s *Store) generate(ctx context.Context, name string, spec ports.GenSpec) error {
	doc, err := s.load(ctx)
	if err != nil {
		return err
	}
	if _, exists := doc.Values[name]; exists && !spec.Overwrite {
		// Silently regenerating a live credential is the kind of
		// accident that takes a product down at the next restart.
		return domain.SecretsError(nil, "secret %q already exists", name).
			WithHint("use `morzer secret rotate %s` to replace it deliberately", name)
	}

	value, err := Generate(spec.Generator)
	if err != nil {
		return err
	}

	doc.Values[name] = value
	doc.Meta[name] = entryMeta{ChangedAt: s.now().UTC().Format(time.RFC3339)}
	return s.save(ctx, doc, []string{value})
}

func (s *Store) Rotate(ctx context.Context, name string, spec ports.GenSpec) error {
	unlock, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	doc, err := s.load(ctx)
	if err != nil {
		return err
	}
	if _, exists := doc.Values[name]; !exists {
		return domain.SecretsError(domain.ErrSecretNotFound, "secret %q does not exist", name).
			WithHint("run `morzer secret list` to see what is defined")
	}
	spec.Overwrite = true
	return s.generate(ctx, name, spec)
}

func (s *Store) Remove(ctx context.Context, name string) error {
	unlock, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer unlock()

	doc, err := s.load(ctx)
	if err != nil {
		return err
	}
	if _, exists := doc.Values[name]; !exists {
		// Removing an absent secret is not an error: the postcondition
		// the caller wanted already holds, which is what idempotence
		// means.
		return nil
	}
	delete(doc.Values, name)
	delete(doc.Meta, name)
	return s.save(ctx, doc, nil)
}

func (s *Store) Metadata(ctx context.Context) ([]ports.SecretMetadata, error) {
	doc, err := s.load(ctx)
	if err != nil {
		return nil, err
	}

	out := make([]ports.SecretMetadata, 0, len(doc.Values))
	for name, value := range doc.Values {
		m := ports.SecretMetadata{
			Name: name,
			// A truncated hash lets two installations be compared
			// without either of them printing a value.
			Fingerprint: atomicfs.FingerprintSecret(value),
			Length:      len(value),
		}
		if meta, ok := doc.Meta[name]; ok && meta.ChangedAt != "" {
			if t, err := time.Parse(time.RFC3339, meta.ChangedAt); err == nil {
				m.LastChanged = domain.NewTime(t)
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Render writes each declared secret to its own file under targetDir.
//
// Two properties matter and are both enforced here rather than assumed: the
// directory is 0700, or WithRenderDirMode's, and each file is 0400, and files
// not backed by a declaration are deleted. A stale secret file left behind after a schema
// change is a credential on disk with nobody responsible for rotating it.
func (s *Store) Render(ctx context.Context, targetDir string, schema domain.SecretSchema) ([]ports.RenderedFile, error) {
	if s.renderGate != nil {
		if err := s.renderGate(ctx); err != nil {
			return nil, err
		}
	}
	owner := [2]int{-1, -1}
	if s.renderOwner != nil {
		uid, gid, err := s.renderOwner()
		if err != nil {
			return nil, err
		}
		schema, owner = schema.OwnedBy(uid, gid), [2]int{uid, gid}
	}
	set, err := s.Load(ctx)
	if err != nil {
		return nil, err
	}

	dirMode := fs.FileMode(0o700)
	if s.renderDirMode != nil {
		dirMode = s.renderDirMode()
	}
	if err := atomicfs.MkdirExactNoFollow(targetDir, dirMode); err != nil {
		return nil, err
	}
	// Its entry is in RunDir, which only root can change: it may be given
	// away, and stays root's to place (decision 16).
	if s.renderOwner != nil {
		if err := os.Lchown(targetDir, owner[0], owner[1]); err != nil {
			return nil, domain.SecretsError(err, "cannot give %s to %d:%d", targetDir, owner[0], owner[1])
		}
	}

	root, err := atomicfs.OpenRoot(targetDir)
	if err != nil {
		return nil, err
	}
	defer func() { _ = root.Close() }()

	var rendered []ports.RenderedFile
	expected := make(map[string]bool, len(schema.Secrets))

	for _, decl := range schema.Secrets {
		value, ok := set.Get(decl.Name)
		if !ok || value.IsEmpty() {
			if decl.Required {
				return nil, domain.SecretsError(domain.ErrSecretNotFound,
					"required secret %q is not set", decl.Name).
					WithHint("run `morzer secret set %s`, or `morzer secret generate %s` "+
						"if the release declares a generator", decl.Name, decl.Name)
			}
			// An unset optional secret is an empty file rather than
			// none: a Compose service that mounts it would otherwise
			// fail at start, and a bundle would ship a generated
			// placeholder every consumer has to recognise (#318).
			value = domain.NewSecret("")
		}

		fileName := decl.FileName()
		expected[fileName] = true

		// Written only when it differs. Compose mounts the file into each
		// container that reads it, and through Docker Desktop's file
		// sharing a container no longer finds a replaced one until it
		// restarts. Every apply renders, and most change nothing.
		uid, gid := decl.Owner.IDs()
		var readers []string
		if s.renderReaders != nil {
			if readers, err = s.renderReaders(ctx, decl.Services); err != nil {
				return nil, err
			}
		}
		data := []byte(value.Reveal())
		if !atomicfs.UnchangedIn(root, fileName, data, 0o400, uid, gid, readers...) {
			if err := atomicfs.WriteFileInAs(root, fileName, data, 0o400, uid, gid, readers...); err != nil {
				return nil, decl.RenderError(err)
			}
		}
		info, err := root.Stat(fileName)
		if err != nil {
			return nil, decl.RenderError(err)
		}
		uid, gid = atomicfs.Owner(info)

		rendered = append(rendered, ports.RenderedFile{
			Name: decl.Name,
			Path: filepath.Join(targetDir, fileName),
			Mode: 0o400,
			Size: value.Len(),
			UID:  uid,
			GID:  gid,
		})
	}

	if err := pruneStale(targetDir, expected); err != nil {
		return nil, err
	}
	return rendered, nil
}

// pruneStale removes files in the render directory that no declaration backs.
func pruneStale(dir string, expected map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return domain.SecretsError(err, "cannot list the secret render directory")
	}

	for _, e := range entries {
		if e.IsDir() || expected[e.Name()] {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return domain.SecretsError(err, "cannot remove stale secret file %q", e.Name())
		}
	}
	return nil
}

func validateName(name string) error {
	if name == "" {
		return domain.SecretsError(nil, "secret name is empty")
	}
	if strings.ContainsAny(name, "/\\") || name == "." || name == ".." {
		return domain.SecretsError(nil, "secret name %q is not usable as a filename", name)
	}
	return nil
}
