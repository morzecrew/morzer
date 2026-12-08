// Package nativepayload fetches, verifies and unpacks native payloads, the
// programs a native service runtime runs without a container (RFC 0074 §5.3).
//
// A native payload is one manifest of an image's pinned index: the one whose
// descriptor names the host's platform and carries `dev.morzer.payload:
// native`, as the manifest itself does (decision 9). Its layers are gzip tar
// archives that only add regular files and directories. Every blob is checked
// against its digest before a layer is read, and the tree is unpacked under
// the manifest's digest, so a directory there is a payload that was verified
// whole.
//
// The store is a directory per image:
//
//	<dir>/<image>/sha256-<manifest hex>/   the unpacked payload
//	<dir>/<image>/index-sha256-<index hex>.<os>-<arch>
//	                                       the manifest digest the index chose
//	                                       for that platform
//	<dir>/<image>/.staging-<random>/       a pull in progress
//
// The record is what lets a second pull find its payload without a network,
// and what lets collection map the releases an installation keeps to the
// payloads they name.
package nativepayload

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"

	ocisource "github.com/morzecrew/morzer/internal/adapters/source/oci"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/release"
)

// MarkerKey and MarkerValue are the annotation that makes a manifest a native
// payload, on its descriptor in the index and on the manifest itself.
const (
	MarkerKey   = "dev.morzer.payload"
	MarkerValue = "native"
)

// maxDocument bounds an index, a manifest and a config, which are read into
// memory. Registries commonly refuse a manifest over 4 MiB; a payload's are a
// few kilobytes.
const maxDocument = 4 << 20

const (
	mediaTypeDockerList     = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	mediaTypeDockerLayer    = "application/vnd.docker.image.rootfs.diff.tar.gzip"
)

// Payload is an unpacked payload: the directory it is in, and the digest of
// the manifest it was unpacked from.
type Payload struct {
	Root   string
	Digest string
}

// Store keeps native payloads under Dir.
type Store struct {
	Dir string
	// Limits bounds what one payload may unpack, across all its layers.
	Limits atomicfs.ExtractLimits
}

// New is a store under dir with the release extractor's limits.
func New(dir string) Store { return Store{Dir: dir, Limits: atomicfs.DefaultExtractLimits()} }

// Source is where an image's payload is read from: the bundle's OCI layout
// for an image `from: bundle`, its registry otherwise.
func Source(ctx context.Context, spec domain.ImageSpec, releaseRoot string) (oras.ReadOnlyTarget, error) {
	if spec.Bundled() {
		dir := filepath.Join(releaseRoot, release.ImagesDirName)
		store, err := oci.NewFromFS(ctx, os.DirFS(dir))
		if err != nil {
			return nil, domain.ValidationError(err, "cannot read the bundle's image layout %s", dir)
		}
		return store, nil
	}
	return ocisource.OpenRepository(spec.Ref)
}

// Pull makes the payload the index pinned by ref selects for platform present
// under the store, fetching it from src only when it is not.
//
// Nothing is unpacked under the payload's name until every blob has matched
// its digest and every layer has unpacked within the rules; a refusal leaves
// no payload, record or staging directory behind.
func (s Store) Pull(ctx context.Context, src oras.ReadOnlyTarget, name, ref string,
	platform ocispec.Platform) (Payload, error) {
	if !domain.ValidImageName(name) {
		return Payload{}, domain.ValidationError(nil, "%q is not an image name", name)
	}
	if !platformPart.MatchString(platform.OS) || !platformPart.MatchString(platform.Architecture) {
		return Payload{}, domain.ValidationError(nil,
			"%q/%q is not a platform a payload can be stored for", platform.OS, platform.Architecture)
	}
	index, err := pinnedIndex(name, ref)
	if err != nil {
		return Payload{}, err
	}

	dir := filepath.Join(s.Dir, name)
	if err := atomicfs.MkdirAll(dir, 0o755); err != nil {
		return Payload{}, err
	}
	if err := trusted(dir); err != nil {
		return Payload{}, err
	}
	record := filepath.Join(dir, recordName(index, platform))
	if p, ok, err := recorded(dir, record); ok || err != nil {
		return p, err
	}

	p := pull{src: src, name: name, ref: ref, platform: platform}
	manifest, doc, err := p.choose(ctx, index)
	if err != nil {
		return Payload{}, err
	}
	layers, err := p.layers(ctx, doc, s.Limits)
	if err != nil {
		return Payload{}, err
	}

	root := filepath.Join(dir, segment(manifest))
	info, err := os.Lstat(root)
	switch {
	case err == nil && info.IsDir():
		// Unpacked for another index that chose the same manifest.
		if err := trusted(root); err != nil {
			return Payload{}, err
		}
	case err == nil:
		return Payload{}, domain.Internal(nil, "%s is not a directory", root)
	case !errors.Is(err, fs.ErrNotExist):
		return Payload{}, domain.Internal(err, "cannot stat %s", root)
	default:
		if err := p.unpack(ctx, dir, root, layers, s.Limits); err != nil {
			return Payload{}, err
		}
	}

	if err := atomicfs.WriteFile(record, []byte(manifest.String()+"\n"), 0o644); err != nil {
		return Payload{}, err
	}
	return Payload{Root: root, Digest: manifest.String()}, nil
}

