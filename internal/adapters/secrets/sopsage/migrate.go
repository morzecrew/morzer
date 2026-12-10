package sopsage

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base32"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/goccy/go-yaml"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/agecrypt"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/ports"
)

// The migration to another suite (RFC 0077 §5.5): the identity, the state and
// the sidecar are staged beside the files they replace, verified, and moved
// into place under an intent record that names each file's digest before and
// after, so a crash at any point leaves files a later run can tell apart.

const (
	stagedSuffix   = ".staged"
	previousSuffix = ".previous"

	// intentName is the record a commit writes before its first rename and
	// removes once installation state records the floor it raised.
	intentName = "secrets.migrate.json"

	intentVersion = 1
)

var _ ports.SecretSuiteMigrator = (*Store)(nil)

// migrationIntent is the intent record (log, PR 2a). Paths and digests only:
// nothing in it is secret.
type migrationIntent struct {
	Version int             `json:"version"`
	Files   []migrationFile `json:"files"`
}

// migrationFile is one file the commit moves. Old is empty for a file that did
// not exist, which a sidecar written before annotations existed may not.
type migrationFile struct {
	Path string `json:"path"`
	Old  string `json:"old_sha256,omitempty"`
	New  string `json:"new_sha256"`
}

func (s *Store) intentPath() string {
	return filepath.Join(filepath.Dir(s.file), intentName)
}

// migrated is every file a migration replaces, the identity first.
func (s *Store) migrated() []string {
	return []string{s.identityFile, s.file, s.annotationsPath()}
}

// MigrationPending reports an intent record a commit left behind.
func (s *Store) MigrationPending() (bool, error) {
	return atomicfs.Exists(s.intentPath())
}

// errMigrationPending is every write's refusal while an intent record exists:
// the files may be half moved, and a write would encrypt to whichever set it
// happened to read (§5.6).
func (s *Store) errMigrationPending() error {
	return domain.SecretsError(nil,
		"a migration of the secret state to new keys did not finish, so its files may be half moved").
		WithHint("run `morzer secret recipients migrate --resume` to finish it; %s records where it stopped",
			s.intentPath())
}

// BeginMigration takes the write lock for the whole migration.
func (s *Store) BeginMigration(ctx context.Context) (ports.SecretMigration, func(), error) {
	release, err := s.acquire(ctx)
	if err != nil {
		return nil, nil, err
	}
	return &migration{s: s}, release, nil
}

// RecoveryChallenge derives the answer for recipient: an HMAC-SHA256 keyed by
// the machine identity's key lines, over the installation id and the key, as
// 24 base32 characters in groups of four (log, PR 2a).
func (s *Store) RecoveryChallenge(ctx context.Context, installationID, recipient string) (string, error) {
	data, err := os.ReadFile(s.identityFile)
	if err != nil {
		return "", domain.SecretsError(err, "cannot read the age identity at %s", s.identityFile)
	}
	var key []byte
	for line := range strings.Lines(string(data)) {
		if line = strings.TrimSpace(line); strings.HasPrefix(line, "AGE-SECRET-KEY-") {
			key = append(key, line...)
		}
	}
	if len(key) == 0 {
		return "", domain.SecretsError(nil, "the age identity at %s holds no key", s.identityFile)
	}
	mac := hmac.New(sha256.New, key)
	mac.Write([]byte("morzer recovery challenge v1\x00" + installationID + "\x00" + strings.TrimSpace(recipient)))
	sum := strings.ToLower(base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(mac.Sum(nil)[:15]))
	groups := make([]string, 0, len(sum)/4)
	for i := 0; i < len(sum); i += 4 {
		groups = append(groups, sum[i:i+4])
	}
	return strings.Join(groups, "-"), nil
}

// migration holds the write lock. Its writes go through the store's internals,
// which take no lock of their own.
type migration struct {
	s *Store
}

// view is the store reading file through identity.
func (m *migration) view(file, identity string) *Store {
	v := *m.s
	v.file, v.identityFile = file, identity
	return &v
}

