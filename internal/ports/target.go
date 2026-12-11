package ports

import (
	"context"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"strings"

	"github.com/morzecrew/morzer/internal/domain"
)

// BackupTarget is somewhere a backup can be kept that is not this machine.
//
// The port exists because every backup this manager takes is otherwise on the
// disk that will fail: `hookbackup` writes under BackupsDir(), retention prunes
// there, doctor checks freshness there, and restore reads from there. A target
// is the copy that survives the machine.
//
// One adapter per scheme, selected by a registry, exactly like ReleaseSource --
// so adding a transport is an adapter and one line of wiring rather than a
// branch in the lifecycle layer.
//
// Invariants every adapter is held to by the contract suite:
//   - the manifest is written last, so a half-finished push is invisible to
//     List rather than looking like a backup somebody could restore;
//   - List reads only backup.json, which is the one plaintext file in a
//     backup, so enumerating a target costs no decryption and works from a
//     machine that has lost its key;
//   - Push is idempotent: pushing the same backup twice leaves one copy;
//   - nothing is ever encrypted here. A backup arrives encrypted to the
//     deployment's own age recipients, and a target that encrypted again would
//     be a second answer to "who can read this".
type BackupTarget interface {
	// Schemes are the URL schemes this target handles: "file", "ssh", "s3".
	Schemes() []string

	// Push copies a local backup directory to the target and returns the
	// reference that will find it again.
	Push(ctx context.Context, target TargetRef, localDir, id string) (RemoteRef, error)

	// List enumerates what is there, reading each backup.json without
	// transferring anything else.
	List(ctx context.Context, target TargetRef) ([]BackupManifest, error)

	// Fetch copies one backup down into destDir, which the caller owns.
	Fetch(ctx context.Context, ref RemoteRef, destDir string) error

	// FetchFile copies one named file out of a remote backup into destDir,
	// along with the backup's own manifest.
	//
	// It exists so that recovering an *identity* from a remote backup costs
	// kilobytes rather than the whole archive: a 4 KB document should not
	// cost 50 GB and an hour, least of all during an incident.
	//
	// Not a new capability, which is why it is a small addition: List
	// already reads one named object per backup without transferring the
	// rest, and this is the same mechanism with the filename as a
	// parameter.
	//
	// The manifest travels with it because a named key is not a bound file.
	// Nothing in "fetch export.yaml.age from backup X" establishes that the
	// bytes belong to backup X -- an attacker with write access to the
	// target, or a botched sync, can put another installation's file there
	// -- and backup.json records every component's digest over the stored
	// bytes, so the caller can check the binding without a key.
	FetchFile(ctx context.Context, ref RemoteRef, name, destDir string) error

	// Verify reads a backup back off the target and checks its checksums,
	// writing nothing.
	//
	// A full transfer, which is the honest cost of the claim: a backup
	// nobody has read back is a hope, and that does not stop being true
	// because the backup is in a bucket. It needs no key -- the checksums
	// are of the stored bytes.
	Verify(ctx context.Context, ref RemoteRef) error

	// Remove deletes one backup. Retention calls it; nothing else does.
	Remove(ctx context.Context, ref RemoteRef) error
}

