package nativepayload_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
	"github.com/morzecrew/morzer/internal/infra/ociserve"
)

// RFC 0074 §5.3 and §6, P1: a native payload is taken from a pinned index by
// platform and marker, every blob is checked by digest before a layer is
// read, and it is unpacked into a store keyed by its manifest digest. Every
// fixture below is a real OCI layout written by oras, the shape a registry
// serves and a bundle carries; the registry path is the same layout served
// over HTTP.

var (
	darwinArm = ocispec.Platform{OS: "darwin", Architecture: "arm64"}
	darwinAmd = ocispec.Platform{OS: "darwin", Architecture: "amd64"}
	linuxArm  = ocispec.Platform{OS: "linux", Architecture: "arm64"}
	windows   = ocispec.Platform{OS: "windows", Architecture: "amd64"}
)

const repo = "registry.example/morzecrew/xray"

// file is one entry of a crafted layer.
type file struct {
	name, body, link string
	typ              byte
	mode             int64
}

func dir(name string) file { return file{name: name, typ: tar.TypeDir} }

func tarGz(t *testing.T, files ...file) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(zw)
	for _, f := range files {
		typ, mode := f.typ, f.mode
		if typ == 0 {
			typ = tar.TypeReg
		}
		if mode == 0 {
			mode = 0o644
		}
		hdr := &tar.Header{Name: f.name, Typeflag: typ, Mode: mode, Linkname: f.link}
		if typ == tar.TypeReg {
			hdr.Size = int64(len(f.body))
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if typ == tar.TypeReg {
			_, err := tw.Write([]byte(f.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())
	return buf.Bytes()
}

// layout is an OCI image layout under construction.
type layout struct {
	t     *testing.T
	dir   string
	store *oci.Store
}

func newLayout(t *testing.T) *layout {
	t.Helper()
	d := t.TempDir()
	store, err := oci.New(d)
	require.NoError(t, err)
	return &layout{t: t, dir: d, store: store}
}

func (l *layout) blob(mediaType string, data []byte) ocispec.Descriptor {
	l.t.Helper()
	d := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	// The same blob twice is the same content, as a config every manifest
	// here shares is.
	if err := l.store.Push(context.Background(), d, bytes.NewReader(data)); !errors.Is(err, errdef.ErrAlreadyExists) {
		require.NoError(l.t, err)
	}
	return d
}

func (l *layout) layer(files ...file) ocispec.Descriptor {
	l.t.Helper()
	return l.blob(ocispec.MediaTypeImageLayerGzip, tarGz(l.t, files...))
}

func marker() map[string]string {
	return map[string]string{nativepayload.MarkerKey: nativepayload.MarkerValue}
}

// config is what a payload's config carries, which the payload contract says
// is ignored: an entrypoint and a user the service would otherwise inherit.
const config = `{"os":"darwin","architecture":"arm64","config":{"Entrypoint":["/bin/sh"],"User":"nobody"}}`

// manifest pushes an image manifest over the layers, marked or not.
func (l *layout) manifest(marked bool, layers ...ocispec.Descriptor) ocispec.Descriptor {
	l.t.Helper()
	m := ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageManifest,
		Config:    l.blob(ocispec.MediaTypeImageConfig, []byte(config)),
		Layers:    layers,
	}
	if marked {
		m.Annotations = marker()
	}
	data, err := json.Marshal(m)
	require.NoError(l.t, err)
	return l.blob(ocispec.MediaTypeImageManifest, data)
}

// entry is a manifest's descriptor as an index lists it.
func entry(m ocispec.Descriptor, p ocispec.Platform, marked bool) ocispec.Descriptor {
	m.Platform = &p
	if marked {
		m.Annotations = marker()
	}
	return m
}

// index pushes an index of the entries and returns the reference pinning it.
func (l *layout) index(entries ...ocispec.Descriptor) string {
	l.t.Helper()
	data, err := json.Marshal(ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: entries,
	})
	require.NoError(l.t, err)
	return repo + "@" + l.blob(ocispec.MediaTypeImageIndex, data).Digest.String()
}

func (l *layout) blobPath(d digest.Digest) string {
	return filepath.Join(l.dir, "blobs", d.Algorithm().String(), d.Encoded())
}

// tamper flips the last byte of a blob, keeping its size.
func (l *layout) tamper(d digest.Digest) {
	l.t.Helper()
	data, err := os.ReadFile(l.blobPath(d))
	require.NoError(l.t, err)
	data[len(data)-1] ^= 0xff
	l.overwrite(d, data)
}

// overwrite replaces a blob's bytes, which oras stores read-only.
func (l *layout) overwrite(d digest.Digest, data []byte) {
	l.t.Helper()
	require.NoError(l.t, os.Chmod(l.blobPath(d), 0o644))
	require.NoError(l.t, os.WriteFile(l.blobPath(d), data, 0o644))
}

// drop removes a blob, so that fetching it fails.
func (l *layout) drop(d digest.Digest) {
	l.t.Helper()
	require.NoError(l.t, os.Remove(l.blobPath(d)))
}

func pinned(ref string) digest.Digest { return digest.Digest(ref[strings.LastIndex(ref, "@")+1:]) }

// xray is the shape platform-images#219 publishes: Linux images, an
// attestation manifest, and a darwin/arm64 payload, here marked, beside a
// marked darwin/amd64 one to choose against. The attestation is marked too:
// it is skipped for its platform, unknown/unknown, whatever it carries.
type xray struct {
	*layout
	ref    string
	arm64  ocispec.Descriptor
	config ocispec.Descriptor
	layers []ocispec.Descriptor
}

func newXray(t *testing.T) xray {
	t.Helper()
	l := newLayout(t)
	bin := l.layer(dir("usr/"), dir("usr/local/"), dir("usr/local/bin/"),
		file{name: "usr/local/bin/xray", body: "arm64 xray", mode: 0o755},
		file{name: "usr/local/bin/xray-entrypoint", body: "entrypoint", mode: 0o755})
	geo := l.layer(dir("usr/local/"),
		file{name: "usr/local/share/xray/geoip.dat", body: "geoip"},
		file{name: "usr/local/share/xray/geosite.dat", body: "geosite"})
	arm := l.manifest(true, bin, geo)
	amd := l.manifest(true, l.layer(file{name: "usr/local/bin/xray", body: "amd64 xray", mode: 0o755}))
	linux := l.manifest(false, l.layer(file{name: "usr/local/bin/xray", body: "linux xray", mode: 0o755}))
	attestation := l.manifest(true, l.layer(file{name: "sbom.json", body: "{}"}))
	ref := l.index(
		entry(linux, linuxArm, false),
		entry(attestation, ocispec.Platform{OS: "unknown", Architecture: "unknown"}, true),
		entry(amd, darwinAmd, true),
		entry(arm, darwinArm, true),
	)
	cfg := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageConfig,
		Digest: digest.FromString(config), Size: int64(len(config))}
	return xray{layout: l, ref: ref, arm64: arm, config: cfg, layers: []ocispec.Descriptor{bin, geo}}
}