// Lookup is the payload an earlier Pull unpacked from the index ref pins, for
// platform, found without fetching anything: false when there is none. It is
// what a service is run from, so a deployment never reaches a network.
func (s Store) Lookup(name, ref string, platform ocispec.Platform) (Payload, bool, error) {
	if !domain.ValidImageName(name) {
		return Payload{}, false, domain.ValidationError(nil, "%q is not an image name", name)
	}
	index, err := pinnedIndex(name, ref)
	if err != nil {
		return Payload{}, false, err
	}
	dir := filepath.Join(s.Dir, name)
	if _, err := os.Lstat(dir); errors.Is(err, fs.ErrNotExist) {
		return Payload{}, false, nil
	}
	if err := trusted(dir); err != nil {
		return Payload{}, false, err
	}
	return recorded(dir, filepath.Join(dir, recordName(index, platform)))
}

// pinnedIndex is the digest ref pins, which is the index a payload is chosen
// from.
func pinnedIndex(name, ref string) (digest.Digest, error) {
	pinned, ok := domain.ImageSpec{Ref: ref}.Digest()
	index, err := digest.Parse(pinned)
	if !ok || err != nil {
		return "", domain.ValidationError(err,
			"image %s's reference %q pins no digest", name, ref).
			WithHint("a native payload is read only from an index pinned by digest")
	}
	return index, nil
}

// HasPayload checks that the index ref pins, read from src, marks exactly one
// native payload for os and architecture, by the rules Pull chooses by: what
// `release verify` asks of each image a native service runs (decision 23).
// Only the index is fetched; the manifest's own marker is Pull's to check.
func HasPayload(ctx context.Context, src oras.ReadOnlyTarget, name, ref, os, architecture string) error {
	index, err := pinnedIndex(name, ref)
	if err != nil {
		return err
	}
	p := pull{src: src, name: name, ref: ref, platform: ocispec.Platform{OS: os, Architecture: architecture}}
	_, err = p.index(ctx, index)
	return err
}

// platformPart is what an os or an architecture may be, since both become
// part of a record's name.
var platformPart = regexp.MustCompile(`^[a-z0-9_]+$`)

// recordName is where the manifest an index selects for platform is
// recorded: which one it selects depends on both.
func recordName(index digest.Digest, platform ocispec.Platform) string {
	return "index-" + segment(index) + "." + platform.OS + "-" + platform.Architecture
}

// recordIndex is the index segment of a record's name, or "" for a name that
// is not a record's.
func recordIndex(name string) string {
	rest, ok := strings.CutPrefix(name, "index-")
	if !ok {
		return ""
	}
	index, _, ok := strings.Cut(rest, ".")
	if !ok || !isDigest(index) {
		return ""
	}
	return index
}

// recorded is the payload an earlier pull recorded, when its directory is
// still there. A record that cannot be read, or whose payload is gone, is
// pulled again and rewritten.
func recorded(dir, record string) (Payload, bool, error) {
	manifest, err := readRecord(record)
	if err != nil {
		return Payload{}, false, nil
	}
	root := filepath.Join(dir, segment(manifest))
	if info, err := os.Lstat(root); err != nil || !info.IsDir() {
		return Payload{}, false, nil
	}
	if err := trusted(root); err != nil {
		return Payload{}, false, err
	}
	return Payload{Root: root, Digest: manifest.String()}, true, nil
}

