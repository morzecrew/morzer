// Package oci implements ports.ReleaseSource for bundles published as OCI
// artifacts.
//
// A registry a vendor already runs for their container images is a registry
// they can publish bundles to, with the same credentials, the same mirroring
// and the same retention. That is the whole argument for this transport: not
// that it is better than an HTTPS URL, but that it is somewhere the bundle can
// live next to the images it pins.
//
// Like the HTTPS source, this is transport only. The artifact's single layer is
// a `tar.zst`, and everything after it lands -- extraction limits, the refusal
// of links and device nodes, the content digest -- is the local source's job.
//
// Credentials come from the ambient Docker configuration. An operator who has
// run `docker login` for the registry their images come from should not have to
// log in a second time for the bundle that names those images, and this package
// stores nothing of its own.
package oci

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/errdef"
	"oras.land/oras-go/v2/registry/remote"
	"oras.land/oras-go/v2/registry/remote/auth"
	"oras.land/oras-go/v2/registry/remote/credentials"
	"oras.land/oras-go/v2/registry/remote/errcode"
	"oras.land/oras-go/v2/registry/remote/retry"

	"github.com/morzecrew/morzer/internal/adapters/source"
	"github.com/morzecrew/morzer/internal/adapters/source/local"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Scheme is the reference scheme this source handles.
const Scheme = "oci"

// MediaType is what a release bundle is published as.
//
// A media type of its own, rather than a generic tarball: a registry client
// pulling this by accident should be able to tell it is not a container image,
// and a vendor's tooling should be able to select the right layer without
// guessing from a filename.
const MediaType = "application/vnd.morzer.release.bundle.v1.tar+zstd"

// ArtifactType is the manifest's `artifactType` for a bundle, the value the
// docs tell vendors to pass to `oras push --artifact-type`. Nothing reads it on
// the way in: a bundle is found by its layer, so one pushed without it installs
// all the same.
const ArtifactType = "application/vnd.morzer.release.bundle.v1"

// MaxBlobSize bounds a layer before it is written. The archive limits apply
// afterwards; this one stops a registry handing over a terabyte.
const MaxBlobSize = 512 << 20

type Source struct {
	local *local.Source
	cache *source.TempCache

	maxBlob int64

	// newRepository is injectable so a caller can supply their own client.
	newRepository func(reference string) (Registry, error)
}

// Registry is the slice of the distribution API a bundle pull needs.
//
// Narrow on purpose, and exported for one reason: it is the only way to reach a
// registry this package would not otherwise talk to. Plain HTTP is not an
// option on the Source and never will be -- refusing an unauthenticated
// transport for bundles while offering a flag to enable it would be a policy
// with a switch on it. Supplying a client that speaks plaintext takes code,
// which is what the test suite does and what an operator with an internal
// registry would have to mean deliberately.
type Registry interface {
	// FetchReference resolves a tag or digest and returns the manifest.
	FetchReference(ctx context.Context, reference string) (ocispec.Descriptor, io.ReadCloser, error)

	// Fetch returns a blob, verified against its descriptor while it
	// streams.
	Fetch(ctx context.Context, target ocispec.Descriptor) (io.ReadCloser, error)

	// Tags enumerates the repository, in pages.
	Tags(ctx context.Context, last string, fn func(tags []string) error) error
}

type Option func(*Source)

// WithRepositoryFactory replaces how repositories are opened. See Registry.
func WithRepositoryFactory(f func(reference string) (Registry, error)) Option {
	return func(s *Source) { s.newRepository = f }
}

func New(opts ...Option) *Source {
	s := &Source{
		local:   local.New(),
		cache:   source.NewTempCache("oci"),
		maxBlob: MaxBlobSize,
	}
	s.newRepository = defaultRepository
	for _, o := range opts {
		o(s)
	}
	return s
}

var (
	_ ports.ReleaseSource = (*Source)(nil)
	_ io.Closer           = (*Source)(nil)
)

func (s *Source) Schemes() []string { return []string{Scheme} }

func (s *Source) Close() error { return s.cache.Close() }