// ObjectStore is a target that can also hold objects which are not backups.
//
// A second interface rather than two more methods on BackupTarget, which is
// what RFC 0025 decision 5 requires of the registry's third consumer: release
// sources, then backup targets, then attestations. The reason is not tidiness.
// Everything a BackupTarget does is defined in terms of a backup -- Push reads
// the manifest to decide what to copy, List reports one entry per manifest,
// Remove is called by retention counting backups. An attestation has no
// manifest and must never be offered by `backup list`, restored from, or pruned
// as though it were a copy of the data. Widening BackupTarget with a method
// that writes arbitrary bytes would have left all of that true by accident and
// wrong the first time somebody's retention ran.
//
// Four methods, and the fourth arrived the way GetObject did, below: when
// something needed it. An audit record is not something this manager deletes
// remotely, and a fleet row is replaced in place rather than removed, so for a
// long time nothing did. `state publish` does: a desired-state document is a
// pair written once and never replaced, and the authority keeps only the
// newest few (RFC 0057 decision 26). This project has twice found a port fully
// specified and never exercised (RFC 0015's Notifier, 0021's Logs); an unused
// method is a claim nothing tests.
//
// GetObject was the third, and it was added when something needed it rather
// than in anticipation -- which is the rule this comment used to state in the
// other direction. RFC 0025 read statements from the machine that wrote them,
// so a reader was a method nothing exercised; RFC 0026's `fleet ls` reads rows
// off a target from a laptop that holds no installation, and there is no other
// way to do that. `BackupTarget.FetchFile` is not one: it is defined in terms
// of a backup, resolves its key under a backup id, and carries the backup's
// manifest along to bind the two -- all of which is exactly right for a backup
// component and meaningless for an object that belongs to no backup.
//
// Implemented by the transports that can (all three today) and reached through
// the registry, which refuses by name when the selected one cannot.
type ObjectStore interface {
	// PutObject writes data at key, replacing whatever was there.
	//
	// Keys are slash-separated and relative to the target's own root, the
	// same namespace backups live in -- so a caller picks a prefix that
	// cannot collide with a backup id.
	PutObject(ctx context.Context, target TargetRef, key string, data []byte) error

	// ObjectKeys lists everything under prefix, as keys relative to the
	// target's root.
	//
	// A prefix that is not there yields nothing rather than an error: that
	// is the state before the first push, and the caller asking is usually
	// asking precisely because it may never have happened.
	ObjectKeys(ctx context.Context, target TargetRef, prefix string) ([]string, error)

	// GetObject reads back what is at key.
	//
	// Bytes rather than an io.ReadCloser, and that is the contract rather
	// than a convenience: every object this port carries is a small
	// document, and a caller handed a stream is a caller that has to
	// remember to bound it. Refused above MaxObjectBytes -- a target is a
	// medium this manager does not control, and `fleet ls` walks every key
	// under a shared prefix, so one object nobody wrote must not be able to
	// exhaust the laptop reading the fleet.
	//
	// A key that is not there returns an error satisfying
	// errors.Is(err, fs.ErrNotExist), because "nothing has been published
	// here" and "the bucket is unreachable" send a reader to different
	// places -- and because the publisher's read-before-write needs to tell
	// a first publish from a target it cannot read.
	GetObject(ctx context.Context, target TargetRef, key string) ([]byte, error)

	// DeleteObject removes what is at key. One already absent is not an
	// error: a prune that stopped part way is run again, and meets the
	// objects it removed the first time.
	DeleteObject(ctx context.Context, target TargetRef, key string) error

	// DeleteObjects removes keys in as few requests as the store allows
	// (S3's DeleteObjects takes 1,000 a request), and one by one in the
	// order given where it has no such request. Keys of one call go in no
	// order among themselves, so a caller that needs one key gone before
	// another asks in two calls. An absent key is not an error. It reports
	// how many keys, from the first, are known removed: on an error,
	// keys[n] is the key that failed, and a key after it may be gone or not.
	DeleteObjects(ctx context.Context, target TargetRef, keys []string) (int, error)

	// PutObjects writes and deletes keys as one change where the store can
	// (a git repository: one commit and one push), and otherwise in the
	// order given, as callers write them one by one (RFC 0069 decision 4).
	// A nil Data deletes the key. On a git repository every key must be
	// under one ref.
	PutObjects(ctx context.Context, target TargetRef, changes []ObjectChange) error
}

// ObjectChange is one key PutObjects writes, or deletes when Data is nil.
type ObjectChange struct {
	Key  string
	Data []byte
}