func readRecord(path string) (digest.Digest, error) {
	data, err := os.ReadFile(path) //nolint:gosec // a record in the store, named by a digest
	if err != nil {
		return "", err
	}
	return digest.Parse(strings.TrimSpace(string(data)))
}

// segment is a digest as a path segment: `sha256-<hex>`.
func segment(d digest.Digest) string { return d.Algorithm().String() + "-" + d.Encoded() }

// trusted refuses a path another user could replace: nothing on the way to a
// program may be (RFC 0074 §5.3).
func trusted(path string) error {
	who, err := atomicfs.ReplaceableByOthers(path, os.Geteuid())
	if err != nil {
		return err
	}
	if who != "" {
		return domain.ValidationError(nil,
			"%s, so a native payload cannot be kept under it", who).
			WithHint("make it writable by its owner alone, owned by root or by the installation's user")
	}
	return nil
}

// pull is one payload's fetch.
type pull struct {
	src      oras.ReadOnlyTarget
	name     string
	ref      string
	platform ocispec.Platform
}

func (p pull) os() string { return p.platform.OS + "/" + p.platform.Architecture }

// choose reads the pinned index and returns the one manifest marked native
// for the platform, after checking the manifest says so too.
func (p pull) choose(ctx context.Context, index digest.Digest) (digest.Digest, ocispec.Manifest, error) {
	var none ocispec.Manifest
	chosen, err := p.index(ctx, index)
	if err != nil {
		return "", none, err
	}
	var manifest ocispec.Manifest
	if err := p.document(ctx, chosen, &manifest); err != nil {
		return "", none, err
	}
	if manifest.Annotations[MarkerKey] != MarkerValue {
		return "", none, domain.ValidationError(nil,
			"image %s's manifest for %s is marked native in the index, but the manifest itself does not "+
				"carry %s: %s", p.name, p.os(), MarkerKey, MarkerValue).
			WithHint("mark the manifest when it is built, as well as its entry in the index")
	}
	return chosen.Digest, manifest, nil
}

// index reads the pinned index and returns the descriptor of the one manifest
// it marks native for the platform.
func (p pull) index(ctx context.Context, index digest.Digest) (ocispec.Descriptor, error) {
	var none ocispec.Descriptor
	desc, err := p.src.Resolve(ctx, index.String())
	if err != nil {
		return none, ocisource.RegistryError(err, p.ref)
	}
	// The pin is the digest, whatever the source answered with.
	desc = ocispec.Descriptor{MediaType: desc.MediaType, Digest: index, Size: desc.Size}
	var doc struct {
		MediaType string               `json:"mediaType"`
		Manifests []ocispec.Descriptor `json:"manifests"`
	}
	if err := p.document(ctx, desc, &doc); err != nil {
		return none, err
	}
	mediaType := doc.MediaType
	if mediaType == "" {
		mediaType = desc.MediaType
	}
	if mediaType != ocispec.MediaTypeImageIndex && mediaType != mediaTypeDockerList {
		return none, domain.ValidationError(nil,
			"image %s's reference %s is %s, not an image index", p.name, p.ref, mediaType).
			WithHint("a native payload is chosen from an index by platform; pin the image's index")
	}

	var matches []ocispec.Descriptor
	for _, m := range doc.Manifests {
		if m.Platform == nil || m.Platform.OS != p.platform.OS ||
			m.Platform.Architecture != p.platform.Architecture {
			continue
		}
		if m.Annotations[MarkerKey] == MarkerValue {
			matches = append(matches, m)
		}
	}
	switch len(matches) {
	case 0:
		return none, domain.ValidationError(nil,
			"image %s has no native payload for %s", p.name, p.os()).
			WithHint("the index %s lists no manifest for %s annotated %s: %s; "+
				"a container image is not a native payload", p.ref, p.os(), MarkerKey, MarkerValue)
	case 1:
	default:
		return none, domain.ValidationError(nil,
			"image %s has %d native payloads for %s", p.name, len(matches), p.os()).
			WithHint("the index %s must mark exactly one manifest per platform", p.ref)
	}

	chosen := matches[0]
	// Its digest names the payload's directory, so it is checked here
	// rather than left to the fetch.
	if err := chosen.Digest.Validate(); err != nil {
		return none, domain.ValidationError(err,
			"image %s's native payload for %s names %q, which is not a digest", p.name, p.os(), chosen.Digest)
	}
	if chosen.MediaType != ocispec.MediaTypeImageManifest && chosen.MediaType != mediaTypeDockerManifest {
		return none, domain.ValidationError(nil,
			"image %s's native payload for %s is %q, not an image manifest", p.name, p.os(), chosen.MediaType)
	}
	return chosen, nil
}