var arm64Files = map[string]string{
	"usr/local/bin/xray":               "arm64 xray",
	"usr/local/bin/xray-entrypoint":    "entrypoint",
	"usr/local/share/xray/geoip.dat":   "geoip",
	"usr/local/share/xray/geosite.dat": "geosite",
}

func newStore(t *testing.T) nativepayload.Store {
	t.Helper()
	return nativepayload.New(filepath.Join(t.TempDir(), "images"))
}

// tree is every regular file under root and its contents, failing on
// anything that is neither a file nor a directory.
func tree(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		require.True(t, d.Type().IsRegular(), "%s is not a regular file", p)
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(root, p)
		out[filepath.ToSlash(rel)] = string(data)
		return err
	}))
	return out
}

// leftovers is what an image's store directory holds: after a refused pull,
// nothing. No payload, no record and no staging directory.
func leftovers(t *testing.T, store nativepayload.Store, name string) []string {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(store.Dir, name))
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	require.NoError(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

func payloadDir(store nativepayload.Store, name string, d digest.Digest) string {
	return filepath.Join(store.Dir, name, d.Algorithm().String()+"-"+d.Encoded())
}

func recordPath(store nativepayload.Store, name string, index digest.Digest) string {
	return filepath.Join(store.Dir, name, "index-"+index.Algorithm().String()+"-"+index.Encoded()+".darwin-arm64")
}

func TestPullUnpacksTheMarkedPayloadForThePlatform(t *testing.T) {
	x := newXray(t)
	store := newStore(t)

	got, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, x.arm64.Digest.String(), got.Digest)
	assert.Equal(t, payloadDir(store, "xray", x.arm64.Digest), got.Root)
	assert.Equal(t, arm64Files, tree(t, got.Root))
	// The executable bit alone survives, as 0755 or 0644 (§5.3).
	for rel, want := range map[string]os.FileMode{
		"usr/local/bin/xray": 0o755, "usr/local/share/xray/geoip.dat": 0o644,
	} {
		info, err := os.Stat(filepath.Join(got.Root, rel))
		require.NoError(t, err)
		assert.Equal(t, want, info.Mode().Perm(), rel)
	}

	other, err := newStore(t).Pull(context.Background(), x.store, "xray", x.ref, darwinAmd)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"usr/local/bin/xray": "amd64 xray"}, tree(t, other.Root))
}