// Stage writes the staged identity, state and sidecar.
func (m *migration) Stage(ctx context.Context, suite string, keep []ports.Recipient) (string, error) {
	s := m.s
	if pending, err := s.MigrationPending(); err != nil || pending {
		if err != nil {
			return "", err
		}
		return "", domain.Internal(nil, "the secret state is being committed and cannot be staged again")
	}

	stagedIdentity := s.identityFile + stagedSuffix
	if err := regularOrAbsent(stagedIdentity); err != nil {
		return "", err
	}
	machine, err := PublicKeyFromIdentityFile(stagedIdentity)
	if err != nil {
		exists, existsErr := atomicfs.Exists(stagedIdentity)
		if existsErr != nil {
			return "", existsErr
		}
		if exists {
			// Never written over: it is a private key, and only the
			// operator knows whether it should go.
			return "", domain.SecretsError(nil, "a staged age identity at %s cannot be read", stagedIdentity).
				WithHint("move it aside, then run the migration again")
		}
		if machine, err = GenerateSuiteIdentity(stagedIdentity, agecrypt.Suite(suite)); err != nil {
			return "", err
		}
	}
	if _, got, err := agecrypt.ParseRecipient(machine); err != nil || got != agecrypt.Suite(suite) {
		return "", domain.SecretsError(nil, "the staged age identity at %s is not a %s key", stagedIdentity, suite).
			WithHint("move it aside, then run the migration again")
	}

	now := s.now().UTC().Format(time.RFC3339)
	annotations := recipientAnnotations{Recipients: map[string]recipientAnnotation{
		machine: {Kind: ports.RecipientMachine, AddedAt: now},
	}}
	keys := []string{machine}
	for _, r := range keep {
		key := strings.TrimSpace(r.PublicKey)
		if _, seen := annotations.Recipients[key]; seen {
			return "", domain.Usage("the key %s is given twice", truncateKey(key))
		}
		annotations.Recipients[key] = recipientAnnotation{Kind: r.Kind, Comment: r.Comment, AddedAt: now}
		keys = append(keys, key)
	}
	if got, err := agecrypt.ValidateSet(keys); err != nil {
		return "", err
	} else if got != agecrypt.Suite(suite) {
		return "", domain.Usage("the new keys are %s, not %s", got, suite)
	}

	doc, err := s.load(ctx)
	if err != nil {
		return "", err
	}
	if err := m.view(s.file+stagedSuffix, s.identityFile).saveWithRecipients(ctx, doc, keys, nil); err != nil {
		return "", err
	}
	data, err := yaml.Marshal(annotations)
	if err != nil {
		return "", domain.Internal(err, "cannot serialise recipient annotations")
	}
	if err := atomicfs.WriteFile(s.annotationsPath()+stagedSuffix, data, 0o640); err != nil {
		return "", err
	}
	return machine, nil
}

// Verify proves the staged state before anything is moved (§5.5, step 6).
func (m *migration) Verify(ctx context.Context, suite string, schema domain.SecretSchema, scratch string) error {
	s := m.s
	stagedFile, stagedIdentity := s.file+stagedSuffix, s.identityFile+stagedSuffix
	staged := m.view(stagedFile, stagedIdentity)

	want, err := s.load(ctx)
	if err != nil {
		return err
	}
	got, err := staged.load(ctx)
	if err != nil {
		return domain.SecretsError(nil, "the staged secret state does not decrypt through the staged identity: %s",
			domain.AsError(err).Message)
	}
	if !maps.Equal(want.Values, got.Values) || !maps.Equal(want.Meta, got.Meta) {
		return domain.SecretsError(nil, "the staged secret state does not hold what the current state holds")
	}

	keys, err := staged.Recipients(ctx)
	if err != nil {
		return err
	}
	named := make([]string, 0, len(keys))
	for _, r := range keys {
		if _, got, err := agecrypt.ParseRecipient(r.PublicKey); err != nil || got != agecrypt.Suite(suite) {
			return domain.SecretsError(nil, "the staged secret state names %s, which is not a %s key",
				truncateKey(r.PublicKey), suite)
		}
		named = append(named, r.PublicKey)
	}
	annotations, err := s.loadAnnotationsAt(s.annotationsPath() + stagedSuffix)
	if err != nil {
		return err
	}
	intended := make([]string, 0, len(named))
	for key := range annotations.Recipients {
		intended = append(intended, key)
	}
	sort.Strings(named)
	sort.Strings(intended)
	if !slices.Equal(named, intended) {
		return domain.SecretsError(nil, "the staged secret state names %d keys, and the staged sidecar %d",
			len(named), len(intended))
	}

	if _, err := m.view(stagedFile, s.identityFile).load(ctx); err == nil {
		return domain.SecretsError(nil, "the current machine identity still opens the staged secret state")
	}
	return m.sameRender(ctx, staged, schema, scratch)
}

