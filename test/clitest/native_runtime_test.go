package clitest_test

import (
	"bytes"
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/opencontainers/go-digest"
	ocispec "github.com/opencontainers/image-spec/specs-go/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2/content/oci"

	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/test/clitest"
	"github.com/morzecrew/morzer/test/fakes"
)

// RFC 0074 P2 through `release verify`: a release declaring launchd, whose
// service files are read and judged before any host runs them.

// launchdServices runs the example's two services natively: app from the xray
// payload, db from a file of the release.
const launchdServices = `services:
  app:
    program: {image: xray, path: bin/xray}
    user: demo
  db:
    program: {release: bin/db}
    user: demo
`

// nativeIndex is an index marking a native payload for each platform given,
// as os/architecture. Verify reads the index alone, so the manifests it names
// need not be in the registry.
func nativeIndex(platforms ...string) []byte {
	var entries []string
	for i, p := range platforms {
		os, arch, _ := strings.Cut(p, "/")
		entries = append(entries, `{"mediaType":"`+ocispec.MediaTypeImageManifest+`",`+
			`"digest":"sha256:`+strings.Repeat(string(rune('a'+i)), 64)+`","size":2,`+
			`"platform":{"os":"`+os+`","architecture":"`+arch+`"},`+
			`"annotations":{"`+nativepayload.MarkerKey+`":"`+nativepayload.MarkerValue+`"}}`)
	}
	return []byte(`{"schemaVersion":2,"mediaType":"` + ocispec.MediaTypeImageIndex + `",` +
		`"manifests":[` + strings.Join(entries, ",") + `]}`)
}

// launchdManifest declares launchd beside compose, made for both platforms at
// the floor that reads service files, keeping no data as decision 5 has it.
const launchdManifest = `api_version: selfhost/v1alpha1
kind: application-release
metadata:
  name: demo
  version: 1.2.0
providers:
  runtime: {name: compose, version: ">=2.30"}
  secrets: {name: sops-age}
runtimes:
  compose:
    files: [compose/compose.yaml]
  launchd:
    files: [launchd/services.yaml]
requirements:
  platforms: [linux, darwin]
  architectures: [amd64, arm64]
images:
  xray: XRAY
secrets:
  source: /etc/demo/secrets.sops.yaml
  render_to: /run/demo/secrets
  schema: secrets.schema.yaml
backup:
  data: none
compatibility:
  min_manager_version: "MIN"
`

// withLaunchd is a bundle declaring launchd, with its xray payload pinned in
// an in-process registry whose index is given.
func withLaunchd(t *testing.T, index []byte) (*clitest.Runner, *fakes.Registry) {
	t.Helper()
	r, reg := clitest.New(t), fakes.NewRegistry()
	srv := httptest.NewServer(reg)
	t.Cleanup(srv.Close)
	ref := strings.TrimPrefix(srv.URL, "http://") + "/demo/xray@" +
		reg.Put("demo/xray", "", ocispec.MediaTypeImageIndex, index)

	write := func(name, data string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(r.Bundle, name)), 0o755))
		require.NoError(t, os.WriteFile(filepath.Join(r.Bundle, name), []byte(data), 0o600))
	}
	write("manifest.yaml", strings.NewReplacer("XRAY", ref, "MIN", domain.NativeRuntimesMinManagerVersion).
		Replace(launchdManifest))
	write("compose/compose.yaml", "services:\n  app: {image: \"${DEMO_IMAGE_XRAY}\"}\n  db: {image: \"${DEMO_IMAGE_XRAY}\"}\n")
	write("launchd/services.yaml", launchdServices)
	write("bin/db", "#!/bin/sh\n")
	require.NoError(t, os.Chmod(filepath.Join(r.Bundle, "bin", "db"), 0o755))
	write("secrets.schema.yaml", "api_version: selfhost/v1alpha1\nsecrets:\n"+
		"  - name: token\n    description: API token\n    required: true\n"+
		"    generator: {kind: hex, length: 32}\n    services: [app, db]\n")
	return r, reg
}

