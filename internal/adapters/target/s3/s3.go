// Package s3 implements ports.BackupTarget for S3 and everything that speaks
// its API: MinIO, Cloudflare R2, Backblaze B2, and Google Cloud Storage's
// interoperability mode.
//
// One adapter for all of them, which is the whole reason to prefer the S3 API
// over native SDKs. A native GCS adapter would be a second large dependency for
// a second API, and interoperability mode already covers the operator who wants
// a bucket there. It waits for somebody to need a feature that mode lacks.
//
// TLS is verified, always, and there is no flag that disables it -- the same
// invariant release sources hold. A plaintext endpoint is allowed only when it
// is explicitly written as http://, which is what makes a MinIO container in a
// test suite usable without making an accident possible in production.
package s3

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
	"github.com/minio/minio-go/v7/pkg/s3utils"

	"github.com/morzecrew/morzer/internal/adapters/proxydial"
	"github.com/morzecrew/morzer/internal/adapters/target/blob"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Scheme is the URL scheme this target handles.
const Scheme = "s3"

// DefaultEndpoint is AWS S3, used when the credentials name no other.
const DefaultEndpoint = "s3.amazonaws.com"

// DefaultRegion is what an S3-compatible store that does not care is told.
const DefaultRegion = "us-east-1"

// Target is the object-store backup target.
//
// There is no client cache, deliberately. A cache would have to be keyed on
// what authenticated the client -- which means a secret access key in a map key
// that lives as long as the process, or a hash of one, which is the same thing
// wearing a hat. Building a client is cheap: minio.New assembles a struct and
// opens nothing. What is actually worth reusing is the connection pool, and
// that lives in the transport below, which is shared.
type Target struct {
	blob.Delegate

	mu sync.Mutex

	// transports is keyed by whether the endpoint is https, because the two
	// are not interchangeable: only the secure one carries a TLS
	// configuration.
	transports map[bool]http.RoundTripper

	// proxied are the pools of targets reached through proxies, one per
	// list of proxies (RFC 0066).
	proxied map[string]proxied
}

func New() *Target {
	t := &Target{}
	t.Delegate = blob.Delegate{Backup: t.openBackup, Object: t.openObject}
	return t
}

var (
	_ ports.BackupTarget = (*Target)(nil)
	_ ports.ObjectStore  = (*Target)(nil)
)

func (t *Target) Schemes() []string { return []string{Scheme} }

// openBackup and openObject are the two halves blob.Delegate asks for. Neither
// varies with write: a bucket is not something this creates.
func (t *Target) openBackup(ctx context.Context, ref ports.TargetRef, _ bool) (blob.Store, error) {
	return t.store(ctx, ref)
}

func (t *Target) openObject(_ context.Context, ref ports.TargetRef, _ bool) (blob.Store, error) {
	return t.bucket(ref)
}

// store builds the client, resolves the bucket and prefix out of the URL, and
// checks the bucket is there.
//
// The check belongs to the *backup* half. A push copies many files, so
// "NoSuchBucket" arriving in the middle of one reads as a transfer failure when
// it is a configuration mistake, and this turns it into the message an operator
// can act on -- at `backup target add`, where they are configuring it.
func (t *Target) store(ctx context.Context, ref ports.TargetRef) (*bucketStore, error) {
	store, err := t.bucket(ref)
	if err != nil {
		return nil, err
	}

	// One key listed under the target's own prefix rather than a HeadBucket.
	// S3 authorises HeadBucket by s3:ListBucket with no prefix, so a
	// credential whose ListBucket is limited to the installation's prefix,
	// which is what --prefix-only is for (RFC 0062 decision 3), was refused
	// here before the operation began. The listing needs exactly the grant
	// the operation after it does.
	exists := true
	for object := range store.client.ListObjectsIter(ctx, store.bucket, minio.ListObjectsOptions{
		Prefix: store.prefix, MaxKeys: 1,
	}) {
		if object.Err != nil {
			if minio.ToErrorResponse(object.Err).Code != "NoSuchBucket" {
				return nil, t.unreachable(ref, object.Err)
			}
			exists = false
		}
		break
	}
	if !exists {
		return nil, domain.BackupError(domain.ErrNotFound,
			"the bucket %q does not exist, or these credentials cannot see it", store.bucket).
			WithHint("create it first; the manager does not create buckets, because " +
				"a typo would silently make a new one and the backups would go " +
				"somewhere nobody is watching")
	}
	return store, nil
}