// Decision 3 and decision 9 (LOCKED): the payload is the one manifest whose
// descriptor names the platform and carries `dev.morzer.payload: native`, as
// the manifest itself does. Anything else is refused, naming the image and
// the platform, before a layer is fetched.
func TestAnIndexWithoutExactlyOneMarkedPayloadIsRefused(t *testing.T) {
	bin := func(l *layout, body string) ocispec.Descriptor {
		return l.layer(file{name: "bin/xray", body: body, mode: 0o755})
	}
	cases := map[string]struct {
		build    func(l *layout) string
		platform ocispec.Platform
		want     string
	}{
		"an unmarked windows/amd64 manifest, which is a container image": {
			func(l *layout) string { return l.index(entry(l.manifest(false, bin(l, "w")), windows, false)) },
			windows, "image xray has no native payload for windows/amd64",
		},
		"no manifest for the platform": {
			func(l *layout) string { return l.index(entry(l.manifest(true, bin(l, "a")), darwinAmd, true)) },
			darwinArm, "image xray has no native payload for darwin/arm64",
		},
		"two marked manifests for the platform": {
			func(l *layout) string {
				return l.index(entry(l.manifest(true, bin(l, "1")), darwinArm, true),
					entry(l.manifest(true, bin(l, "2")), darwinArm, true))
			},
			darwinArm, "image xray has 2 native payloads for darwin/arm64",
		},
		"two marked variants of the architecture": {
			func(l *layout) string {
				v8 := ocispec.Platform{OS: "darwin", Architecture: "arm64", Variant: "v8"}
				return l.index(entry(l.manifest(true, bin(l, "1")), darwinArm, true),
					entry(l.manifest(true, bin(l, "2")), v8, true))
			},
			darwinArm, "image xray has 2 native payloads for darwin/arm64",
		},
		"the marker on the descriptor alone": {
			func(l *layout) string { return l.index(entry(l.manifest(false, bin(l, "d")), darwinArm, true)) },
			darwinArm, "the manifest itself does not",
		},
		"the marker on the manifest alone": {
			func(l *layout) string { return l.index(entry(l.manifest(true, bin(l, "m")), darwinArm, false)) },
			darwinArm, "image xray has no native payload for darwin/arm64",
		},
		"another value under the marker's key": {
			func(l *layout) string {
				e := entry(l.manifest(true, bin(l, "v")), darwinArm, false)
				e.Annotations = map[string]string{nativepayload.MarkerKey: "wasm"}
				return l.index(e)
			},
			darwinArm, "image xray has no native payload for darwin/arm64",
		},
		"a marked descriptor that names no platform": {
			func(l *layout) string {
				e := l.manifest(true, bin(l, "p"))
				e.Annotations = marker()
				return l.index(e)
			},
			darwinArm, "image xray has no native payload for darwin/arm64",
		},
		"a marked entry whose digest would climb out of the store": {
			func(l *layout) string {
				e := entry(l.manifest(true, bin(l, "t")), darwinArm, true)
				e.Digest = "sha256:../../../../etc"
				return l.index(e)
			},
			darwinArm, "not a digest",
		},
		"a marked entry that names an index rather than a manifest": {
			func(l *layout) string {
				e := entry(l.manifest(true, bin(l, "i")), darwinArm, true)
				e.MediaType = ocispec.MediaTypeImageIndex
				return l.index(e)
			},
			darwinArm, "not an image manifest",
		},
		"a reference pinning one manifest rather than an index": {
			func(l *layout) string { return repo + "@" + l.manifest(true, bin(l, "s")).Digest.String() },
			darwinArm, "not an image index",
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := newLayout(t)
			store := newStore(t)
			_, err := store.Pull(context.Background(), l.store, "xray", tc.build(l), tc.platform)
			require.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, leftovers(t, store, "xray"))
		})
	}
}

// Decision 23: verify asks the index what Pull would choose from it, and reads
// nothing else. The chosen manifest's blob is dropped, so a check that fetched
// it would fail.
func TestHasPayloadReadsTheIndexAlone(t *testing.T) {
	ctx := context.Background()
	l := newLayout(t)
	native := l.manifest(true, l.layer(file{name: "bin/xray", body: "x", mode: 0o755}))
	attestation := entry(l.manifest(false, l.layer(file{name: "sbom.json", body: "{}"})),
		ocispec.Platform{OS: "unknown", Architecture: "unknown"}, false)
	ref := l.index(entry(native, darwinArm, true), entry(l.manifest(false), windows, false), attestation)
	l.drop(native.Digest)

	require.NoError(t, nativepayload.HasPayload(ctx, l.store, "xray", ref, "darwin", "arm64"),
		"an unmarked entry beside the marked one is not counted")
	err := nativepayload.HasPayload(ctx, l.store, "xray", ref, "windows", "amd64")
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "image xray has no native payload for windows/amd64")

	twice := l.index(entry(native, darwinArm, true), entry(native, darwinArm, true))
	err = nativepayload.HasPayload(ctx, l.store, "xray", twice, "darwin", "arm64")
	assert.Contains(t, err.Error(), "image xray has 2 native payloads for darwin/arm64")

	err = nativepayload.HasPayload(ctx, l.store, "xray", repo+":latest", "darwin", "arm64")
	assert.Contains(t, err.Error(), "pins no digest")
}

// §5.3: gzip tar layers alone, in v1. The blobs are dropped from the layout,
// so the refusal naming the layer's type is proof no blob was fetched first.
func TestALayerThatIsNotGzipTarIsRefusedBeforeAnyBlobIsFetched(t *testing.T) {
	for name, mediaType := range map[string]string{
		"zstd":              ocispec.MediaTypeImageLayerZstd,
		"uncompressed":      ocispec.MediaTypeImageLayer,
		"non-distributable": "application/vnd.oci.image.layer.nondistributable.v1.tar+gzip",
		"docker foreign":    "application/vnd.docker.image.rootfs.foreign.diff.tar.gzip",
	} {
		t.Run(name, func(t *testing.T) {
			l := newLayout(t)
			good := l.layer(file{name: "bin/xray", body: "x", mode: 0o755})
			odd := l.blob(mediaType, []byte("never fetched"))
			ref := l.index(entry(l.manifest(true, good, odd), darwinArm, true))
			l.drop(good.Digest)
			l.drop(odd.Digest)
			store := newStore(t)

			_, err := store.Pull(context.Background(), l.store, "xray", ref, darwinArm)
			require.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), mediaType)
			assert.Empty(t, leftovers(t, store, "xray"))
		})
	}
}