func (s *Source) Resolve(ctx context.Context, ref ports.Ref) (ports.ResolvedRelease, error) {
	archive, err := s.pull(ctx, ref)
	if err != nil {
		return ports.ResolvedRelease{}, err
	}

	resolved, err := s.local.Resolve(ctx, ports.Ref{
		Scheme:   local.Scheme,
		Location: archive,
		Digest:   ref.Digest,
	})
	if err != nil {
		return ports.ResolvedRelease{}, source.NamedAfter(err, archive, ref)
	}
	resolved.Ref = ref
	return resolved, nil
}

// Peek reports what a reference points at, for one manifest request.
//
// This is the whole of channel following's per-tick cost, and it is here rather
// than expressed as a Resolve because Resolve is not cheap: it computes the
// bundle's *content* digest, which is a property of the bytes, so it pulls the
// layer. A poll comparing content digests would download the bundle on every
// tick to discover that nothing had changed.
//
// What comes back is the manifest digest -- the registry's own identity for
// what the tag addresses. It is an opaque change token, not a content digest,
// and the two must never be compared with each other.
func (s *Source) Peek(ctx context.Context, ref ports.Ref) (ports.ChannelState, error) {
	reference, err := s.reference(ref)
	if err != nil {
		return ports.ChannelState{}, err
	}

	repo, err := s.newRepository(reference)
	if err != nil {
		return ports.ChannelState{}, err
	}

	desc, body, err := repo.FetchReference(ctx, reference)
	if err != nil {
		return ports.ChannelState{}, registryError(err, reference)
	}
	// The manifest itself is not needed: the digest is in the descriptor,
	// and reading the body would be reading a document this call has no
	// question for. Closed rather than drained -- the next request opens
	// its own connection at worst.
	_ = body.Close()

	if desc.Digest == "" {
		return ports.ChannelState{}, domain.RuntimeError(nil,
			"%s resolved to no digest", reference).
			WithHint("the registry answered without a manifest digest, so there " +
				"is nothing to compare against next time")
	}

	repoName, _, err := splitReference(reference)
	if err != nil {
		return ports.ChannelState{}, err
	}
	return ports.ChannelState{
		UpstreamDigest: desc.Digest.String(),
		// Addressed by digest, so what gets fetched is what was seen even
		// if the tag moves in between. A channel is a tag that exists to
		// move, so that window is not hypothetical.
		Pinned: ports.Ref{Scheme: ref.Scheme, Location: repoName + "@" + desc.Digest.String()},
	}, nil
}

func (s *Source) Fetch(ctx context.Context, ref ports.Ref, destDir string) (ports.BundlePath, error) {
	archive, err := s.pull(ctx, ref)
	if err != nil {
		return "", err
	}
	path, err := s.local.Fetch(ctx, ports.Ref{Scheme: local.Scheme, Location: archive}, destDir)
	return path, source.NamedAfter(err, archive, ref)
}

// List enumerates a repository's tags.
//
// This is the one transport that *can* answer, because a registry keeps a tag
// list — which is why `List` is on the port at all. A tag that is not a version
// is skipped rather than reported: repositories accumulate `latest` and
// `edge`, and neither is something to install by number.
func (s *Source) List(ctx context.Context, ref ports.Ref) ([]domain.Version, error) {
	repo, err := s.newRepository(ref.Location)
	if err != nil {
		return nil, err
	}

	var out []domain.Version
	err = repo.Tags(ctx, "", func(tags []string) error {
		for _, tag := range tags {
			if v, parseErr := domain.ParseVersion(tag); parseErr == nil {
				out = append(out, v)
			}
		}
		return nil
	})
	if err != nil {
		return nil, domain.RuntimeError(err, "cannot list tags for %s", ref.Location).
			WithHint("check the reference and that `docker login` covers this registry")
	}
	return out, nil
}

// pull downloads the bundle layer once per source.
func (s *Source) pull(ctx context.Context, ref ports.Ref) (string, error) {
	reference, err := s.reference(ref)
	if err != nil {
		return "", err
	}

	if cached, ok := s.cache.Lookup(reference); ok {
		return cached, nil
	}

	repo, err := s.newRepository(reference)
	if err != nil {
		return "", err
	}

	manifest, err := fetchManifest(ctx, repo, reference)
	if err != nil {
		return "", err
	}

	layer, err := bundleLayer(manifest, reference)
	if err != nil {
		return "", err
	}
	if s.maxBlob > 0 && layer.Size > s.maxBlob {
		return "", domain.ValidationError(nil,
			"%s declares a %d byte bundle, over the limit of %d",
			reference, layer.Size, s.maxBlob)
	}

	path, err := s.cache.Reserve()
	if err != nil {
		return "", err
	}
	if err := s.writeLayer(ctx, repo, layer, path); err != nil {
		_ = os.Remove(path)
		return "", err
	}

	s.cache.Store(reference, path)
	return path, nil
}