func TestVerifyReadsALaunchdRelease(t *testing.T) {
	r, reg := withLaunchd(t, nativeIndex("darwin/arm64", "linux/amd64"))
	r.Run("release", "verify", r.Bundle).ExitCode(0)
	assert.Positive(t, reg.Requests(), "the payload's index was not read")

	// A release no native runtime reads asks nothing of a registry.
	editBundle(t, r, "manifest.yaml", "  launchd:\n    files: [launchd/services.yaml]\n", "")
	editBundle(t, r, "manifest.yaml", "  platforms: [linux, darwin]\n", "  platforms: [linux]\n")
	before := reg.Requests()
	r.Run("release", "verify", r.Bundle).ExitCode(0)
	assert.Equal(t, before, reg.Requests())
}

// Decision 23: a payload is looked for on each platform launchd runs on, for
// each architecture a manager is built for there, darwin/arm64 alone here.
func TestVerifyRefusesAnImageWithNoPayloadForAPlatform(t *testing.T) {
	r, _ := withLaunchd(t, nativeIndex("linux/amd64"))
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("image xray has no native payload for darwin/arm64")
}

func TestVerifyNamesTheImageWhoseRegistryItCannotReach(t *testing.T) {
	r, _ := withLaunchd(t, nativeIndex("darwin/arm64"))
	path := filepath.Join(r.Bundle, "manifest.yaml")
	data, err := os.ReadFile(path)
	require.NoError(t, err)
	at := strings.Index(string(data), "  xray: ") + len("  xray: ")
	host := string(data[at : at+strings.Index(string(data[at:]), "/")])
	require.NoError(t, os.WriteFile(path, []byte(strings.Replace(string(data), host, "127.0.0.1:1", 1)), 0o600))
	r.Run("release", "verify", r.Bundle).Failed().OutputContains("127.0.0.1:1/demo/xray")
}

// What launchd cannot hold is refused by what it lacks, and what its files say
// is judged against the manifest as Compose's are.
func TestVerifyRefusesWhatLaunchdCannotHold(t *testing.T) {
	for _, tc := range []struct {
		name, file, old, new, want string
	}{
		{"data a backup would miss", "manifest.yaml", "backup:\n  data: none\n", "",
			"- launchd keeps no data a backup can capture, so the release must declare backup.data: none"},
		{"a secret as a variable", "secrets.schema.yaml", "    services: [app, db]\n",
			"    services: [app, db]\n    env: DEMO_TOKEN\n",
			`- launchd cannot give secret "token" to a service as the variable DEMO_TOKEN`},
		{"a release made for Linux alone", "manifest.yaml", "  platforms: [linux, darwin]\n", "  platforms: [linux]\n",
			"- launchd runs on darwin, which requirements.platforms does not list"},
		{"a manager too old for its files", "manifest.yaml",
			`min_manager_version: "` + domain.NativeRuntimesMinManagerVersion + `"`, `min_manager_version: "0.23.0"`,
			"- launchd: the files are read by a manager of " + domain.NativeRuntimesMinManagerVersion + " or later"},
		{"an image the manifest lacks", "launchd/services.yaml", "{image: xray,", "{image: ghost,",
			`- launchd: a service runs a program of image "ghost", which images does not declare`},
		{"a service file it cannot read", "launchd/services.yaml", "    user: demo\n  db:", "    usr: demo\n  db:",
			"launchd: launchd/services.yaml is not a valid service file"},
		{"a program the release does not carry", "launchd/services.yaml", "{release: bin/db}", "{release: bin/dbx}",
			`launchd: the service files launchd/services.yaml name programs the release does not run`},
		{"a dependency cycle", "launchd/services.yaml", "    user: demo\n  db:",
			"    user: demo\n    depends_on: [db]\n  db:\n    depends_on: [app]",
			"launchd: the service files launchd/services.yaml are not valid"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, _ := withLaunchd(t, nativeIndex("darwin/arm64"))
			editBundle(t, r, tc.file, tc.old, tc.new)
			r.Run("release", "verify", r.Bundle).Failed().OutputContains(tc.want)
		})
	}
}