// bucket is the same without the probe, and the object-store half uses it.
//
// **Measured, RFC 0026 §10.3.** The probe was a HeadBucket then and is a
// listing now, and both need `s3:ListBucket`. Probing before a single-object
// write therefore made `s3:PutObject`-only credentials fail with "the bucket
// does not exist, or these credentials cannot see it" -- and those credentials
// are exactly what RFC 0026 §9 tells an operator to give a machine that
// publishes into a bucket its neighbours also write to. The mitigation the design rests on was not
// configurable, and the reason had nothing to do with the feature.
//
// Nothing is lost by skipping it here. These operations are one call each, so a
// missing bucket surfaces as that call's own error rather than mid-transfer,
// which is the entire argument for the probe. And the message an operator needs
// still arrives where they configure the target, because that path lists.
func (t *Target) bucket(ref ports.TargetRef) (*bucketStore, error) {
	bucket, prefix := ref.Bucket()
	if bucket == "" {
		return nil, domain.Usage("the s3:// backup target names no bucket").
			WithHint("write s3://bucket/prefix")
	}

	client, err := t.client(ref)
	if err != nil {
		return nil, err
	}
	return &bucketStore{
		client: client, bucket: bucket,
		prefix: strings.Trim(prefix, "/"), ref: ref, target: t,
	}, nil
}

func (t *Target) client(ref ports.TargetRef) (*minio.Client, error) {
	creds := ref.Credentials

	endpoint, secure, err := resolveEndpoint(creds.Endpoint)
	if err != nil {
		return nil, err
	}

	region := creds.Region
	if region == "" {
		region = DefaultRegion
	}

	var transport http.RoundTripper
	if len(ref.Proxies) > 0 {
		// Through a proxy, plaintext would let the proxy read every request
		// and answer a write it never forwarded (RFC 0066 decision 12).
		if !secure {
			return nil, domain.Usage("the backup target %s names a proxy, and its endpoint is plain http://", ref).
				WithHint("a proxy could read every request and forge a successful write; " +
					"use an https:// endpoint, or no proxy")
		}
		transport, err = t.proxiedTransport(ref.Proxies)
	} else {
		transport, err = t.sharedTransport(secure)
		transport = proxydial.Observing(transport)
	}
	if err != nil {
		return nil, err
	}

	// No credentials at all is a legitimate configuration -- an EC2
	// instance role, or a public MinIO in a test -- so it is passed through
	// rather than refused. What is refused is half a credential, which is
	// always a mistake and always confusing at the moment it fails.
	if (creds.AccessKeyID == "") != (creds.SecretAccessKey == "") {
		return nil, domain.BackupError(nil,
			"the credentials for this backup target have an access key id or a "+
				"secret access key, but not both").
			WithHint("both fields are needed; leave both empty to use the " +
				"instance's own role")
	}

	client, err := minio.New(endpoint, &minio.Options{
		Creds: providerFor(creds),
		// Always verified. There is no flag that reaches this, for the
		// same reason no flag skips a release's signature: a target
		// whose certificate is not checked is a target somebody else
		// can be.
		Secure:    secure,
		Region:    region,
		Transport: transport,
	})
	if err != nil {
		return nil, domain.BackupError(err, "cannot build a client for %s", endpoint)
	}
	return client, nil
}

// providerFor chooses how the client authenticates.
//
// Static credentials when the operator supplied any; the SDK's own chain --
// environment, then the instance role -- when they supplied none.
//
// NewStaticV4 with three empty strings was the bug: it is a *static provider
// holding nothing*, which signs nothing, so the documented "leave both empty to
// use the instance's own role" produced unauthenticated requests instead. On an
// EC2 instance with a role, that is a bucket refusing a backup for a reason the
// error could not explain.
func providerFor(creds ports.TargetCredentials) *credentials.Credentials {
	if creds.AccessKeyID != "" || creds.SecretAccessKey != "" {
		return credentials.NewStaticV4(creds.AccessKeyID, creds.SecretAccessKey, creds.SessionToken)
	}
	return credentials.NewChainCredentials([]credentials.Provider{
		&credentials.EnvAWS{},
		&credentials.EnvMinio{},
		&credentials.IAM{Client: &http.Client{Timeout: 10 * time.Second}},
	})
}

// sharedTransport is the one thing worth sharing between clients: the
// connection pool. It holds no credential.
//
// minio.DefaultTransport rather than a hand-rolled http.Transport, because the
// SDK's carries proxy support, connection tuning and TLS settings that a
// four-line struct silently drops -- and an operator behind a proxy would meet
// that as "cannot reach the backup target" with no hint that a proxy exists.
// One transport per configuration, not one overall: minio.DefaultTransport
// builds a TLS configuration only for the secure case, so a single cache handed
// a plaintext MinIO target's transport to the AWS target that followed it --
// dropping the minimum TLS version and any CA from SSL_CERT_FILE, and doing so
// depending on which target happened to be reached first.
func (t *Target) sharedTransport(secure bool) (http.RoundTripper, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if tr, ok := t.transports[secure]; ok {
		return tr, nil
	}
	tr, err := minio.DefaultTransport(secure)
	if err != nil {
		return nil, domain.BackupError(err, "cannot build the http transport for a backup target")
	}
	tr.ResponseHeaderTimeout = 60 * time.Second
	tr.IdleConnTimeout = 90 * time.Second

	if t.transports == nil {
		t.transports = map[bool]http.RoundTripper{}
	}
	t.transports[secure] = tr
	return tr, nil
}