// reference rebuilds the registry reference from the parsed ref.
//
// A digest on the reference is passed through to the registry, which then
// verifies the bytes it returns against it. That is a different guarantee from
// `ref.Digest`, which is the *bundle's* content digest and is checked after
// extraction: one says the registry gave us what we asked for, the other says
// what we asked for is what the vendor published.
func (s *Source) reference(ref ports.Ref) (string, error) {
	location := strings.TrimSpace(ref.Location)
	if location == "" {
		return "", domain.Usage("no oci reference was given").
			WithHint("references look like oci://registry.example/demo/bundle:1.2.0")
	}
	if strings.Contains(location, "://") {
		return "", domain.Usage("malformed oci reference %q", location)
	}

	// A bare repository with no tag or digest would resolve to whatever
	// `latest` happens to be, which for a release is the thing a content
	// digest exists to prevent.
	if _, tag, err := splitReference(location); err != nil {
		return "", err
	} else if tag == "" {
		return "", domain.Usage("the oci reference %q names no version", location).
			WithHint("add a tag or a digest, e.g. oci://%s:1.2.0", location)
	}
	return location, nil
}

// splitReference separates the repository from its tag or digest.
func splitReference(location string) (repo, version string, err error) {
	if at := strings.LastIndex(location, "@"); at > 0 {
		return location[:at], location[at+1:], nil
	}

	// A colon inside the last path element is a tag; one before a slash is
	// a port on the registry host.
	slash := strings.LastIndex(location, "/")
	if colon := strings.LastIndex(location, ":"); colon > slash {
		return location[:colon], location[colon+1:], nil
	}
	return location, "", nil
}

func fetchManifest(ctx context.Context, repo Registry, reference string) (ocispec.Manifest, error) {
	desc, body, err := repo.FetchReference(ctx, reference)
	if err != nil {
		return ocispec.Manifest{}, registryError(err, reference)
	}
	defer func() { _ = body.Close() }()

	data, err := readExactly(body, desc.Size)
	if err != nil {
		return ocispec.Manifest{}, domain.RuntimeError(err,
			"cannot read the manifest of %s", reference)
	}

	// Verified here, not by the client.
	//
	// oras checks the Content-Length and the Docker-Content-Digest *header*
	// and then hands back the raw body -- so a registry that sends a correct
	// header and different bytes gets through. Everything downstream trusts
	// this document to say which layer is the bundle, so it is checked
	// against the digest that was resolved rather than assumed.
	if got := digest.FromBytes(data); got != desc.Digest {
		return ocispec.Manifest{}, domain.ValidationError(domain.ErrDigestMismatch,
			"the manifest of %s does not match its digest", reference).
			WithHint("the registry returned content other than what it advertised; " +
				"do not install from it")
	}

	var manifest ocispec.Manifest
	if err := unmarshal(data, &manifest); err != nil {
		return ocispec.Manifest{}, domain.ValidationError(err,
			"%s is not an OCI artifact manifest", reference).
			WithHint("a release bundle is published as an artifact, not as a container image")
	}
	return manifest, nil
}

// bundleLayer picks the layer holding the bundle.
//
// An artifact with exactly one layer is taken whatever its media type, because
// requiring the type would break every bundle published before this package
// existed. More than one layer, and the type is what disambiguates -- guessing
// would mean installing whichever layer happened to be first.
func bundleLayer(manifest ocispec.Manifest, reference string) (ocispec.Descriptor, error) {
	switch len(manifest.Layers) {
	case 0:
		return ocispec.Descriptor{}, domain.ValidationError(nil,
			"%s has no layers, so it carries no bundle", reference)
	case 1:
		return manifest.Layers[0], nil
	}

	for _, layer := range manifest.Layers {
		if layer.MediaType == MediaType {
			return layer, nil
		}
	}
	return ocispec.Descriptor{}, domain.ValidationError(nil,
		"%s has %d layers and none is a release bundle", reference, len(manifest.Layers)).
		WithHint("publish the bundle with media type %s", MediaType)
}

