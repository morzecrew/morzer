// Package gitrepo is a git repository as a store of small objects: the
// desired-state documents an authority writes for a machine, and the row and
// facts a machine publishes (RFC 0069). Never backups: it has no BackupTarget
// half, and only the object registry holds it (decision 1).
//
// Each writer has a ref of its own, named by a key's first three segments:
// refs/heads/state/<product>/<installation-id> is the authority's, and
// refs/heads/fleet/<product>/<installation-id> the machine's. Inside each
// commit the files sit at the keys an object store uses. A write replaces its
// ref with one parentless commit, pushed with a lease on the tip it read, so
// no ref keeps history and none is overwritten blind (decisions 3, 13, 21).
//
// Nothing the repository serves is trusted: the documents, rows and facts it
// carries are signed and checked above this layer, exactly as an object
// store's are (decision 2). What this layer guarantees is that a server
// cannot make it hold more than the bounds below (decision 14).
package gitrepo

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/go-git/go-git/v5/plumbing"
	gitssh "github.com/go-git/go-git/v5/plumbing/transport/ssh"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// The bounds a fetch is held to while it streams (decision 14): the pack on
// the wire, everything it inflates to, and how many objects it may hold.
// Each object is held to ports.MaxObjectBytes as well.
const (
	MaxPackBytes     = 16 << 20
	MaxInflatedBytes = 16 << 20
	maxPackObjects   = 8192
	maxTreeEntries   = 8192

	// listBatch is how many refs a listing fetches at once (decision 17),
	// and maxListingBytes what one listing keeps across its batches: refs
	// past it read as too large, as one past a fetch's bounds does.
	listBatch       = 64
	maxListingBytes = 256 << 20
)

// ErrTooLarge is a fetch refused at a bound. A listing splits around it; a
// single ref past it reads as too large to the caller.
var ErrTooLarge = errors.New("the repository answered with more than this manager reads")

func init() {
	// A pinned target is reached at the host and port its URL names. The
	// machine's ssh_config, which go-git reads by default, could otherwise
	// send it elsewhere.
	gitssh.DefaultSSHConfig = nil
}

// Target is the adapter. It remembers each ref it read within a command, so
// a key listed and then read is fetched once, and a write leases the tip the
// read saw.
type Target struct {
	mu    sync.Mutex
	snaps map[string]*snapshot
	roots *x509.CertPool
}

// Option configures the adapter.
type Option func(*Target)

// WithRootCAs trusts pool in place of the system's roots: a test's own
// server, which no system trusts. Production passes no option, and checks
// every server against the system's roots with no way to turn that off.
func WithRootCAs(pool *x509.CertPool) Option { return func(t *Target) { t.roots = pool } }

// snapshot is a ref as one fetch found it: its tip (zero when absent) and its
// files, or the error a ref past the bounds reads as.
type snapshot struct {
	tip   plumbing.Hash
	files map[string][]byte
	err   error
}

var (
	_ ports.ObjectStore = (*Target)(nil)
	_ ports.RefTips     = (*Target)(nil)
)

// New returns the adapter.
func New(opts ...Option) *Target {
	t := &Target{snaps: map[string]*snapshot{}}
	for _, o := range opts {
		o(t)
	}
	return t
}

// Schemes are git+https and git+ssh.
func (t *Target) Schemes() []string { return slices.Clone(domain.GitSchemes) }

// refFor names the ref key lives under: its first three segments, which must
// be state or fleet, a product and an installation id (decision 3).
func refFor(key string) (plumbing.ReferenceName, error) {
	parts := strings.Split(strings.Trim(key, "/"), "/")
	if len(parts) < 3 {
		return "", domain.Internal(nil, "%q names no ref of a git target", key)
	}
	if parts[0] != "state" && parts[0] != domain.FleetPrefix {
		return "", domain.Internal(nil, "%q is neither sync documents nor a fleet row", key)
	}
	for _, p := range parts[1:3] {
		if !validComponent(p) {
			return "", domain.ValidationError(nil, "%q cannot name a git ref", p)
		}
	}
	return plumbing.ReferenceName("refs/heads/" + strings.Join(parts[:3], "/")), nil
}

// validComponent is a ref component git accepts and a product name or an
// installation id can be.
func validComponent(s string) bool {
	if s == "" || strings.HasPrefix(s, ".") || strings.HasSuffix(s, ".lock") || strings.Contains(s, "..") {
		return false
	}
	for _, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.'
		if !ok {
			return false
		}
	}
	return true
}

func cacheKey(ref ports.TargetRef, name plumbing.ReferenceName) string {
	return ref.Canonical() + "\x00" + name.String()
}