// resolveEndpoint reads the endpoint override.
//
// A bare host means TLS. http:// is the one way to ask for plaintext, and it
// has to be written out: an operator who types it has said so, and nobody
// reaches it by default or by a flag.
func resolveEndpoint(raw string) (endpoint string, secure bool, err error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultEndpoint, true, nil
	}
	if !strings.Contains(raw, "://") {
		return raw, true, nil
	}

	u, parseErr := url.Parse(raw)
	if parseErr != nil || u.Host == "" {
		return "", false, domain.Usage("the backup target endpoint %q is not a URL", raw).
			WithHint("write a host like minio.example:9000, or https://minio.example")
	}

	// An endpoint is a host, not a URL with a path. The client would drop
	// anything after the host, so `https://proxy.example/s3` silently became
	// `proxy.example` -- requests reaching the wrong backend, and an error
	// message that could never explain why.
	if strings.Trim(u.Path, "/") != "" || u.RawQuery != "" || u.Fragment != "" {
		return "", false, domain.Usage(
			"the backup target endpoint %q has a path, query or fragment", raw).
			WithHint("an endpoint is a host and optional port; the bucket and prefix " +
				"come from the s3:// URL. A gateway that lives under a path is " +
				"not addressable this way")
	}

	switch u.Scheme {
	case "https":
		return u.Host, true, nil
	case "http":
		return u.Host, false, nil
	default:
		return "", false, domain.Usage(
			"the backup target endpoint %q uses the %q scheme", raw, u.Scheme).
			WithHint("an endpoint is https:// or, when you mean it, http://")
	}
}

func (t *Target) unreachable(ref ports.TargetRef, cause error) error {
	if none, ok := errors.AsType[*proxydial.Failed](cause); ok {
		return domain.BackupError(cause,
			"no proxy of the backup target %s answered: %s", ref, strings.Join(none.Failed, "; ")).
			WithHint("nothing was sent to the store directly; repair one of these paths and run it again")
	}
	if resp, ok := errors.AsType[minio.ErrorResponse](cause); ok {
		switch resp.Code {
		case "InvalidAccessKeyId", "SignatureDoesNotMatch", "AccessDenied":
			var refused error
			if resp.Code == "AccessDenied" {
				// A policy that does not grant the request, as a
				// file's permission error is: what tells a refusal
				// from a store that could not be reached.
				refused = fs.ErrPermission
			}
			return domain.BackupError(refused,
				"the backup target %s refused these credentials (%s)", ref, resp.Code).
				WithHint("check the secret named by --credentials; on a rebuilt " +
					"machine, pass them with --credentials-file instead")
		}
	}
	return domain.BackupError(cause, "cannot reach the backup target %s", ref).
		WithHint("check network access to the endpoint and that the bucket exists")
}

// bucketStore is blob.Store over a bucket and prefix.
type bucketStore struct {
	client *minio.Client
	bucket string
	prefix string
	ref    ports.TargetRef
	target *Target
}

var _ blob.Store = (*bucketStore)(nil)

func (s *bucketStore) Put(ctx context.Context, key string, r io.Reader, size int64) error {
	object, err := s.resolve(key)
	if err != nil {
		return err
	}

	// No `.partial` dance here, unlike the filesystem and SFTP stores: an
	// S3 PUT is atomic by definition, so a half-written object is not a
	// state this store can be in. An interrupted push leaves whole objects
	// and no manifest, which is what blob.Push relies on.
	if _, err := s.client.PutObject(ctx, s.bucket, object, r, size,
		minio.PutObjectOptions{ContentType: "application/octet-stream"}); err != nil {
		return s.target.unreachable(s.ref, err)
	}
	return nil
}

func (s *bucketStore) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	object, err := s.resolve(key)
	if err != nil {
		return nil, err
	}

	reader, err := s.client.GetObject(ctx, s.bucket, object, minio.GetObjectOptions{})
	if err != nil {
		return nil, s.target.unreachable(s.ref, err)
	}

	// GetObject is lazy: it reports nothing until the first read, so a
	// missing object would otherwise surface as a read error deep inside a
	// copy rather than as "there is no such backup".
	if _, err := reader.Stat(); err != nil {
		_ = reader.Close()
		if notFound(err) {
			return nil, fs.ErrNotExist
		}
		return nil, s.target.unreachable(s.ref, err)
	}
	return reader, nil
}