// sameRender renders the current and the staged state with schema and compares
// them file by file (log, PR 2a). A required secret left unset on both counts
// as equal: it is apply's to report. Any other failure to render is this
// check's own, since it compared nothing.
func (m *migration) sameRender(ctx context.Context, staged *Store, schema domain.SecretSchema, scratch string) (err error) {
	if len(schema.Secrets) == 0 {
		return nil
	}
	// The renders are plaintext: a check that leaves them behind fails.
	defer func() {
		rmErr := atomicfs.RemoveWithOverwrite(scratch)
		switch {
		case rmErr == nil:
		case err == nil:
			err = domain.SecretsError(rmErr, "cannot remove the rendered secrets in %s", scratch)
		default:
			err = domain.SecretsError(rmErr, "%s, and the rendered secrets in %s cannot be removed",
				domain.AsError(err).Message, scratch)
		}
	}()
	current, staging := filepath.Join(scratch, "current"), filepath.Join(scratch, "staged")
	_, currentErr := m.s.Render(ctx, current, schema)
	_, stagedErr := staged.Render(ctx, staging, schema)
	for _, e := range []error{currentErr, stagedErr} {
		if e != nil && !errors.Is(e, domain.ErrSecretNotFound) {
			return e
		}
	}
	if currentErr != nil || stagedErr != nil {
		if currentErr == nil || stagedErr == nil || domain.AsError(currentErr).Message != domain.AsError(stagedErr).Message {
			return domain.SecretsError(nil, "the staged secret state renders differently from the current one")
		}
		return nil
	}
	a, err := renderedFiles(current)
	if err != nil {
		return err
	}
	b, err := renderedFiles(staging)
	if err != nil {
		return err
	}
	if !maps.Equal(a, b) {
		return domain.SecretsError(nil, "the staged secret state renders differently from the current one")
	}
	return nil
}

// renderedFiles is a render directory's files, by name, with their mode.
func renderedFiles(dir string) (map[string]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, domain.SecretsError(err, "cannot read %s", dir)
	}
	out := make(map[string]string, len(entries))
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			return nil, domain.SecretsError(err, "cannot read %s", e.Name())
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, domain.SecretsError(err, "cannot read %s", e.Name())
		}
		sum := sha256.Sum256(data)
		out[e.Name()] = info.Mode().String() + " " + string(sum[:])
	}
	return out, nil
}

// Commit moves the staged files into place under the intent record.
func (m *migration) Commit(ctx context.Context) error {
	s := m.s
	intent, err := m.readIntent()
	if err != nil {
		return err
	}
	if intent == nil {
		if intent, err = m.writeIntent(); err != nil {
			return err
		}
	}

	forward := true
	for _, f := range intent.Files {
		ok, err := m.canFinish(f)
		if err != nil {
			return err
		}
		if !ok {
			forward = false
			break
		}
	}
	if !forward {
		return m.putBack(ctx, intent)
	}
	for _, f := range intent.Files {
		if err := m.finish(f); err != nil {
			return err
		}
	}
	for _, dir := range []string{filepath.Dir(s.identityFile), filepath.Dir(s.file)} {
		atomicfs.SyncDir(dir)
	}
	return nil
}