// layers refuses any layer a native payload may not have, before a blob of
// them is fetched. The config is fetched and checked too, then ignored: the
// payload contract takes nothing from it.
func (p pull) layers(ctx context.Context, doc ocispec.Manifest, limits atomicfs.ExtractLimits) ([]ocispec.Descriptor, error) {
	var declared int64
	for _, l := range doc.Layers {
		if l.MediaType != ocispec.MediaTypeImageLayerGzip && l.MediaType != mediaTypeDockerLayer {
			return nil, domain.ValidationError(nil,
				"image %s's native payload for %s has a layer of type %q, which a native payload may not use",
				p.name, p.os(), l.MediaType).
				WithHint("a native payload's layers are gzip tar: %s or %s",
					ocispec.MediaTypeImageLayerGzip, mediaTypeDockerLayer)
		}
		if l.Size < 0 {
			return nil, domain.ValidationError(nil,
				"image %s's native payload for %s declares a layer of %d bytes", p.name, p.os(), l.Size)
		}
		declared += l.Size
		if limits.MaxTotalSize > 0 && declared > limits.MaxTotalSize {
			return nil, domain.ValidationError(nil,
				"image %s's native payload for %s declares more than the %d bytes of layers a payload may have",
				p.name, p.os(), limits.MaxTotalSize)
		}
	}
	var config json.RawMessage
	if err := p.document(ctx, doc.Config, &config); err != nil {
		return nil, err
	}
	return doc.Layers, nil
}

// document fetches a JSON document into v, bounded and checked against its
// digest before it is parsed.
func (p pull) document(ctx context.Context, desc ocispec.Descriptor, v any) error {
	if desc.Size < 0 || desc.Size > maxDocument {
		return domain.ValidationError(nil,
			"image %s's %s is %d bytes, over the %d a document may be", p.name, desc.Digest, desc.Size, maxDocument)
	}
	rc, err := p.src.Fetch(ctx, desc)
	if err != nil {
		return ocisource.RegistryError(err, p.ref)
	}
	defer func() { _ = rc.Close() }()
	data, err := content.ReadAll(rc, desc)
	if err != nil {
		return p.readFailed(err, desc)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return domain.ValidationError(err, "image %s's %s is not valid JSON", p.name, desc.Digest)
	}
	return nil
}

// mismatch names a blob whose bytes are not the ones its digest pins.
func (p pull) mismatch(err error, desc ocispec.Descriptor) error {
	return domain.ValidationError(domain.ErrDigestMismatch,
		"the bytes served for image %s's blob %s do not match its digest: %v", p.name, desc.Digest, err).
		WithHint("the registry or the bundle served other content than the release pins; " +
			"nothing was unpacked")
}

// unpack downloads every layer into a staging directory beside root, checking
// each against its digest, and only then unpacks them and renames the tree
// into place.
func (p pull) unpack(ctx context.Context, dir, root string, layers []ocispec.Descriptor,
	limits atomicfs.ExtractLimits) error {
	staging, err := os.MkdirTemp(dir, ".staging-")
	if err != nil {
		return domain.Internal(err, "cannot create a staging directory in %s", dir)
	}
	defer func() { _ = atomicfs.RemoveAll(staging) }()

	paths := make([]string, len(layers))
	for i, l := range layers {
		paths[i] = filepath.Join(staging, fmt.Sprintf("layer-%d", i))
		if err := p.download(ctx, l, paths[i]); err != nil {
			return err
		}
	}

	tree := filepath.Join(staging, "tree")
	if err := atomicfs.ExtractTarGzLayers(paths, tree, limits); err != nil {
		if !errors.Is(err, domain.ErrValidation) {
			return err
		}
		return domain.ValidationError(err, "image %s's native payload for %s cannot be unpacked", p.name, p.os()).
			WithHint("%s", domain.AsError(err).Hint)
	}
	atomicfs.SyncTree(tree)
	if err := os.Rename(tree, root); err != nil {
		if info, statErr := os.Lstat(root); statErr != nil || !info.IsDir() {
			return domain.Internal(err, "cannot move the payload into %s", root)
		}
		// Another pull put it there first.
	}
	atomicfs.SyncDir(dir)
	return nil
}