// A payload whose layers declare more than it may unpack is refused on the
// declaration, before a byte of them is fetched.
func TestLayersDeclaringMoreThanTheLimitAreRefusedBeforeAnyIsFetched(t *testing.T) {
	l := newLayout(t)
	big := l.layer(file{name: "bin/xray", body: strings.Repeat("random-ish ", 200), mode: 0o755})
	ref := l.index(entry(l.manifest(true, big), darwinArm, true))
	l.drop(big.Digest)
	store := newStore(t)
	store.Limits.MaxTotalSize = 64

	_, err := store.Pull(context.Background(), l.store, "xray", ref, darwinArm)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "declares")
	assert.Empty(t, leftovers(t, store, "xray"))
}

func TestDockerMediaTypesAreAPayloadToo(t *testing.T) {
	l := newLayout(t)
	layer := l.blob("application/vnd.docker.image.rootfs.diff.tar.gzip",
		tarGz(t, file{name: "bin/xray", body: "docker", mode: 0o755}))
	cfg := l.blob("application/vnd.docker.container.image.v1+json", []byte(config))
	data, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.docker.distribution.manifest.v2+json",
		"config":        cfg,
		"layers":        []ocispec.Descriptor{layer},
		"annotations":   marker(),
	})
	require.NoError(t, err)
	m := l.blob("application/vnd.docker.distribution.manifest.v2+json", data)
	list, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"mediaType":     "application/vnd.docker.distribution.manifest.list.v2+json",
		"manifests":     []ocispec.Descriptor{entry(m, darwinArm, true)},
	})
	require.NoError(t, err)
	ref := repo + "@" + l.blob("application/vnd.docker.distribution.manifest.list.v2+json", list).Digest.String()

	got, err := newStore(t).Pull(context.Background(), l.store, "xray", ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"bin/xray": "docker"}, tree(t, got.Root))
}

// §6: a blob with the wrong bytes is refused before anything is unpacked. The
// last case is the one that tells verifying first from verifying while
// unpacking: its bytes are a layer with a link in it, which the extractor
// would refuse as a link had it read them.
func TestBytesThatDoNotMatchTheirDigestAreRefusedBeforeAnyLayerIsRead(t *testing.T) {
	cases := map[string]func(x xray){
		"the index":       func(x xray) { x.tamper(pinned(x.ref)) },
		"the manifest":    func(x xray) { x.tamper(x.arm64.Digest) },
		"the config":      func(x xray) { x.tamper(x.config.Digest) },
		"the first layer": func(x xray) { x.tamper(x.layers[0].Digest) },
		"the last layer, replaced by a hostile one": func(x xray) {
			hostile := tarGz(x.t, file{name: "usr/local/bin/xray", typ: tar.TypeSymlink, link: "/etc/shadow"})
			x.overwrite(x.layers[1].Digest, hostile)
		},
	}
	for name, spoil := range cases {
		t.Run(name, func(t *testing.T) {
			x := newXray(t)
			spoil(x)
			store := newStore(t)

			_, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
			require.ErrorIs(t, err, domain.ErrDigestMismatch)
			assert.NotContains(t, err.Error(), "link")
			assert.Empty(t, leftovers(t, store, "xray"))
		})
	}
}

// §6: crafted layers, each refused, and nothing appears under the digest's
// name. Every payload here starts with a good layer, so a refusal part way
// leaves a partial tree that must never become the payload. Decision 25:
// every link, the one that stays inside included.
func TestCraftedLayersAreRefusedAndLeaveNoPayload(t *testing.T) {
	bomb := atomicfs.ExtractLimits{MaxEntries: 100, MaxTotalSize: 1 << 20, MaxFileSize: 1 << 20}
	cases := map[string]struct {
		layers [][]file
		limits *atomicfs.ExtractLimits
		want   string
	}{
		"a link out of the payload": {[][]file{{
			{name: "bin/xray", typ: tar.TypeSymlink, link: "/etc/shadow"}}}, nil, "link"},
		"a link whose target stays inside": {[][]file{{
			{name: "bin/xray-real", body: "x", mode: 0o755},
			{name: "bin/xray", typ: tar.TypeSymlink, link: "xray-real"}}}, nil, "link"},
		"a hard link": {[][]file{{
			{name: "bin/a", body: "x"}, {name: "bin/b", typ: tar.TypeLink, link: "bin/a"}}}, nil, "link"},
		"a device node": {[][]file{{{name: "dev/null", typ: tar.TypeChar}}}, nil, "non-regular"},
		"a path that climbs out": {[][]file{{
			{name: "../../etc/cron.d/morzer-payload", body: "x"}}}, nil, "escapes"},
		"an absolute path":   {[][]file{{{name: "/etc/morzer-payload", body: "x"}}}, nil, "absolute"},
		"a whiteout":         {[][]file{{{name: "bin/.wh.xray"}}}, nil, "whiteout"},
		"an opaque whiteout": {[][]file{{{name: "bin/.wh..wh..opq"}}}, nil, "whiteout"},
		"a file two layers write": {[][]file{
			{{name: "bin/xray", body: "1"}}, {{name: "bin/xray", body: "2"}}}, nil, "written twice"},
		"a decompression bomb": {[][]file{{
			{name: "bin/xray", body: strings.Repeat("\x00", 4<<20)}}}, &bomb, "limit"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			l := newLayout(t)
			layers := []ocispec.Descriptor{l.layer(file{name: "ok/first", body: "fine"})}
			for _, files := range tc.layers {
				layers = append(layers, l.layer(files...))
			}
			ref := l.index(entry(l.manifest(true, layers...), darwinArm, true))
			store := newStore(t)
			if tc.limits != nil {
				store.Limits = *tc.limits
			}

			_, err := store.Pull(context.Background(), l.store, "xray", ref, darwinArm)
			require.ErrorIs(t, err, domain.ErrValidation)
			assert.Contains(t, err.Error(), tc.want)
			assert.Empty(t, leftovers(t, store, "xray"))
			for _, p := range []string{"/etc/cron.d/morzer-payload", "/etc/morzer-payload"} {
				_, statErr := os.Stat(p)
				assert.ErrorIs(t, statErr, fs.ErrNotExist)
			}
		})
	}
}