// RefTips is the half of an object store whose keys live under refs that
// say when anything under them changed: a git repository (RFC 0069 §5.4).
type RefTips interface {
	// PrefixTip names the commit everything under prefix is at, asking for
	// that one ref and reading nothing else; empty when nothing is there.
	PrefixTip(ctx context.Context, target TargetRef, prefix string) (string, error)
}

// MaxObjectBytes bounds a single object read back off a target.
//
// The same bound a fetched backup manifest already gets, for the same reason
// and against the same threat: kilobytes of JSON are what is expected, the
// medium is one somebody else may be able to write to, and the reader is often
// a machine in the middle of an incident.
const MaxObjectBytes = 1 << 20

// ErrObjectTooLarge is GetObject refusing an object over MaxObjectBytes. A
// reader walking a prefix other writers reach tells it apart from a read that
// failed: the object is there, and it is not one this manager wrote.
var ErrObjectTooLarge = errors.New("the object is larger than this manager reads")

// TargetRef is a normalized backup target reference: where, plus what it takes
// to get in.
//
// It carries credentials rather than naming them because the adapter must not
// know that a secret store exists -- resolving the name is the lifecycle
// layer's job, and it is the one place that can also read them from a flag or
// from the environment when the secret store is on the machine that died.
type TargetRef struct {
	// Scheme selects the adapter.
	Scheme string

	// Host is the remote host, empty for file://.
	Host string

	// Path is the directory or key prefix backups live under. For s3:// the
	// first segment is the bucket.
	Path string

	// User is the login name for transports that have one.
	User string

	// URL is the reference as the operator wrote it, for messages. Never
	// carries a credential: TargetURL refuses one.
	URL string

	// Credentials authenticate to the target. Empty for file://, which is
	// why file:// is the transport a recovery can always reach.
	Credentials TargetCredentials

	// Proxies are what every request to the target goes through, tried in
	// order (RFC 0066). Empty connects to the store directly.
	Proxies []ProxyRoute
}

// ProxyRoute is one proxy a target is reached through, with its login.
type ProxyRoute struct {
	URL      string
	Username string
	Password string
}

// String names the proxy and whether it has a login, never the login.
func (p ProxyRoute) String() string {
	if p.Username == "" && p.Password == "" {
		return p.URL
	}
	return p.URL + " (login <set>)"
}

// GoString is String, for %#v.
func (p ProxyRoute) GoString() string { return p.String() }

// ProxyObserver hears, for each request to a target through a proxy, the
// 1-based position of the proxy that carries it, its URL, and whether the
// connection was already open. A target a proxy can reach reports a request
// none of its proxies carried too, at position 0 with no URL: one made
// directly, or through a proxy the environment names, which has no position.
type ProxyObserver func(position int, proxyURL string, reused bool)

type proxyObserverKey struct{}

// WithProxyObserver adds observe to the proxy observers ctx carries.
func WithProxyObserver(ctx context.Context, observe ProxyObserver) context.Context {
	if previous := ProxyObserverFrom(ctx); previous != nil {
		next := observe
		observe = func(position int, proxyURL string, reused bool) {
			previous(position, proxyURL, reused)
			next(position, proxyURL, reused)
		}
	}
	return context.WithValue(ctx, proxyObserverKey{}, observe)
}

// ProxyObserverFrom is the observer ctx carries, or nil.
func ProxyObserverFrom(ctx context.Context) ProxyObserver {
	observe, _ := ctx.Value(proxyObserverKey{}).(ProxyObserver)
	return observe
}

// Redact scrubs out of s every secret the reference is reached with: its
// credentials' and each proxy's password. A message about a target can quote
// an error from code that was handed them, so it is scrubbed here rather than
// trusting a log handler to have been told of each.
func (r TargetRef) Redact(s string) string {
	secrets := r.Credentials.Redactions()
	for _, p := range r.Proxies {
		if p.Password != "" {
			secrets = append(secrets, p.Password)
		}
	}
	// Longest first, so a secret inside a longer one cannot leave part of it.
	slices.SortFunc(secrets, func(a, b string) int { return len(b) - len(a) })
	for _, secret := range secrets {
		s = strings.ReplaceAll(s, secret, domain.Redacted)
	}
	return s
}