// writeLayer streams a blob to disk, bounded.
func (s *Source) writeLayer(ctx context.Context, repo Registry, layer ocispec.Descriptor, path string) error {
	body, err := repo.Fetch(ctx, layer)
	if err != nil {
		// Through the same interpreter as the manifest fetch: a 401 on
		// the blob is the same problem with the same remedy, and a
		// transport error an operator has to decode is not an answer.
		return registryError(err, "the bundle layer")
	}
	defer func() { _ = body.Close() }()

	out, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return domain.Internal(err, "cannot create the download file")
	}
	defer func() { _ = out.Close() }()

	// The client does not do this for us. `blobStore.Fetch` compares the
	// Content-Length and the Docker-Content-Digest header against the
	// descriptor and then returns the response body untouched, so a registry
	// serving arbitrary bytes under a correct header is caught by nothing
	// until -- at best -- the operator happened to pin --digest.
	verifier := content.NewVerifyReader(body, layer)

	var reader io.Reader = verifier
	if s.maxBlob > 0 {
		reader = io.LimitReader(verifier, s.maxBlob+1)
	}

	written, err := io.Copy(out, reader)
	if err != nil {
		return domain.RuntimeError(err, "the bundle layer did not download completely")
	}
	if s.maxBlob > 0 && written > s.maxBlob {
		return domain.ValidationError(nil,
			"the bundle layer exceeds the limit of %d bytes", s.maxBlob)
	}

	if err := verifier.Verify(); err != nil {
		return domain.ValidationError(domain.ErrDigestMismatch,
			"the bundle layer does not match the digest %s advertises for it",
			layer.Digest).
			WithHint("the registry returned content other than what it advertised; " +
				"do not install from it")
	}
	return nil
}

// registryError turns a transport failure into the one sentence that names the
// operator's next move.
//
// Classified by the status the registry actually returned, never by what the
// error's text happens to spell. The text carries the request URL, and the URL
// carries a digest: 64 hex characters, so about one release in seventy has
// "404" somewhere inside it -- and reading that as a status told an operator
// whose credentials had expired to go and check a reference that was correct.
// The repository path and the port are in there too. Substring matching cannot
// tell a status from the address it was returned from.
func registryError(err error, reference string) error {
	missing := func() error {
		return domain.ValidationError(domain.ErrReleaseNotFound,
			"no artifact at %s", reference).
			WithHint("check the reference; a tag may have been moved or removed")
	}

	var response *errcode.ErrorResponse
	if errors.As(err, &response) {
		switch response.StatusCode {
		case http.StatusNotFound:
			return missing()
		case http.StatusUnauthorized, http.StatusForbidden:
			return domain.ValidationError(err, "access to %s was refused", reference).
				WithHint("run `docker login <registry>` as the user the manager runs as; " +
					"credentials are read from the ambient Docker configuration")
		}
		return domain.RuntimeError(err, "cannot reach %s", reference)
	}

	// A tag that resolves to nothing never becomes a response: the client
	// reports its own sentinel, which is the other way a missing release
	// arrives here.
	if errors.Is(err, errdef.ErrNotFound) {
		return missing()
	}

	// No status and no sentinel is a transport failure -- a refused
	// connection, a name that does not resolve, an expired certificate.
	// Guessing at those from their text is what this stopped doing.
	return domain.RuntimeError(err, "cannot reach %s", reference)
}

// RegistryError is registryError for a reader of the same registries outside
// this package: a native payload's fetch (RFC 0074 §5.3), which a refused
// login or a missing manifest should name as a bundle's fetch does.
func RegistryError(err error, reference string) error { return registryError(err, reference) }

// defaultRepository opens a registry repository with ambient credentials.
func defaultRepository(reference string) (Registry, error) {
	repo, err := remoteRepository(reference)
	if err != nil {
		return nil, err
	}
	return repo, nil
}