// refusing is a source that fails every request: a pull that reaches it fails.
type refusing struct{}

var errAsked = errors.New("the source was asked")

func (refusing) Resolve(context.Context, string) (ocispec.Descriptor, error) {
	return ocispec.Descriptor{}, errAsked
}

func (refusing) Fetch(context.Context, ocispec.Descriptor) (io.ReadCloser, error) {
	return nil, errAsked
}

func (refusing) Exists(context.Context, ocispec.Descriptor) (bool, error) { return false, errAsked }

// answering is a source that resolves every reference to desc, and fetches
// honestly.
type answering struct {
	oras.ReadOnlyTarget
	desc ocispec.Descriptor
}

func (a answering) Resolve(context.Context, string) (ocispec.Descriptor, error) { return a.desc, nil }

// The pin is the release's digest, not whatever a source resolves it to: a
// source that answers with another index's descriptor gets the pinned index
// read, or a refusal, and never the other payload.
func TestASourceCannotAnswerAPinWithAnotherIndex(t *testing.T) {
	x := newXray(t)
	other := x.index(entry(x.manifest(true, x.layer(file{name: "bin/xray", body: "not pinned"})), darwinArm, true))
	desc, err := x.store.Resolve(context.Background(), pinned(other).String())
	require.NoError(t, err)

	got, err := newStore(t).Pull(context.Background(), answering{x.store, desc}, "xray", x.ref, darwinArm)
	if err == nil {
		assert.Equal(t, x.arm64.Digest.String(), got.Digest)
	} else {
		require.ErrorIs(t, err, domain.ErrDigestMismatch)
	}
}

// serving is a source that serves one blob through wrap, and every other
// one honestly.
type serving struct {
	oras.ReadOnlyTarget
	blob digest.Digest
	wrap func(io.Reader) io.Reader
}

func (s serving) Fetch(ctx context.Context, d ocispec.Descriptor) (io.ReadCloser, error) {
	rc, err := s.ReadOnlyTarget.Fetch(ctx, d)
	if err != nil || d.Digest != s.blob {
		return rc, err
	}
	return struct {
		io.Reader
		io.Closer
	}{s.wrap(rc), rc}, nil
}

type failing struct{ err error }

func (f failing) Read([]byte) (int, error) { return 0, f.err }

// A layer that breaks off part way is a fetch that failed, named by the
// image's reference, not bytes that do not match their digest.
func TestALayerThatBreaksOffIsAFailedFetch(t *testing.T) {
	x := newXray(t)
	reset := errors.New("connection reset by peer")
	src := serving{x.store, x.layers[0].Digest, func(r io.Reader) io.Reader {
		return io.MultiReader(io.LimitReader(r, 10), failing{reset})
	}}
	store := newStore(t)

	_, err := store.Pull(context.Background(), src, "xray", x.ref, darwinArm)
	require.ErrorIs(t, err, reset)
	assert.NotErrorIs(t, err, domain.ErrDigestMismatch)
	assert.Contains(t, err.Error(), x.ref)
	assert.Empty(t, leftovers(t, store, "xray"))
}

// A layer is read to its declared size and one byte past it, whatever a
// source goes on serving: an endless one is refused, not written out.
func TestAnEndlessLayerIsRefusedAtItsDeclaredSize(t *testing.T) {
	x := newXray(t)
	src := serving{x.store, x.layers[0].Digest, func(r io.Reader) io.Reader {
		return io.MultiReader(r, endless{})
	}}
	store := newStore(t)

	_, err := store.Pull(context.Background(), src, "xray", x.ref, darwinArm)
	require.ErrorIs(t, err, domain.ErrDigestMismatch)
	assert.Empty(t, leftovers(t, store, "xray"))
}

type endless struct{}

func (endless) Read(b []byte) (int, error) { return len(b), nil }