func (p pull) download(ctx context.Context, layer ocispec.Descriptor, path string) error {
	rc, err := p.src.Fetch(ctx, layer)
	if err != nil {
		return ocisource.RegistryError(err, p.ref)
	}
	defer func() { _ = rc.Close() }()

	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // inside the staging directory
	if err != nil {
		return domain.Internal(err, "cannot create %s", path)
	}
	w := &writer{w: f}
	vr := content.NewVerifyReader(rc, layer)
	_, err = io.Copy(w, vr)
	if closeErr := f.Close(); w.err == nil {
		w.err = closeErr
	}
	if w.err != nil {
		return domain.Internal(w.err, "cannot write %s", path)
	}
	if err == nil {
		err = vr.Verify()
	}
	if err != nil {
		return p.readFailed(err, layer)
	}
	return nil
}

// writer remembers a write's failure, so a full disk is not reported as the
// source's fault.
type writer struct {
	w   io.Writer
	err error
}

func (w *writer) Write(b []byte) (int, error) {
	n, err := w.w.Write(b)
	if err != nil {
		w.err = err
	}
	return n, err
}

// readFailed sorts a failed read of a blob: bytes that are not the ones its
// digest pins, too few or too many of them included, or a fetch that broke
// off.
func (p pull) readFailed(err error, desc ocispec.Descriptor) error {
	if errors.Is(err, content.ErrMismatchedDigest) || errors.Is(err, content.ErrTrailingData) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return p.mismatch(err, desc)
	}
	return ocisource.RegistryError(err, p.ref)
}

// Collect removes every payload no release in kept names, with the records of
// the indexes those releases no longer pin, and any staging directory a killed
// pull left.
//
// kept is every release the installation keeps. The caller withholds the call
// when any of them cannot be read, since a release that could not be read
// names payloads nobody can see (RFC 0031 decisions 3 and 5). The same rule
// holds inside: an image with a kept record that cannot be read is left whole.
// Entries the store did not write are left alone. The caller holds the
// installation's lock: a pull in progress has a staging directory this
// removes.
func (s Store) Collect(kept []domain.Manifest) error {
	keep := map[string]map[string]bool{}
	for _, m := range kept {
		for name, spec := range m.Images {
			pinned, ok := spec.Digest()
			index, err := digest.Parse(pinned)
			if !ok || err != nil {
				continue
			}
			if keep[name] == nil {
				keep[name] = map[string]bool{}
			}
			keep[name][segment(index)] = true
		}
	}

	images, err := os.ReadDir(s.Dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return domain.Internal(err, "cannot read %s", s.Dir)
	}
	var errs []error
	for _, image := range images {
		if image.IsDir() && domain.ValidImageName(image.Name()) {
			errs = append(errs, collect(filepath.Join(s.Dir, image.Name()), keep[image.Name()]))
		}
	}
	return errors.Join(errs...)
}

// collect sweeps one image's directory, keeping the records of the indexes
// in kept and the payloads they record.
func collect(dir string, kept map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return domain.Internal(err, "cannot read %s", dir)
	}
	used := map[string]bool{}
	for _, e := range entries {
		if !kept[recordIndex(e.Name())] {
			continue
		}
		manifest, err := readRecord(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil // a payload a kept release names may be any of them
		}
		used[segment(manifest)] = true
	}

	var errs []error
	remove := func(name string) {
		if err := atomicfs.RemoveAll(filepath.Join(dir, name)); err != nil {
			errs = append(errs, err)
		}
	}
	for _, e := range entries {
		name := e.Name()
		switch {
		case strings.HasPrefix(name, ".staging-"):
			remove(name)
		case recordIndex(name) != "":
			if !kept[recordIndex(name)] {
				remove(name)
			}
		case isDigest(name) && e.IsDir():
			if !used[name] {
				remove(name)
			}
		}
	}
	if len(errs) == 0 {
		_ = os.Remove(dir) // only when nothing is left
	}
	return errors.Join(errs...)
}

// isDigest reports whether name is a digest as segment writes one.
func isDigest(name string) bool {
	algorithm, encoded, ok := strings.Cut(name, "-")
	return ok && digest.NewDigestFromEncoded(digest.Algorithm(algorithm), encoded).Validate() == nil
}