func (t *Target) cached(ref ports.TargetRef, name plumbing.ReferenceName) (*snapshot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	s, ok := t.snaps[cacheKey(ref, name)]
	return s, ok
}

func (t *Target) remember(ref ports.TargetRef, name plumbing.ReferenceName, s *snapshot) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.snaps[cacheKey(ref, name)] = s
}

// snapshotOf is the ref as this command last read it, fetched now if it has
// not been.
func (t *Target) snapshotOf(ctx context.Context, ref ports.TargetRef, name plumbing.ReferenceName) (*snapshot, error) {
	if s, ok := t.cached(ref, name); ok {
		return s, nil
	}
	got, err := t.fetchRefs(ctx, ref, []plumbing.ReferenceName{name})
	if errors.Is(err, ErrTooLarge) {
		// Remembered as such, with the tip it is at: its keys read as too
		// large, a write over it is refused rather than fetched again, and
		// an unchanged tip keeps it remembered.
		s := &snapshot{err: err}
		if g := got[name]; g != nil {
			s.tip = g.tip
		}
		t.remember(ref, name, s)
		return s, nil
	}
	if err != nil {
		return nil, err
	}
	s := got[name]
	t.remember(ref, name, s)
	return s, nil
}

// ObjectKeys lists the keys under prefix. A prefix inside one ref reads that
// ref; a shorter one, such as "fleet", reads every ref under it in batches
// (decision 17), and a ref past the bounds lists the fleet row it would hold,
// whose read then fails as too large, so one writer cannot hide the rest.
func (t *Target) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	prefix = strings.Trim(prefix, "/")
	var names []plumbing.ReferenceName
	if strings.Count(prefix, "/") >= 2 {
		name, err := refFor(prefix)
		if err != nil {
			return nil, err
		}
		names = []plumbing.ReferenceName{name}
	} else {
		under := "refs/heads/"
		if prefix != "" {
			under += prefix + "/"
		}
		listed, err := t.listRefs(ctx, ref, under)
		if err != nil {
			return nil, err
		}
		names = listed
	}
	var missing []plumbing.ReferenceName
	for _, n := range names {
		if _, ok := t.cached(ref, n); !ok {
			missing = append(missing, n)
		}
	}
	if len(missing) == 1 && len(names) == 1 {
		if _, err := t.snapshotOf(ctx, ref, missing[0]); err != nil {
			return nil, err
		}
	} else if len(missing) > 0 {
		got, err := t.fetchBatched(ctx, ref, missing)
		if err != nil {
			return nil, err
		}
		for n, s := range got {
			t.remember(ref, n, s)
		}
	}

	var out []string
	for _, n := range names {
		s, _ := t.cached(ref, n)
		if s == nil {
			continue
		}
		if s.err != nil {
			if key := strings.TrimPrefix(n.String(), "refs/heads/") + "/" + domain.FleetFileName; strings.HasPrefix(key, domain.FleetPrefix+"/") {
				out = append(out, key)
			} else if len(names) == 1 {
				return nil, s.err
			}
			continue
		}
		for key := range s.files {
			if prefix == "" || key == prefix || strings.HasPrefix(key, prefix+"/") {
				out = append(out, key)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// GetObject reads one key, from the ref's snapshot.
func (t *Target) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	name, err := refFor(key)
	if err != nil {
		return nil, err
	}
	s, err := t.snapshotOf(ctx, ref, name)
	if err != nil {
		return nil, err
	}
	if s.err != nil {
		return nil, fmt.Errorf("%w: %w", ports.ErrObjectTooLarge, s.err)
	}
	data, ok := s.files[strings.Trim(key, "/")]
	if !ok {
		return nil, fmt.Errorf("%s: %w", key, fs.ErrNotExist)
	}
	return slices.Clone(data), nil
}

// PutObject is PutObjects of one key.
func (t *Target) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	if data == nil {
		data = []byte{}
	}
	return t.PutObjects(ctx, ref, []ports.ObjectChange{{Key: key, Data: data}})
}

// DeleteObject is PutObjects deleting one key; an absent key is no error.
func (t *Target) DeleteObject(ctx context.Context, ref ports.TargetRef, key string) error {
	return t.PutObjects(ctx, ref, []ports.ObjectChange{{Key: key}})
}

// DeleteObjects is PutObjects deleting every key, in one commit: all of them
// or none.
func (t *Target) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	changes := make([]ports.ObjectChange, len(keys))
	for i, key := range keys {
		changes[i] = ports.ObjectChange{Key: key}
	}
	if err := t.PutObjects(ctx, ref, changes); err != nil {
		return 0, err
	}
	return len(keys), nil
}