// An index or manifest is read into memory, so one a source says is larger
// than any a registry serves is refused before a byte of it is read.
func TestADocumentLargerThanARegistryServesIsRefused(t *testing.T) {
	x := newXray(t)
	desc, err := x.store.Resolve(context.Background(), pinned(x.ref).String())
	require.NoError(t, err)
	desc.Size = 4<<20 + 1

	_, err = newStore(t).Pull(context.Background(), answering{x.store, desc}, "xray", x.ref, darwinArm)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "over the 4194304")
}

// snapshot is every entry under root with what a write would change.
func snapshot(t *testing.T, root string) map[string]string {
	t.Helper()
	out := map[string]string{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[p] = info.Mode().String() + " " + info.ModTime().Format(time.RFC3339Nano) + " " +
			strings.Repeat("x", int(min(info.Size(), 64)))
		return nil
	}))
	return out
}

// §6: a second Pull writes nothing. Nor does it reach the source: an image
// already unpacked is as present as one an engine holds, which is what lets a
// Mac apply without a network.
func TestASecondPullFetchesNothingAndWritesNothing(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	first, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	before := snapshot(t, store.Dir)

	second, err := store.Pull(context.Background(), refusing{}, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	assert.Equal(t, before, snapshot(t, store.Dir))
}

// Lookup finds what a pull unpacked, for its index and platform alone, and
// fetches nothing.
func TestLookupFindsWhatAPullUnpacked(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	_, found, err := store.Lookup("xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.False(t, found, "nothing is pulled yet")

	pulled, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	got, found, err := store.Lookup("xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.True(t, found)
	assert.Equal(t, pulled, got)

	_, found, err = store.Lookup("xray", x.ref, darwinAmd)
	require.NoError(t, err)
	assert.False(t, found, "another platform's")
	_, _, err = store.Lookup("xray", "registry.example/xray:latest", darwinArm)
	require.Error(t, err, "a reference that pins no index")
	_, _, err = store.Lookup("../xray", x.ref, darwinArm)
	require.Error(t, err)
}

// The payload an index selects depends on the platform as well, so what one
// platform's pull recorded is not another's answer.
func TestOneIndexPulledForTwoPlatformsGivesEachItsOwn(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	arm, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)

	amd, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinAmd)
	require.NoError(t, err)
	assert.Equal(t, map[string]string{"usr/local/bin/xray": "amd64 xray"}, tree(t, amd.Root))

	again, err := store.Pull(context.Background(), refusing{}, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm, again)
}

func TestAPayloadWhoseDirectoryIsGoneIsPulledAgain(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	first, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(first.Root))

	_, err = store.Pull(context.Background(), refusing{}, "xray", x.ref, darwinArm)
	require.ErrorIs(t, err, errAsked)
	again, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm64Files, tree(t, again.Root))
}

// A record that does not hold a digest names nothing: the payload is pulled
// again and the record rewritten.
func TestARecordThatHoldsNoDigestIsRewritten(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	record := recordPath(store, "xray", pinned(x.ref))
	require.NoError(t, os.MkdirAll(filepath.Dir(record), 0o755))
	require.NoError(t, os.WriteFile(record, []byte("../../etc\n"), 0o644))

	got, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm64Files, tree(t, got.Root))
	data, err := os.ReadFile(record)
	require.NoError(t, err)
	assert.Equal(t, x.arm64.Digest.String()+"\n", string(data))
}

// §5.3: a directory already there under the manifest's digest is the
// postcondition. A second index naming the same darwin manifest, as a release
// whose Linux images alone changed does, gets the same payload without its
// layers being fetched, and a record of its own.
func TestAnUnpackedPayloadIsThePostconditionForAnotherIndex(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	first, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)

	linux := x.manifest(false, x.layer(file{name: "usr/local/bin/xray", body: "linux, rebuilt"}))
	next := x.index(entry(linux, linuxArm, false), entry(x.arm64, darwinArm, true))
	for _, l := range x.layers {
		x.drop(l.Digest)
	}

	got, err := store.Pull(context.Background(), x.store, "xray", next, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, first, got)
	assert.FileExists(t, recordPath(store, "xray", pinned(next)))
}

// §5.3: nothing on the way to a program may be replaceable by another user.
// The production check, not a stand-in: a directory every user can write is
// refused before anything is written into it, and a payload directory that
// became one is not trusted.
func TestADirectoryAnotherUserCanReplaceIsRefused(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	image := filepath.Join(store.Dir, "xray")
	require.NoError(t, os.MkdirAll(image, 0o755))
	require.NoError(t, os.Chmod(image, 0o777))

	_, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writable by every user")
	assert.Empty(t, leftovers(t, store, "xray"))

	store = newStore(t)
	first, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	require.NoError(t, os.Chmod(first.Root, 0o777))
	_, err = store.Pull(context.Background(), refusing{}, "xray", x.ref, darwinArm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writable by every user")

	// Nor is it trusted when another index selects the same manifest.
	next := x.index(entry(x.arm64, darwinArm, true))
	_, err = store.Pull(context.Background(), x.store, "xray", next, darwinArm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "writable by every user")
	assert.NoFileExists(t, recordPath(store, "xray", pinned(next)))
}

// Something under the payload's name that is not a directory is not a
// payload, and is neither used nor replaced.
func TestAFileUnderThePayloadsNameIsRefused(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	squatter := payloadDir(store, "xray", x.arm64.Digest)
	require.NoError(t, os.MkdirAll(filepath.Dir(squatter), 0o755))
	require.NoError(t, os.WriteFile(squatter, []byte("not a payload"), 0o644))

	_, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "is not a directory")
	data, err := os.ReadFile(squatter)
	require.NoError(t, err)
	assert.Equal(t, "not a payload", string(data))
	assert.NoFileExists(t, recordPath(store, "xray", pinned(x.ref)))
}