// A secret may restart a service one runtime defines and another does not, as
// it may one only some platforms define: each runtime restarts the services
// it defines (#697). A service no runtime defines is still refused, once and
// naming no runtime.
func TestVerifyFindsASecretsServiceInAnyRuntime(t *testing.T) {
	r, _ := withLaunchd(t, nativeIndex("darwin/arm64"))
	editBundle(t, r, "launchd/services.yaml", "  db:\n", "  database:\n")
	r.Run("release", "verify", r.Bundle).ExitCode(0)

	editBundle(t, r, "secrets.schema.yaml", "services: [app, db]", "services: [app, dbb]")
	failed := r.Run("release", "verify", r.Bundle).Failed().
		OutputContains(`- secret "token" restarts service "dbb", which no runtime file defines`)
	assert.Equal(t, 1, strings.Count(failed.Stdout+failed.Stderr, `restarts service "dbb"`))
}

// A bundled image's index is read from the bundle's own layout, and no
// registry is asked.
func TestVerifyReadsABundledPayloadFromTheLayout(t *testing.T) {
	r, reg := withLaunchd(t, nativeIndex("darwin/arm64"))
	manifest := filepath.Join(r.Bundle, "manifest.yaml")
	original, err := os.ReadFile(manifest)
	require.NoError(t, err)

	// bundle pins xray to an index marking the platforms given, the one image
	// of a new layout.
	bundle := func(platforms ...string) {
		t.Helper()
		dir := filepath.Join(r.Bundle, "images")
		require.NoError(t, os.RemoveAll(dir))
		store, err := oci.New(dir)
		require.NoError(t, err)
		index := nativeIndex(platforms...)
		desc := ocispec.Descriptor{MediaType: ocispec.MediaTypeImageIndex,
			Digest: digest.FromBytes(index), Size: int64(len(index))}
		require.NoError(t, store.Push(context.Background(), desc, bytes.NewReader(index)))
		ref := "registry.example/demo/xray@" + desc.Digest.String()
		require.NoError(t, store.Tag(context.Background(), desc, ref))
		text := string(original)
		at := strings.Index(text, "  xray: ")
		end := at + strings.Index(text[at:], "\n")
		require.NoError(t, os.WriteFile(manifest,
			[]byte(text[:at]+"  xray:\n    ref: "+ref+"\n    from: bundle"+text[end:]), 0o600))
	}

	before := reg.Requests()
	bundle("darwin/arm64")
	r.Run("release", "verify", r.Bundle).ExitCode(0)
	bundle("linux/amd64")
	r.Run("release", "verify", r.Bundle).Failed().
		OutputContains("image xray has no native payload for darwin/arm64")
	assert.Equal(t, before, reg.Requests())
}

// The release the authoring page on native services walks through verifies,
// its proxy's payload served for darwin/arm64 at the reference the manifest
// pins, so the page cannot include a file a manager would refuse.
func TestVerifyAcceptsTheLaunchdExample(t *testing.T) {
	r, reg := clitest.New(t), fakes.NewRegistry()
	srv := httptest.NewServer(reg)
	t.Cleanup(srv.Close)
	index := reg.Put("demo/proxy", "", ocispec.MediaTypeImageIndex, nativeIndex("darwin/arm64"))
	ref := strings.TrimPrefix(srv.URL, "http://") + "/demo/proxy@" + index

	bundle := filepath.Join(t.TempDir(), "bundle-launchd")
	require.NoError(t, os.CopyFS(bundle, os.DirFS(filepath.Join("..", "..", "testdata", "bundle-launchd"))))
	manifest := filepath.Join(bundle, "manifest.yaml")
	data, err := os.ReadFile(manifest)
	require.NoError(t, err)
	pinned := "registry.example/demo/proxy@sha256:" + strings.Repeat("0", 63) + "3"
	require.Contains(t, string(data), pinned)
	require.NoError(t, os.WriteFile(manifest, []byte(strings.Replace(string(data), pinned, ref, 1)), 0o600))

	r.Run("release", "verify", bundle).ExitCode(0)
	assert.False(t, reg.ReadAt(index).IsZero(), "the payload's index was not read")
}