func (s *bucketStore) Keys(ctx context.Context, prefix string) ([]string, error) {
	search := s.prefix
	if prefix != "" {
		search = joinKey(s.prefix, prefix)
	}

	var out []string
	for object := range s.client.ListObjects(ctx, s.bucket, minio.ListObjectsOptions{
		Prefix:    search,
		Recursive: true,
	}) {
		if object.Err != nil {
			return nil, s.target.unreachable(s.ref, object.Err)
		}
		key := strings.TrimPrefix(strings.TrimPrefix(object.Key, s.prefix), "/")
		if key == "" {
			continue
		}
		// Filtered again after trimming, because a listing prefix is a
		// string match rather than a path one: asking for `20260101/`
		// and being handed `20260101-old/db.age` is a removal deleting a
		// neighbour's component. The other two stores match on the
		// trailing slash, and the contract says all three behave alike.
		if prefix != "" && !strings.HasPrefix(key, prefix) {
			continue
		}
		out = append(out, key)
	}

	slices.Sort(out)
	return out, nil
}

func (s *bucketStore) Delete(ctx context.Context, key string) error {
	object, err := s.resolve(key)
	if err != nil {
		return err
	}
	if err := s.client.RemoveObject(ctx, s.bucket, object,
		minio.RemoveObjectOptions{}); err != nil {
		if notFound(err) {
			return nil
		}
		return s.target.unreachable(s.ref, err)
	}
	return nil
}

var _ blob.BatchDeleter = (*bucketStore)(nil)

// DeleteBatch removes keys with S3's DeleteObjects, 1,000 to a request. An
// endpoint with none, GCS or one that answers NotImplemented, is reported
// unsupported, so blob deletes the keys one by one: the SDK's own single
// deletes for GCS report nothing for a key already absent. A key counts as
// removed only when the store says so: a request that failed stops the SDK,
// and the keys after it are never sent.
func (s *bucketStore) DeleteBatch(ctx context.Context, keys []string) (int, error) {
	if s3utils.IsGoogleEndpoint(*s.client.EndpointURL()) {
		return 0, errors.ErrUnsupported
	}
	objects := make([]string, len(keys))
	for i, key := range keys {
		object, err := s.resolve(key)
		if err != nil {
			if n, err := s.DeleteBatch(ctx, keys[:i]); err != nil {
				return n, err
			}
			return i, err
		}
		objects[i] = object
	}
	results, err := s.client.RemoveObjectsWithIter(ctx, s.bucket, func(yield func(minio.ObjectInfo) bool) {
		for _, object := range objects {
			if !yield(minio.ObjectInfo{Key: object}) {
				return
			}
		}
	}, minio.RemoveObjectsOptions{})
	if err != nil {
		return 0, s.target.unreachable(s.ref, err)
	}
	removed := make(map[string]bool, len(objects))
	failed := map[string]error{}
	var first error
	for r := range results {
		switch {
		case r.Err == nil || notFound(r.Err):
			removed[r.ObjectName] = true
		case minio.ToErrorResponse(r.Err).Code == "NotImplemented" && len(removed) == 0:
			return 0, errors.ErrUnsupported
		default:
			if first == nil {
				first = r.Err
			}
			if _, seen := failed[r.ObjectName]; !seen {
				failed[r.ObjectName] = r.Err
			}
		}
	}
	for i, object := range objects {
		if removed[object] {
			continue
		}
		cause := failed[object]
		if cause == nil {
			cause = first
		}
		if cause == nil {
			cause = errors.New("the store did not report the key removed")
		}
		return i, s.target.unreachable(s.ref, cause)
	}
	return len(objects), nil
}

// resolve joins a key onto the prefix and refuses one that escapes it.
//
// Object keys are not paths and `..` is a legal character sequence in one --
// which is exactly why it has to be refused here rather than assumed harmless.
// A manifest on a target is a file this manager may not have written, and its
// component paths decide what a fetch reads and what a removal deletes.
func (s *bucketStore) resolve(key string) (string, error) {
	if key == "" {
		return "", domain.BackupError(nil, "the backup names an empty component path")
	}
	// Components rather than a substring, so `notes..age` -- a legal name the
	// other transports accept -- does not make a backup restorable on one
	// target and not another.
	if strings.HasPrefix(key, "/") || blob.HasParentComponent(key) {
		return "", domain.BackupError(nil,
			"the backup names a component outside the target: %q", key).
			WithHint("this backup was not written by this manager; do not restore from it")
	}
	return joinKey(s.prefix, key), nil
}

func joinKey(parts ...string) string {
	kept := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.Trim(p, "/"); p != "" {
			kept = append(kept, p)
		}
	}
	return strings.Join(kept, "/")
}

func notFound(err error) bool {
	if resp, ok := errors.AsType[minio.ErrorResponse](err); ok {
		return resp.Code == "NoSuchKey" || resp.StatusCode == http.StatusNotFound
	}
	return false
}