// A blob the source does not have is a fetch that failed, named by the
// image's reference, not a digest that did not match.
func TestALayerTheSourceLacksIsNamedAndLeavesNothing(t *testing.T) {
	x := newXray(t)
	x.drop(x.layers[1].Digest)
	store := newStore(t)

	_, err := store.Pull(context.Background(), x.store, "xray", x.ref, darwinArm)
	require.Error(t, err)
	assert.NotErrorIs(t, err, domain.ErrDigestMismatch)
	assert.Contains(t, err.Error(), x.ref)
	assert.Empty(t, leftovers(t, store, "xray"))
}

// An index or manifest that does not parse, or a layer declaring a negative
// size, is refused before any layer is fetched.
func TestAMalformedDocumentIsRefused(t *testing.T) {
	t.Run("an index that is not JSON", func(t *testing.T) {
		l := newLayout(t)
		// oras parses what it stores as an index, so this one is stored as
		// a plain blob, which a source may serve under any type.
		ref := repo + "@" + l.blob("application/octet-stream", []byte("not json")).Digest.String()
		_, err := newStore(t).Pull(context.Background(), l.store, "xray", ref, darwinArm)
		require.ErrorIs(t, err, domain.ErrValidation)
		assert.Contains(t, err.Error(), "is not valid JSON")
	})
	t.Run("a layer of a negative size", func(t *testing.T) {
		l := newLayout(t)
		layer := l.layer(file{name: "bin/xray", body: "x", mode: 0o755})
		layer.Size = -1
		ref := l.index(entry(l.manifest(true, layer), darwinArm, true))
		_, err := newStore(t).Pull(context.Background(), l.store, "xray", ref, darwinArm)
		require.ErrorIs(t, err, domain.ErrValidation)
		assert.Contains(t, err.Error(), "declares a layer of -1 bytes")
	})
}

// An index may leave out its own mediaType, as older tools write it; the
// type the source served it under says what it is then.
func TestAnIndexWithoutItsOwnMediaTypeIsReadByTheSources(t *testing.T) {
	x := newXray(t)
	data, err := json.Marshal(map[string]any{
		"schemaVersion": 2,
		"manifests":     []ocispec.Descriptor{entry(x.arm64, darwinArm, true)},
	})
	require.NoError(t, err)
	ref := repo + "@" + x.blob(ocispec.MediaTypeImageIndex, data).Digest.String()

	got, err := newStore(t).Pull(context.Background(), x.store, "xray", ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm64Files, tree(t, got.Root))
}

// The name and the digest become path segments, so they are refused before
// any path is built: an empty name would otherwise be the store itself.
func TestANameOrReferenceThatCannotBeAPathIsRefusedFirst(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	for _, name := range []string{"", ".", "..", "a/b", "Xray", "-xray", "xray.old"} {
		_, err := store.Pull(context.Background(), x.store, name, x.ref, darwinArm)
		require.ErrorIs(t, err, domain.ErrValidation, "name %q", name)
	}
	_, err := store.Pull(context.Background(), x.store, "xray", repo+":26.11", darwinArm)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "digest")
	for _, p := range []ocispec.Platform{{OS: "darwin", Architecture: "../../x"}, {OS: "", Architecture: "arm64"}} {
		_, err = store.Pull(context.Background(), x.store, "xray", x.ref, p)
		require.ErrorIs(t, err, domain.ErrValidation, "platform %v", p)
		assert.Contains(t, err.Error(), "not a platform")
	}
	_, statErr := os.Stat(store.Dir)
	assert.ErrorIs(t, statErr, fs.ErrNotExist)
}

func naming(images map[string]string) domain.Manifest {
	m := domain.Manifest{Images: map[string]domain.ImageSpec{}}
	for name, ref := range images {
		m.Images[name] = domain.ImageSpec{Ref: ref}
	}
	return m
}