// String is what an operator wrote, for messages. Canonical is for comparison.
func (r TargetRef) String() string {
	if r.URL != "" {
		return r.URL
	}
	return r.Canonical()
}

// Canonical is the target's identity, independent of how it was spelled.
func (r TargetRef) Canonical() string {
	out := r.Scheme + "://"
	if r.User != "" {
		out += r.User + "@"
	}
	return out + r.Host + r.Path
}

// Under is the same target with prefix below its path, so an adapter handed it
// reads and writes there as it would at a root (RFC 0062 decision 10).
//
// URL is kept, so a message still names the target the operator configured.
// Canonical is not, which is why nothing keys on the Canonical of a ref built
// here: the push record and `doctor` key on the configured target's.
func (r TargetRef) Under(prefix string) TargetRef {
	if r.URL == "" {
		r.URL = r.Canonical()
	}
	r.Path = strings.TrimRight(r.Path, "/") + "/" + strings.Trim(prefix, "/")
	return r
}

// Bucket returns the first path segment, which is the bucket for object
// stores, and the prefix under it.
func (r TargetRef) Bucket() (bucket, prefix string) {
	trimmed := strings.Trim(r.Path, "/")
	if trimmed == "" {
		return "", ""
	}
	bucket, prefix, _ = strings.Cut(trimmed, "/")
	return bucket, prefix
}

// TargetCredentials is everything any transport needs to authenticate.
//
// One struct rather than a per-scheme type because it is stored as one secret
// document and resolved in one place. An adapter reads the fields it
// understands and refuses when a field it requires is empty, which is a better
// failure than a type assertion at the registry boundary.
type TargetCredentials struct {
	// AccessKeyID and SecretAccessKey authenticate to an object store.
	AccessKeyID     string `yaml:"access_key_id" json:"access_key_id,omitempty"`
	SecretAccessKey string `yaml:"secret_access_key" json:"secret_access_key,omitempty"`
	SessionToken    string `yaml:"session_token" json:"session_token,omitempty"`

	// Region is the object store's region. Defaults per adapter.
	Region string `yaml:"region" json:"region,omitempty"`

	// Endpoint overrides the object store's host, which is what makes one
	// s3 adapter answer for MinIO, R2, B2 and GCS interoperability mode.
	Endpoint string `yaml:"endpoint" json:"endpoint,omitempty"`

	// PrivateKey is an OpenSSH private key, in PEM form.
	PrivateKey string `yaml:"private_key" json:"private_key,omitempty"`

	// Passphrase decrypts PrivateKey when it is encrypted.
	Passphrase string `yaml:"passphrase" json:"passphrase,omitempty"`

	// KnownHosts pins the target's host key, in the format of an OpenSSH
	// known_hosts file.
	//
	// Required for ssh://, with no flag to disable it. A target that accepts
	// any host key is a target that can be replaced by whoever is on the
	// path -- and the backup would then be pushed to a machine of their
	// choosing, which is the only way a backup encrypted to this
	// deployment's recipients can still hurt someone.
	KnownHosts string `yaml:"known_hosts" json:"known_hosts,omitempty"`

	// Username and Token log in to a git+https:// repository (RFC 0069
	// decision 10). Username defaults to "git"; a host that issues tokens
	// takes any name with one.
	Username string `yaml:"username" json:"username,omitempty"`
	Token    string `yaml:"token" json:"token,omitempty"`

	// ProxyUsername and ProxyPassword log in to every --proxy named beside
	// a --credentials-file, on a machine with no secret store to hold a
	// proxy's login (RFC 0066 decision 11).
	ProxyUsername string `yaml:"proxy_username" json:"proxy_username,omitempty"`
	ProxyPassword string `yaml:"proxy_password" json:"proxy_password,omitempty"`
}

