//go:build docker

package suite

import (
	"bytes"
	"context"
	"debug/macho"
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content"
	"oras.land/oras-go/v2/content/oci"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
)

// xrayIndex is the xray image platform-images#219 published: Linux images for
// two architectures, their attestations, and a darwin/arm64 manifest that
// carries the payload but not the marker. Pinned, so it stays the unmarked
// case after platform-images#222 marks a new digest.
const (
	xrayIndex  = "ghcr.io/morzecrew/xray@sha256:5d208fabd049cfe6d69e17f184c54e54aa50005befb333f9db6a7ce17e0382e5"
	xrayDarwin = "sha256:0fb053a68a28aa9328ed2622d276ab8e95a8d84dd58d3bd6bed8e0d5f24f451a"
)

// RFC 0074 §6, against the real image: the published index is refused for
// darwin/arm64, since nothing in it is marked, and its darwin manifest, once
// marked, unpacks into the files the image carries, as arm64 Mach-O.
func TestTheRealXrayPayloadIsChosenOnlyWhenMarked(t *testing.T) {
	t.Setenv("DOCKER_CONFIG", t.TempDir())
	ctx := context.Background()
	darwinArm := ocispec.Platform{OS: "darwin", Architecture: "arm64"}

	src, err := nativepayload.Source(ctx, domain.ImageSpec{Ref: xrayIndex}, "")
	require.NoError(t, err)
	store := nativepayload.New(filepath.Join(t.TempDir(), "images"))
	_, err = store.Pull(ctx, src, "xray", xrayIndex, darwinArm)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "image xray has no native payload for darwin/arm64")

	// The marked copy is a local stand-in until platform-images#222 marks
	// the published index: the same config and layers, fetched from the
	// registry by digest, under a manifest and an index that carry the
	// marker.
	layout, err := oci.New(t.TempDir())
	require.NoError(t, err)
	darwin, err := src.Resolve(ctx, xrayDarwin)
	require.NoError(t, err)
	require.NoError(t, oras.CopyGraph(ctx, src, layout, darwin, oras.DefaultCopyGraphOptions))
	data, err := content.FetchAll(ctx, layout, darwin)
	require.NoError(t, err)
	var manifest ocispec.Manifest
	require.NoError(t, json.Unmarshal(data, &manifest))
	manifest.Annotations = map[string]string{nativepayload.MarkerKey: nativepayload.MarkerValue}
	marked := push(t, layout, ocispec.MediaTypeImageManifest, manifest)
	marked.Platform = &darwinArm
	marked.Annotations = manifest.Annotations
	index := push(t, layout, ocispec.MediaTypeImageIndex, ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2},
		MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{marked},
	})

	got, err := store.Pull(ctx, layout, "xray", "ghcr.io/morzecrew/xray@"+index.Digest.String(), darwinArm)
	require.NoError(t, err)
	var files []string
	require.NoError(t, filepath.WalkDir(got.Root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		require.True(t, d.Type().IsRegular(), "%s is not a regular file", p)
		rel, _ := filepath.Rel(got.Root, p)
		files = append(files, filepath.ToSlash(rel))
		return nil
	}))
	assert.ElementsMatch(t, []string{
		"usr/local/bin/xray",
		"usr/local/bin/xray-entrypoint",
		"usr/local/share/xray/geoip.dat",
		"usr/local/share/xray/geosite.dat",
	}, files)
	for _, bin := range []string{"usr/local/bin/xray", "usr/local/bin/xray-entrypoint"} {
		f, err := macho.Open(filepath.Join(got.Root, bin))
		require.NoError(t, err, bin)
		assert.Equal(t, macho.CpuArm64, f.Cpu, bin)
		require.NoError(t, f.Close())
		info, err := os.Stat(filepath.Join(got.Root, bin))
		require.NoError(t, err)
		assert.Equal(t, os.FileMode(0o755), info.Mode().Perm(), bin)
	}
}

func push(t *testing.T, layout *oci.Store, mediaType string, v any) ocispec.Descriptor {
	t.Helper()
	data, err := json.Marshal(v)
	require.NoError(t, err)
	desc := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
	require.NoError(t, layout.Push(context.Background(), desc, bytes.NewReader(data)))
	return desc
}