// writeIntent records each file's digest before and after, then syncs it, so
// no rename happens before the record that explains it is durable.
func (m *migration) writeIntent() (*migrationIntent, error) {
	intent := &migrationIntent{Version: intentVersion}
	for _, path := range m.s.migrated() {
		if err := regularOrAbsent(path + stagedSuffix); err != nil {
			return nil, err
		}
		old, err := digestOrEmpty(path)
		if err != nil {
			return nil, err
		}
		staged, err := digestOrEmpty(path + stagedSuffix)
		if err != nil {
			return nil, err
		}
		if staged == "" {
			return nil, domain.SecretsError(nil, "nothing is staged at %s to commit", path+stagedSuffix).
				WithHint("run the migration again; it stages before it commits")
		}
		intent.Files = append(intent.Files, migrationFile{Path: path, Old: old, New: staged})
	}
	data, err := json.MarshalIndent(intent, "", "  ")
	if err != nil {
		return nil, domain.Internal(err, "cannot serialise the migration's intent record")
	}
	if err := atomicfs.WriteFile(m.s.intentPath(), data, 0o600); err != nil {
		return nil, err
	}
	return intent, nil
}

func (m *migration) readIntent() (*migrationIntent, error) {
	data, err := os.ReadFile(m.s.intentPath())
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, domain.SecretsError(err, "cannot read %s", m.s.intentPath())
	}
	var intent migrationIntent
	if err := json.Unmarshal(data, &intent); err != nil || intent.Version != intentVersion {
		return nil, domain.SecretsError(err, "%s is not an intent record this manager reads", m.s.intentPath()).
			WithHint("leave it in place and restore the secret state from a backup")
	}
	want := m.s.migrated()
	if len(intent.Files) != len(want) {
		return nil, domain.SecretsError(nil, "%s names %d files, not %d", m.s.intentPath(), len(intent.Files), len(want))
	}
	for i, f := range intent.Files {
		if f.Path != want[i] {
			return nil, domain.SecretsError(nil, "%s names %s where this installation keeps %s",
				m.s.intentPath(), f.Path, want[i])
		}
	}
	return &intent, nil
}

// canFinish reports whether f is moved, or can be: in place already, or staged
// and either still at its old digest or already set aside.
func (m *migration) canFinish(f migrationFile) (bool, error) {
	current, err := digestOrEmpty(f.Path)
	if err != nil || current == f.New {
		return err == nil, err
	}
	if err := regularOrAbsent(f.Path + stagedSuffix); err != nil {
		return false, err
	}
	staged, err := digestOrEmpty(f.Path + stagedSuffix)
	if err != nil || staged != f.New {
		return false, err
	}
	if current == f.Old {
		return true, nil
	}
	previous, err := digestOrEmpty(f.Path + previousSuffix)
	return current == "" && previous == f.Old, err
}

// finish moves one file: the current one aside, then the staged one into place.
func (m *migration) finish(f migrationFile) error {
	current, err := digestOrEmpty(f.Path)
	if err != nil {
		return err
	}
	if current == f.New {
		return nil
	}
	if current != "" {
		if err := rename(f.Path, f.Path+previousSuffix); err != nil {
			return err
		}
	}
	return rename(f.Path+stagedSuffix, f.Path)
}

// putBack restores the old set when the new one cannot be finished, so the
// installation is whole on the side it started (§5.6). A file matching neither
// side is refused and named, never guessed.
func (m *migration) putBack(ctx context.Context, intent *migrationIntent) error {
	for _, f := range intent.Files {
		current, err := digestOrEmpty(f.Path)
		if err != nil {
			return err
		}
		previous, err := digestOrEmpty(f.Path + previousSuffix)
		if err != nil {
			return err
		}
		// What is in place is the old file, or what the move put there
		// (the new file, or none yet); anything else is not the
		// migration's to replace.
		moved := current == "" || current == f.New
		switch {
		case current == f.Old:
		case moved && previous == f.Old && f.Old != "":
		case moved && f.Old == "":
		default:
			return domain.SecretsError(nil,
				"%s matches neither the secret state the migration started from nor the one it staged", f.Path).
				WithHint("%s records both digests; restore the file from a backup, then run the migration with --resume",
					m.s.intentPath())
		}
	}
	for _, f := range intent.Files {
		current, err := digestOrEmpty(f.Path)
		if err != nil {
			return err
		}
		if current == f.Old {
			continue
		}
		if f.Old == "" {
			if err := os.Remove(f.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return domain.SecretsError(err, "cannot remove %s", f.Path)
			}
			continue
		}
		if err := rename(f.Path+previousSuffix, f.Path); err != nil {
			return err
		}
	}
	// Durable before the record that explains them goes: the gate on
	// writes opens with it.
	for _, dir := range []string{filepath.Dir(m.s.identityFile), filepath.Dir(m.s.file)} {
		atomicfs.SyncDir(dir)
	}
	if err := m.Settle(ctx); err != nil {
		return err
	}
	return domain.SecretsError(nil, "the staged secret state was gone before the migration could move it, "+
		"so the keys it started from are back in place").
		WithHint("run `morzer secret recipients migrate --resume`: it stages the new keys again and moves them")
}

