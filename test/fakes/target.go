package fakes

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/morzecrew/morzer/internal/adapters/target/blob"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// BackupTarget is an in-memory ports.BackupTarget.
//
// It runs the same blob choreography the real adapters do, over a map instead of
// a filesystem or a bucket. That is deliberate: a fake that reimplemented push
// and list would be a fake that could pass the contract suite while the shared
// code that decides whether an interrupted push is restorable went untested.
// Only the byte movement is faked.
type BackupTarget struct {
	// Scheme is what this fake answers for. Overridable so a registry test
	// can build two of them.
	Scheme string

	mu      sync.Mutex
	objects map[string][]byte

	// FailPushAt makes Put fail at the named key, which is how the suite
	// arranges a target that goes away mid-push.
	FailPushAt string

	// FailWith is the error every operation returns when set, which is how
	// the suite arranges a target that is simply unreachable.
	FailWith error

	// FailRemoveWith fails only removal, which is how the suite arranges a
	// target that accepts a push and refuses a prune -- the case that
	// separates "the backup is safe" from "the disk is tidy".
	FailRemoveWith error

	// FailDeleteWith fails only DeleteObject and DeleteObjects, which is
	// how the suite arranges a store that takes statements and refuses to
	// remove one (RFC 0082 decision 12). Every key asked for is still
	// logged in deletes.
	FailDeleteWith error
	deletes        []string
	requests       int

	// ListablePrefixes, when set, refuses a listing whose prefix matches
	// none of them, as a credential limited to one installation's prefixes
	// does (RFC 0062, RFC 0082). Each is an `s3:prefix` pattern: a listing
	// matches it when its prefix is the pattern, or when the pattern ends
	// in `*` and the prefix starts with the rest. Keys are relative to the
	// fake, so they carry the target's path. Reads and writes of a key are
	// not refused, so a test sees exactly which listings a command made.
	ListablePrefixes []string

	// Routes are the proxies the last request came with, none for a
	// direct one, logins resolved, as the adapter would be handed them
	// (RFC 0066), and Credentials the target's own that request came with.
	Routes      []ports.ProxyRoute
	Credentials ports.TargetCredentials

	// bytesRead counts what has been transferred *off* the target.
	//
	// It exists for one claim that cannot be tested any other way: that
	// fetching a single file out of a remote backup transfers that file
	// rather than the archive around it. A correct file obtained by
	// downloading fifty gigabytes passes every equality check and fails the
	// entire point of having the method.
	bytesRead int64
}

// BytesRead is how much has been transferred off this target.
func (t *BackupTarget) BytesRead() int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.bytesRead
}

// ResetBytesRead zeroes the counter, so a test can measure one operation
// rather than everything that set it up.
func (t *BackupTarget) ResetBytesRead() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.bytesRead = 0
}

func NewBackupTarget() *BackupTarget {
	return &BackupTarget{Scheme: "memory", objects: map[string][]byte{}}
}

var _ ports.BackupTarget = (*BackupTarget)(nil)

func (t *BackupTarget) Schemes() []string { return []string{t.Scheme} }

func (t *BackupTarget) Push(ctx context.Context, ref ports.TargetRef, localDir, id string) (ports.RemoteRef, error) {
	if t.FailWith != nil {
		return ports.RemoteRef{}, t.FailWith
	}
	return blob.Push(ctx, t.store(ctx, ref), ref, localDir, id)
}

func (t *BackupTarget) List(ctx context.Context, ref ports.TargetRef) ([]ports.BackupManifest, error) {
	if t.FailWith != nil {
		return nil, t.FailWith
	}
	return blob.List(ctx, t.store(ctx, ref))
}

func (t *BackupTarget) Fetch(ctx context.Context, ref ports.RemoteRef, destDir string) error {
	if t.FailWith != nil {
		return t.FailWith
	}
	return blob.Fetch(ctx, t.store(ctx, ref.Target), ref, destDir)
}

func (t *BackupTarget) FetchFile(ctx context.Context, ref ports.RemoteRef, name, destDir string) error {
	if t.FailWith != nil {
		return t.FailWith
	}
	return blob.FetchFile(ctx, t.store(ctx, ref.Target), ref, name, destDir)
}

func (t *BackupTarget) Verify(ctx context.Context, ref ports.RemoteRef) error {
	if t.FailWith != nil {
		return t.FailWith
	}
	return blob.Verify(ctx, t.store(ctx, ref.Target), ref)
}

func (t *BackupTarget) Remove(ctx context.Context, ref ports.RemoteRef) error {
	if t.FailWith != nil {
		return t.FailWith
	}
	if t.FailRemoveWith != nil {
		return t.FailRemoveWith
	}
	return blob.Remove(ctx, t.store(ctx, ref.Target), ref)
}

var _ ports.ObjectStore = (*BackupTarget)(nil)

func (t *BackupTarget) PutObject(ctx context.Context, ref ports.TargetRef, key string, data []byte) error {
	if t.FailWith != nil {
		return t.FailWith
	}
	return blob.PutObject(ctx, t.store(ctx, ref), key, data)
}

func (t *BackupTarget) ObjectKeys(ctx context.Context, ref ports.TargetRef, prefix string) ([]string, error) {
	if t.FailWith != nil {
		return nil, t.FailWith
	}
	return blob.ObjectKeys(ctx, t.store(ctx, ref), prefix)
}

func (t *BackupTarget) GetObject(ctx context.Context, ref ports.TargetRef, key string) ([]byte, error) {
	if t.FailWith != nil {
		return nil, t.FailWith
	}
	return blob.GetObject(ctx, t.store(ctx, ref), key)
}