// OpenRepository opens a registry repository with the ambient credentials.
//
// Exported for `release pack`, which copies images out of the vendor's registry
// into a bundle. That is a different job from resolving a release, and it lives
// in a different place -- but it is the *same* registry, reached with the same
// credential resolution, and two constructions of that would be two places for
// a proxy setting or a credential helper to be honoured in only one.
func OpenRepository(reference string) (*remote.Repository, error) {
	return remoteRepository(reference)
}

func remoteRepository(reference string) (*remote.Repository, error) {
	repoRef, _, err := splitReference(reference)
	if err != nil {
		return nil, err
	}

	repo, err := remote.NewRepository(repoRef)
	if err != nil {
		return nil, domain.Usage("invalid oci reference %q: %v", repoRef, err)
	}
	repo.PlainHTTP = isLoopbackRegistry(repo.Reference.Registry)

	configPath, err := dockerConfigPath()
	var store *credentials.DynamicStore
	if err == nil {
		store, err = credentials.NewStore(configPath, credentials.StoreOptions{
			AllowPlaintextPut: false,
		})
	}
	if err != nil {
		// No Docker configuration is not an error: a public registry
		// needs none, and failing here would make an anonymous pull
		// impossible on a machine that has never logged in.
		repo.Client = &auth.Client{Client: retry.DefaultClient, Cache: auth.NewCache()}
		return repo, nil
	}

	repo.Client = &auth.Client{
		Client:     retry.DefaultClient,
		Cache:      auth.NewCache(),
		Credential: credentials.Credential(store),
	}
	return repo, nil
}

// dockerConfigPath is where `docker login` wrote the registry credentials.
//
// The docker CLI's rule rather than oras's: DOCKER_CONFIG, then HOME, then the
// passwd entry. oras stops at HOME, and systemd sets no HOME for a unit without
// User=, which is every timer this manager installs. So under the update timer
// `docker compose pull` authenticated to a registry that the manager's own
// fetch of the channel reached anonymously.
func dockerConfigPath() (string, error) {
	if dir := os.Getenv("DOCKER_CONFIG"); dir != "" {
		return filepath.Join(dir, "config.json"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		u, uerr := user.Current()
		if uerr != nil {
			return "", uerr
		}
		home = u.HomeDir
	}
	return filepath.Join(home, ".docker", "config.json"), nil
}

// isLoopbackRegistry reports whether a registry host is this machine.
//
// Docker's own rule, and the reason to match it is that both halves of this
// package claim parity with it: `release pack` says credentials come from the
// ambient Docker configuration "exactly as a `docker pull` on this machine
// would", and a registry `docker pull` reaches over HTTP while this one
// refuses to is that claim being false. A loopback registry is the ordinary
// shape of a build machine's throwaway registry and of this project's own
// acceptance run.
//
// It is a real, bounded weakening: a process that can bind a loopback port can
// serve HTTP to this client, where insisting on TLS would have refused it.
// Bounded because the address is this machine -- anything able to bind it can
// already read the Docker socket's environment -- and because what arrives is
// checked afterwards regardless. `pack` compares every image against the
// digest the manifest pins, and a release fetched here is verified against
// SHA256SUMS and a signature. Neither trusts the transport.
//
// Nothing outside loopback is affected: every other registry still requires
// TLS, with no fallback and no flag to remove it.
//
// One configuration this *breaks*, stated rather than discovered: a registry
// serving TLS on a loopback address. Docker tries HTTPS there and falls back;
// this forces HTTP, so such a registry stops working. Accepted because the
// combination is rare, the failure is loud rather than silent, and adding a
// probe-then-fall-back would put a network round trip and a second failure
// mode in front of every open.
func isLoopbackRegistry(registry string) bool {
	host, _, err := net.SplitHostPort(registry)
	if err != nil {
		host = registry
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// readExactly reads a body with a declared size, refusing one that overruns it.
func readExactly(r io.Reader, size int64) ([]byte, error) {
	if size <= 0 || size > 4<<20 {
		return nil, fmt.Errorf("implausible manifest size %d", size)
	}
	data, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != size {
		return nil, errors.New("the manifest does not match its declared size")
	}
	return data, nil
}

// unmarshal decodes an artifact manifest.
func unmarshal(data []byte, out *ocispec.Manifest) error {
	return json.Unmarshal(data, out)
}