// PreviousLeft lists the old identity, state and sidecar a commit kept. A
// path there that is not a regular file is not one a commit wrote, so it is
// refused rather than listed for removal.
func (s *Store) PreviousLeft() ([]string, error) {
	var left []string
	for _, path := range s.migrated() {
		previous := path + previousSuffix
		info, err := os.Lstat(previous)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			continue
		case err != nil:
			return nil, domain.SecretsError(err, "cannot read %s", previous)
		case !info.Mode().IsRegular():
			return nil, domain.SecretsError(nil, "%s is not a regular file", previous).
				WithHint("a migration keeps only files there; move it aside, then run --finish again")
		}
		left = append(left, previous)
	}
	return left, nil
}

// FinishMigration removes what PreviousLeft lists, overwriting each file:
// the old identity is a private key (row 8). A file it cannot overwrite stays,
// and the error says which, so a second run can finish it.
func (s *Store) FinishMigration(ctx context.Context) error {
	release, err := s.exclusive(ctx)
	if err != nil {
		return err
	}
	defer release()
	left, err := s.PreviousLeft()
	if err != nil {
		return err
	}
	for _, path := range left {
		if err := atomicfs.RemoveOverwritten(path); err != nil {
			return err
		}
	}
	for _, dir := range []string{filepath.Dir(s.identityFile), filepath.Dir(s.file)} {
		atomicfs.SyncDir(dir)
	}
	return nil
}

// regularOrAbsent refuses a staged path that is anything but a regular file:
// promoted, a link would make the live identity or state whatever it points at.
func regularOrAbsent(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.SecretsError(err, "cannot read %s", path)
	}
	if !info.Mode().IsRegular() {
		return domain.SecretsError(nil, "%s is not a regular file", path).
			WithHint("move it aside, then run the migration again")
	}
	return nil
}

// Settle removes the intent record.
func (m *migration) Settle(ctx context.Context) error {
	if err := os.Remove(m.s.intentPath()); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return domain.SecretsError(err, "cannot remove %s", m.s.intentPath())
	}
	atomicfs.SyncDir(filepath.Dir(m.s.intentPath()))
	return nil
}

// Discard removes what Stage wrote. The staged identity is overwritten first:
// it is a private key nothing will use.
func (m *migration) Discard(ctx context.Context) error {
	if pending, err := m.s.MigrationPending(); err != nil || pending {
		if err != nil {
			return err
		}
		return domain.Internal(nil, "the staged secret state is being committed and is not discarded")
	}
	var errs []error
	for _, path := range m.s.migrated() {
		if err := atomicfs.RemoveWithOverwrite(path + stagedSuffix); err != nil && !errors.Is(err, fs.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// loadAnnotationsAt reads the sidecar at path. Unlike loadAnnotations, an
// unreadable one is an error: it is the staged set Verify checks against.
func (s *Store) loadAnnotationsAt(path string) (recipientAnnotations, error) {
	var out recipientAnnotations
	data, err := os.ReadFile(path)
	if err != nil {
		return out, domain.SecretsError(err, "cannot read %s", path)
	}
	if err := yaml.Unmarshal(data, &out); err != nil {
		return out, domain.SecretsError(err, "cannot read %s", path)
	}
	return out, nil
}

func digestOrEmpty(path string) (string, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", domain.SecretsError(err, "cannot read %s", path)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func rename(from, to string) error {
	if err := os.Rename(from, to); err != nil {
		return domain.SecretsError(err, "cannot move %s to %s", from, to)
	}
	return nil
}