// PutObjects applies every change to the ref's files as this command read
// them, and replaces the ref with one parentless commit of the result, pushed
// with a lease on the tip that read saw (decisions 3, 4, 13, 21); a result
// with no files deletes the ref, on the same lease. The pack leaves out the
// blobs that tip holds. Every key must be under one ref. A ref that cannot be read fails the write: this
// credential reads, so a failed read is never taken for a first publish.
func (t *Target) PutObjects(ctx context.Context, ref ports.TargetRef, changes []ports.ObjectChange) error {
	if len(changes) == 0 {
		return nil
	}
	name, err := refFor(changes[0].Key)
	if err != nil {
		return err
	}
	for _, c := range changes[1:] {
		other, err := refFor(c.Key)
		if err != nil {
			return err
		}
		if other != name {
			return domain.Internal(nil, "one change to a git target writes %s and %s, two refs", name, other)
		}
	}
	s, err := t.snapshotOf(ctx, ref, name)
	if err != nil {
		return err
	}
	if s.err != nil {
		return domain.ValidationError(s.err, "%s on %s is past what this manager reads, so it is not replaced", name, ref)
	}
	files := make(map[string][]byte, len(s.files)+len(changes))
	for k, v := range s.files {
		files[k] = v
	}
	for _, c := range changes {
		key := strings.Trim(c.Key, "/")
		if c.Data == nil {
			delete(files, key)
			continue
		}
		if len(c.Data) > ports.MaxObjectBytes {
			return domain.ValidationError(ports.ErrObjectTooLarge, "%s is larger than this manager writes", key)
		}
		files[key] = slices.Clone(c.Data)
	}
	// Unchanged is done, but for a ref already holding no file, as an
	// older manager's removal left one: that ref is deleted.
	if mapsEqual(files, s.files) && (len(files) > 0 || s.tip.IsZero()) {
		return nil
	}
	// A ref a reader could not fetch back would stop every later read and
	// write of it, so a write is held to the reader's bound, with room for
	// the trees and the commit.
	if err := fitsAReader(files); err != nil {
		return domain.ValidationError(ports.ErrObjectTooLarge, "%s on %s %s", name, ref, err)
	}
	installation := strings.Split(strings.TrimPrefix(name.String(), "refs/heads/"), "/")[2]
	tip, err := t.push(ctx, ref, name, s.tip, files, s.files, installation)
	if err != nil {
		// What the ref holds now is not known; the next read asks again.
		t.forget(ref, name)
		return err
	}
	t.remember(ref, name, &snapshot{tip: tip, files: files})
	return nil
}

// fitsAReader holds a write to every bound a fetch enforces (decision 14):
// the bytes it inflates to, with room for the trees and the commit, and the
// objects in its pack, every blob, tree and the commit, which are two more
// than the tree entries a walk visits, so that bound holds too. A ref past
// either could not be read back, and nothing could read it to replace it.
func fitsAReader(files map[string][]byte) error {
	total := 0
	dirs := map[string]bool{}
	for name, data := range files {
		total += len(data)
		for dir := path.Dir(name); dir != "." && !dirs[dir]; dir = path.Dir(dir) {
			dirs[dir] = true
		}
	}
	objects := len(files) + len(dirs) + 2 // the root tree and the commit
	switch {
	case total > MaxInflatedBytes-1<<20:
		return fmt.Errorf("would hold %d bytes, more than a reader fetches", total)
	case objects > min(maxPackObjects, maxTreeEntries):
		return fmt.Errorf("would hold %d objects, more than a reader takes", objects)
	}
	return nil
}

func (t *Target) forget(ref ports.TargetRef, name plumbing.ReferenceName) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.snaps, cacheKey(ref, name))
}

func mapsEqual(a, b map[string][]byte) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		w, ok := b[k]
		if !ok || string(v) != string(w) {
			return false
		}
	}
	return true
}

// PrefixTip asks the repository for the one ref prefix is under and reads
// nothing else (§5.4): the tick's "has it moved". Empty when the ref is not
// there. Always asked of the server, never of this command's snapshot.
func (t *Target) PrefixTip(ctx context.Context, ref ports.TargetRef, prefix string) (string, error) {
	name, err := refFor(prefix)
	if err != nil {
		return "", err
	}
	tip, err := t.lsRef(ctx, ref, name)
	if err != nil {
		return "", err
	}
	// The server's answer outranks what this process read before: a ref
	// that moved since is read afresh by whatever reads it next.
	if s, ok := t.cached(ref, name); ok && s.tip != tip {
		t.forget(ref, name)
	}
	if tip.IsZero() {
		return "", nil
	}
	return tip.String(), nil
}