// IsZero reports whether nothing was supplied.
func (c TargetCredentials) IsZero() bool { return c == TargetCredentials{} }

// String names what is present and prints none of it.
//
// These are live credentials in ordinary string fields, so anything that
// formats a ref -- a %+v in a log line while diagnosing a failed push, a debug
// dump of step state -- printed the private key along with it. fmt calls this
// for nested fields too, so redacting here covers the containing TargetRef
// without every call site having to remember.
//
// GoString covers %#v for the same reason: it is the other verb a developer
// reaches for when something is not working.
func (c TargetCredentials) String() string {
	parts := make([]string, 0, 6)
	if c.Region != "" {
		parts = append(parts, "region="+c.Region)
	}
	if c.Endpoint != "" {
		// Sanitised, not printed: an endpoint is a URL, and a URL can
		// carry userinfo -- https://key:secret@minio.example is a
		// credential wearing a hostname.
		parts = append(parts, "endpoint="+withoutUserinfo(c.Endpoint))
	}
	// Names only. Which credentials are configured is exactly what a
	// diagnosis needs; their values never are.
	for _, named := range []struct {
		name  string
		value string
	}{
		{"access_key_id", c.AccessKeyID},
		{"secret_access_key", c.SecretAccessKey},
		{"session_token", c.SessionToken},
		{"private_key", c.PrivateKey},
		{"passphrase", c.Passphrase},
		{"known_hosts", c.KnownHosts},
		{"username", c.Username},
		{"token", c.Token},
		{"proxy_username", c.ProxyUsername},
		{"proxy_password", c.ProxyPassword},
	} {
		if strings.TrimSpace(named.value) != "" {
			parts = append(parts, named.name+"=<set>")
		}
	}
	if len(parts) == 0 {
		return "TargetCredentials{}"
	}
	return "TargetCredentials{" + strings.Join(parts, " ") + "}"
}

func (c TargetCredentials) GoString() string { return c.String() }

// withoutUserinfo keeps the part of an endpoint that helps a diagnosis and
// drops the part that authenticates.
//
// When url.Parse finds an authority, its verdict is the whole answer: it read
// the userinfo if there was any, and a nil User means there was none.
//
// The rest is the bare form the S3 adapter also accepts, which has no authority
// for url.Parse to find and reaches here two ways. "192.168.1.10:9000" and
// "[::1]:9000" fail outright ("first path segment in URL cannot contain
// colon"); "user:password@host" parses as the scheme "user" with an opaque
// tail. Both are re-read behind an explicit "//", which is the authority they
// were meant to be.
//
// What that retry must never do is hand back a string it did not understand. A
// full URL that failed to parse -- an invalid port, a space in the host -- reads
// behind "//" as the host "https:" with the credential sitting in the path, so
// User comes back nil and the endpoint would be printed whole. Any "@" left
// unaccounted for after the retry is therefore reduced to "<set>": userinfo is
// the only thing that puts one in an endpoint, and one this function cannot
// place is one it cannot promise to have redacted.
func withoutUserinfo(endpoint string) string {
	if parsed, err := url.Parse(endpoint); err == nil && parsed.Host != "" {
		if parsed.User == nil {
			return endpoint
		}
		parsed.User = nil
		return parsed.String()
	}

	prefix := ""
	if !strings.HasPrefix(endpoint, "//") {
		prefix = "//"
	}
	retried, err := url.Parse(prefix + endpoint)
	if err != nil {
		// Unparseable either way: say it is set and nothing else,
		// because whatever is in there cannot be reasoned about.
		return "<set>"
	}
	if retried.User != nil {
		retried.User = nil
		return strings.TrimPrefix(retried.String(), prefix)
	}
	if strings.Contains(endpoint, "@") {
		return "<set>"
	}
	return endpoint
}

