package launchd

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload/payloadtest"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

var darwinArm = ocispec.Platform{OS: "darwin", Architecture: "arm64"}

const xrayService = `services:
  xray:
    program: {image: xray, path: usr/local/bin/xray}
    user: _proxy
`

// A registry image a service runs is pulled into the installation's store,
// and Up runs the program from the payload.
func TestPullUnpacksWhatAServiceRuns(t *testing.T) {
	h := newHost(t)
	h.r.platform = darwinArm
	layout := t.TempDir()
	ref := payloadtest.Layout(t, layout, "registry.example/xray", darwinArm,
		map[string]string{"usr/local/bin/xray": "xray-1"})
	opened := 0
	h.r.source = func(ctx context.Context, spec domain.ImageSpec, _ string) (oras.ReadOnlyTarget, error) {
		require.Equal(t, ref, spec.Ref)
		opened++
		return oci.NewFromFS(ctx, os.DirFS(layout))
	}
	require.NoError(t, os.WriteFile(h.cfg.Files[0], []byte(xrayService), 0o644))
	h.cfg.Images = map[string]string{"xray": ref, "db": "registry.example/db@sha256:" + ref[len(ref)-64:]}

	require.NoError(t, h.r.Pull(ctx, h.cfg, []string{"registry.example/other@sha256:00"}))
	assert.Zero(t, opened, "an image no ref asked for is not fetched")

	require.NoError(t, h.r.Pull(ctx, h.cfg, []string{ref, h.cfg.Images["db"]}))
	assert.Equal(t, 1, opened, "only the image a service runs is fetched")
	payload, found, err := nativepayload.New(nativehost.ImagesDir(h.paths)).Lookup("xray", ref, darwinArm)
	require.NoError(t, err)
	require.True(t, found)

	h.up(t)
	assert.Contains(t, h.plist(t, "xray"), filepath.Join(payload.Root, "usr/local/bin/xray"))
}

// A bundle's payload is unpacked out of its layout when a launchd service
// file of any profile runs it; an image only another runtime runs is not.
func TestIngestUnpacksWhatALaunchdServiceRuns(t *testing.T) {
	h := newHost(t)
	h.r.platform = darwinArm
	root := t.TempDir()
	ref := payloadtest.Layout(t, filepath.Join(root, "images"), "registry.example/xray", darwinArm,
		map[string]string{"usr/local/bin/xray": "xray-1"})
	require.NoError(t, os.WriteFile(filepath.Join(root, "base.yaml"), []byte("services: {}\n"), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(root, "proxy.yaml"), []byte(xrayService), 0o644))
	rel := domain.Release{Root: root, Manifest: domain.Manifest{
		Images: map[string]domain.ImageSpec{
			"xray": {Ref: ref, From: domain.ImageFromBundle},
			"db":   {Ref: "registry.example/db@sha256:" + ref[len(ref)-64:], From: domain.ImageFromBundle},
		},
		Runtimes: domain.Runtimes{Name: {
			Files:    []domain.RuntimeFile{{File: "base.yaml"}},
			Profiles: map[string][]domain.RuntimeFile{"proxy": {{File: "proxy.yaml"}}},
		}},
	}}

	require.NoError(t, h.r.ingest(ctx, rel, []string{ref, rel.Manifest.Images["db"].Ref}))
	_, found, err := nativepayload.New(nativehost.ImagesDir(h.paths)).Lookup("xray", ref, darwinArm)
	require.NoError(t, err)
	assert.True(t, found)
	_, found, err = nativepayload.New(nativehost.ImagesDir(h.paths)).Lookup("db", rel.Manifest.Images["db"].Ref, darwinArm)
	require.NoError(t, err)
	assert.False(t, found, "an image no launchd service runs is not launchd's to unpack")

	rel.Manifest.Runtimes = domain.Runtimes{}
	require.NoError(t, h.r.ingest(ctx, rel, []string{ref}), "a release launchd does not run asks nothing")
}

// A program its payload does not hold is refused before any plist is written,
// naming the path, rather than loaded for launchd to fail to spawn.
func TestAProgramItsPayloadLacksIsRefused(t *testing.T) {
	h := newHost(t)
	h.r.platform = darwinArm
	layout := t.TempDir()
	ref := payloadtest.Layout(t, layout, "registry.example/xray", darwinArm,
		map[string]string{"usr/local/bin/other": "other-1"})
	h.r.source = func(ctx context.Context, _ domain.ImageSpec, _ string) (oras.ReadOnlyTarget, error) {
		return oci.NewFromFS(ctx, os.DirFS(layout))
	}
	require.NoError(t, os.WriteFile(h.cfg.Files[0], []byte(xrayService), 0o644))
	h.cfg.Images = map[string]string{"xray": ref}
	require.NoError(t, h.r.Pull(ctx, h.cfg, []string{ref}))

	err := h.r.Up(ctx, h.cfg, ports.UpOptions{})
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "usr/local/bin/xray")
	assert.Empty(t, h.f.took())
	assert.NoFileExists(t, filepath.Join(h.r.daemonDir, Label("demo", "xray")+".plist"))
}
