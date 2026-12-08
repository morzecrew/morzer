// Package payloadtest writes an OCI image layout holding a native payload, for
// the tests of the adapters that run one. nativepayload's own tests build
// layouts piece by piece, to tamper with them; this is the whole, valid one.
package payloadtest

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"

	"github.com/opencontainers/go-digest"
	specs "github.com/opencontainers/image-spec/specs-go"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/content/oci"
	"oras.land/oras-go/v2/errdef"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
)

// Layout writes, under dir, an OCI image layout holding an index that marks
// one native payload for platform, whose one layer holds files, each
// executable, and returns the reference pinning that index in repo.
func Layout(t testing.TB, dir, repo string, platform ocispec.Platform, files map[string]string) string {
	t.Helper()
	ctx := context.Background()
	store, err := oci.New(dir)
	require.NoError(t, err)
	push := func(mediaType string, data []byte) ocispec.Descriptor {
		d := ocispec.Descriptor{MediaType: mediaType, Digest: digest.FromBytes(data), Size: int64(len(data))}
		if err := store.Push(ctx, d, bytes.NewReader(data)); !errors.Is(err, errdef.ErrAlreadyExists) {
			require.NoError(t, err)
		}
		return d
	}
	marker := map[string]string{nativepayload.MarkerKey: nativepayload.MarkerValue}

	var layer bytes.Buffer
	zw := gzip.NewWriter(&layer)
	tw := tar.NewWriter(zw)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		require.NoError(t, tw.WriteHeader(&tar.Header{
			Name: name, Typeflag: tar.TypeReg, Mode: 0o755, Size: int64(len(files[name])),
		}))
		_, err := tw.Write([]byte(files[name]))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	require.NoError(t, zw.Close())

	config := push(ocispec.MediaTypeImageConfig,
		[]byte(`{"os":"`+platform.OS+`","architecture":"`+platform.Architecture+`"}`))
	manifest, err := json.Marshal(ocispec.Manifest{
		Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageManifest,
		Config: config, Layers: []ocispec.Descriptor{push(ocispec.MediaTypeImageLayerGzip, layer.Bytes())},
		Annotations: marker,
	})
	require.NoError(t, err)
	entry := push(ocispec.MediaTypeImageManifest, manifest)
	entry.Platform, entry.Annotations = &platform, marker

	index, err := json.Marshal(ocispec.Index{
		Versioned: specs.Versioned{SchemaVersion: 2}, MediaType: ocispec.MediaTypeImageIndex,
		Manifests: []ocispec.Descriptor{entry},
	})
	require.NoError(t, err)
	pinned := push(ocispec.MediaTypeImageIndex, index)
	require.NoError(t, store.Tag(ctx, pinned, pinned.Digest.String()))
	return repo + "@" + pinned.Digest.String()
}