// MarshalJSON redacts, because String does not reach encoding/json.
//
// The fields carry json tags -- they are read from a secret document -- so any
// marshal of a ref carries the private key with it. The shape is preserved:
// which credentials are configured stays visible, because that is what a
// `--json` consumer or a captured envelope legitimately reports, and every
// value that could authenticate is replaced.
func (c TargetCredentials) MarshalJSON() ([]byte, error) {
	type redacted struct {
		AccessKeyID     string `json:"access_key_id,omitempty"`
		SecretAccessKey string `json:"secret_access_key,omitempty"`
		SessionToken    string `json:"session_token,omitempty"`
		Region          string `json:"region,omitempty"`
		Endpoint        string `json:"endpoint,omitempty"`
		PrivateKey      string `json:"private_key,omitempty"`
		Passphrase      string `json:"passphrase,omitempty"`
		KnownHosts      string `json:"known_hosts,omitempty"`
		Username        string `json:"username,omitempty"`
		Token           string `json:"token,omitempty"`
	}
	const hidden = "[redacted]"
	set := func(v string) string {
		if strings.TrimSpace(v) == "" {
			return ""
		}
		return hidden
	}
	return json.Marshal(redacted{
		AccessKeyID:     set(c.AccessKeyID),
		SecretAccessKey: set(c.SecretAccessKey),
		SessionToken:    set(c.SessionToken),
		// Not secrets, and useful: they say which endpoint a failed push
		// was talking to -- once the userinfo a URL can carry is gone.
		Region:     c.Region,
		Endpoint:   withoutUserinfo(c.Endpoint),
		PrivateKey: set(c.PrivateKey),
		Passphrase: set(c.Passphrase),
		// A known_hosts line is a public key and a hostname, and neither
		// authenticates anybody to anything -- but it is credential
		// material an operator configured, and its shape is enough.
		KnownHosts: set(c.KnownHosts),
		// A git host's login name is no secret; its token is.
		Username: c.Username,
		Token:    set(c.Token),
	})
}

// Redactions lists the values a log must never print.
func (c TargetCredentials) Redactions() []string {
	var out []string
	for _, v := range []string{c.SecretAccessKey, c.SessionToken, c.PrivateKey, c.Passphrase, c.Token, c.ProxyPassword} {
		if strings.TrimSpace(v) != "" {
			out = append(out, v)
		}
	}
	return out
}

// RemoteRef identifies one backup on one target.
//
// It carries the whole TargetRef rather than a URL because Fetch and Remove
// need the credentials as much as Push does, and threading them separately is
// how a retention pass ends up authenticating differently from the push that
// created what it is pruning.
type RemoteRef struct {
	Target TargetRef
	ID     string
}

// TargetURL parses a backup target URL into the reference an adapter takes.
//
// The grammar is domain's, so the check that refuses a URL at `backup target
// add` is the same one that resolves it at push time. Credentials are attached
// afterwards, by whoever could read them.
func TargetURL(raw string) (TargetRef, error) {
	u, err := domain.ParseBackupTarget(raw)
	if err != nil {
		return TargetRef{}, err
	}
	return TargetRef{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
		User:   u.User,
		URL:    u.Raw,
	}, nil
}

// SyncTargetURL parses what sync, the fleet and the authority's commands
// reach, a git repository among them (RFC 0069 decision 1).
func SyncTargetURL(raw string) (TargetRef, error) {
	u, err := domain.ParseSyncTarget(raw)
	if err != nil {
		return TargetRef{}, err
	}
	return TargetRef{
		Scheme: u.Scheme,
		Host:   u.Host,
		Path:   u.Path,
		User:   u.User,
		URL:    u.Raw,
	}, nil
}

// WithCredentials returns the reference with credentials attached.
func (r TargetRef) WithCredentials(c TargetCredentials) TargetRef {
	r.Credentials = c
	return r
}