func (t *BackupTarget) DeleteObject(ctx context.Context, ref ports.TargetRef, key string) error {
	t.mu.Lock()
	t.requests++
	t.mu.Unlock()
	return t.deleteKey(ctx, ref, key)
}

// DeleteObjects asks for keys in one request, as a store with a batch delete
// does, and removes them in order, stopping at the first that fails, which the
// port allows of one.
func (t *BackupTarget) DeleteObjects(ctx context.Context, ref ports.TargetRef, keys []string) (int, error) {
	t.mu.Lock()
	t.requests++
	t.mu.Unlock()
	for i, key := range keys {
		if err := t.deleteKey(ctx, ref, key); err != nil {
			return i, err
		}
	}
	return len(keys), nil
}

// DeleteRequests is how many delete requests the target was sent: one for each
// DeleteObject, and one for each DeleteObjects however many keys it held.
func (t *BackupTarget) DeleteRequests() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.requests
}

func (t *BackupTarget) deleteKey(ctx context.Context, ref ports.TargetRef, key string) error {
	t.mu.Lock()
	t.deletes = append(t.deletes, key)
	t.mu.Unlock()
	if t.FailWith != nil {
		return t.FailWith
	}
	if t.FailDeleteWith != nil {
		return t.FailDeleteWith
	}
	return blob.DeleteObject(ctx, t.store(ctx, ref), key)
}

// Deletes are the keys a delete was asked for, refused ones included, in the
// order they were asked.
func (t *BackupTarget) Deletes() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.deletes)
}

// PutObjects writes and deletes in order, as an object store does.
func (t *BackupTarget) PutObjects(ctx context.Context, ref ports.TargetRef, changes []ports.ObjectChange) error {
	for _, c := range changes {
		var err error
		if c.Data == nil {
			err = t.DeleteObject(ctx, ref, c.Key)
		} else {
			err = t.PutObject(ctx, ref, c.Key, c.Data)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// Objects returns the keys currently held, sorted. For assertions about what a
// half-finished push left behind.
func (t *BackupTarget) Objects() []string {
	t.mu.Lock()
	defer t.mu.Unlock()

	out := slices.Sorted(maps.Keys(t.objects))
	return out
}

// SetObject writes an object directly, bypassing Push.
//
// It arranges the one state a well-behaved client cannot produce and a target
// can still be in: an object sitting under a backup's prefix that the backup's
// own manifest does not name. That is a botched sync, or an attacker with
// write access to the bucket — and it is the state that makes "fetch this
// named file" different from "fetch a file belonging to this backup".
func (t *BackupTarget) SetObject(key string, data []byte) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.objects[key] = data
}

// Object returns one stored object, so a test can measure a specific one
// rather than inferring its size.
func (t *BackupTarget) Object(key string) ([]byte, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	data, ok := t.objects[key]
	return data, ok
}

// store namespaces the map by target path, so one fake can answer for several
// configured targets the way a real adapter does.
func (t *BackupTarget) store(ctx context.Context, ref ports.TargetRef) blob.Store {
	t.mu.Lock()
	t.Routes, t.Credentials = ref.Proxies, ref.Credentials
	t.mu.Unlock()
	// A real adapter reports the proxy that carried each request (RFC
	// 0066); this one reports the first, which is the one that answers.
	if len(ref.Proxies) > 0 {
		if observe := ports.ProxyObserverFrom(ctx); observe != nil {
			observe(1, ref.Proxies[0].URL, false)
		}
	}
	return &memStore{target: t, prefix: strings.Trim(ref.Path, "/") + "/"}
}

type memStore struct {
	target *BackupTarget
	prefix string
}

func (s *memStore) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	if s.target.FailPushAt != "" && strings.HasSuffix(key, s.target.FailPushAt) {
		return domain.BackupError(nil, "the target went away while writing %s", key)
	}

	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	s.target.mu.Lock()
	defer s.target.mu.Unlock()
	s.target.objects[s.prefix+key] = data
	return nil
}

func (s *memStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	s.target.mu.Lock()
	defer s.target.mu.Unlock()

	data, ok := s.target.objects[s.prefix+key]
	if !ok {
		// fs.ErrNotExist, because blob distinguishes "not there" from
		// "unreachable" and so must every adapter.
		return nil, fs.ErrNotExist
	}
	// Counted on handing the bytes over rather than as they are consumed:
	// what a test asks is how much the target was made to serve, and a
	// caller that reads half an object still cost the transfer.
	s.target.bytesRead += int64(len(data))
	return io.NopCloser(bytes.NewReader(data)), nil
}

func (s *memStore) Keys(ctx context.Context, prefix string) ([]string, error) {
	s.target.mu.Lock()
	defer s.target.mu.Unlock()

	if listed := s.prefix + prefix; s.target.ListablePrefixes != nil &&
		!slices.ContainsFunc(s.target.ListablePrefixes, func(pattern string) bool {
			if rest, wild := strings.CutSuffix(pattern, "*"); wild {
				return strings.HasPrefix(listed, rest)
			}
			return listed == pattern
		}) {
		return nil, domain.BackupError(nil, "access denied listing %s", listed)
	}

	var out []string
	for key := range s.target.objects {
		rel, ok := strings.CutPrefix(key, s.prefix)
		if !ok || !strings.HasPrefix(rel, prefix) {
			continue
		}
		out = append(out, rel)
	}
	sort.Strings(out)
	return out, nil
}

func (s *memStore) Delete(ctx context.Context, key string) error {
	s.target.mu.Lock()
	defer s.target.mu.Unlock()
	delete(s.target.objects, s.prefix+key)
	return nil
}