// §5.3, generations: a payload stays while a release the installation keeps
// names it, and goes once none does.
func TestCollectKeepsEveryPayloadAKeptReleaseNames(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	ctx := context.Background()
	payload := func(body string) string {
		return x.index(entry(x.manifest(true, x.layer(file{name: "bin/xray", body: body, mode: 0o755})), darwinArm, true))
	}
	previous, pruned := payload("previous"), payload("pruned")
	// A pruned release's index that selects the current payload.
	sharing := x.index(entry(x.arm64, darwinArm, true),
		entry(x.manifest(false, x.layer(file{name: "linux"})), linuxArm, false))
	pull := func(name, ref string) nativepayload.Payload {
		p, err := store.Pull(ctx, x.store, name, ref, darwinArm)
		require.NoError(t, err)
		return p
	}
	cur, prev, gone := pull("xray", x.ref), pull("xray", previous), pull("xray", pruned)
	shared := pull("xray", sharing)
	proxy := pull("proxy", payload("proxy"))
	image := filepath.Join(store.Dir, "xray")
	staging := filepath.Join(image, ".staging-left-by-a-kill")
	require.NoError(t, os.MkdirAll(filepath.Join(staging, "tree"), 0o700))
	unknown := filepath.Join(image, "README")
	require.NoError(t, os.WriteFile(unknown, []byte("not the store's"), 0o644))

	require.NoError(t, store.Collect([]domain.Manifest{
		naming(map[string]string{"xray": x.ref}),
		naming(map[string]string{"xray": previous}),
		naming(map[string]string{"xray": repo + ":unpinned"}), // names no record
	}))

	assert.DirExists(t, cur.Root)
	assert.DirExists(t, prev.Root)
	assert.Equal(t, cur, shared)
	assert.NoDirExists(t, gone.Root)
	assert.NoFileExists(t, recordPath(store, "xray", pinned(pruned)))
	assert.NoFileExists(t, recordPath(store, "xray", pinned(sharing)))
	assert.FileExists(t, recordPath(store, "xray", pinned(x.ref)))
	assert.FileExists(t, recordPath(store, "xray", pinned(previous)))
	assert.NoDirExists(t, staging)
	assert.FileExists(t, unknown)
	assert.NoDirExists(t, filepath.Dir(proxy.Root))

	// What stayed is still found without a fetch.
	_, err := store.Pull(ctx, refusing{}, "xray", x.ref, darwinArm)
	require.NoError(t, err)
}

// A kept index whose record cannot be read protects a payload nobody can name,
// so nothing of that image is removed (RFC 0031 decision 5's rule).
func TestCollectRemovesNothingOfAnImageWhoseKeptRecordCannotBeRead(t *testing.T) {
	x := newXray(t)
	store := newStore(t)
	ctx := context.Background()
	cur, err := store.Pull(ctx, x.store, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	old := x.index(entry(x.manifest(true, x.layer(file{name: "bin/xray", body: "old", mode: 0o755})), darwinArm, true))
	gone, err := store.Pull(ctx, x.store, "xray", old, darwinArm)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(recordPath(store, "xray", pinned(x.ref)), []byte("not a digest\n"), 0o644))

	require.NoError(t, store.Collect([]domain.Manifest{naming(map[string]string{"xray": x.ref})}))
	assert.DirExists(t, cur.Root)
	assert.DirExists(t, gone.Root)
	assert.FileExists(t, recordPath(store, "xray", pinned(old)))
}

func TestCollectOnAStoreThatIsNotThereDoesNothing(t *testing.T) {
	require.NoError(t, newStore(t).Collect(nil))
}

// The registry path: the same layout served over HTTP on loopback and reached
// through the production client, digest checks included.
func TestAPayloadArrivesFromARegistryAsFromItsLayout(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	x := newXray(t)
	srv, err := ociserve.Start(x.dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })
	ref := srv.Addr() + "/morzecrew/xray@" + pinned(x.ref).String()
	spec := domain.ImageSpec{Ref: ref}

	src, err := nativepayload.Source(context.Background(), spec, "")
	require.NoError(t, err)
	got, err := newStore(t).Pull(context.Background(), src, "xray", ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm64Files, tree(t, got.Root))

	x.tamper(x.layers[1].Digest)
	src, err = nativepayload.Source(context.Background(), spec, "")
	require.NoError(t, err)
	store := newStore(t)
	_, err = store.Pull(context.Background(), src, "xray", ref, darwinArm)
	require.ErrorIs(t, err, domain.ErrDigestMismatch)
	assert.Empty(t, leftovers(t, store, "xray"))
}

func TestARegistryThatHasNoSuchImageSaysSo(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	x := newXray(t)
	srv, err := ociserve.Start(x.dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = srv.Close() })
	ref := srv.Addr() + "/morzecrew/xray@" + digest.FromString("not pushed").String()

	src, err := nativepayload.Source(context.Background(), domain.ImageSpec{Ref: ref}, "")
	require.NoError(t, err)
	_, err = newStore(t).Pull(context.Background(), src, "xray", ref, darwinArm)
	require.Error(t, err)
	assert.Contains(t, err.Error(), ref)
}

// §5.3: an image `from: bundle` is read from the bundle's OCI layout instead
// of the registry.
func TestABundledImageIsReadFromTheReleaseLayout(t *testing.T) {
	x := newXray(t)
	release := t.TempDir()
	require.NoError(t, os.CopyFS(filepath.Join(release, "images"), os.DirFS(x.dir)))
	spec := domain.ImageSpec{Ref: x.ref, From: domain.ImageFromBundle}

	src, err := nativepayload.Source(context.Background(), spec, release)
	require.NoError(t, err)
	got, err := newStore(t).Pull(context.Background(), src, "xray", x.ref, darwinArm)
	require.NoError(t, err)
	assert.Equal(t, arm64Files, tree(t, got.Root))

	_, err = nativepayload.Source(context.Background(), spec, t.TempDir())
	require.ErrorIs(t, err, domain.ErrValidation)
}
