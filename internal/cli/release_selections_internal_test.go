package cli

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/adapters/runtime/compose"
	"github.com/morzecrew/morzer/internal/adapters/runtime/launchd"
	"github.com/morzecrew/morzer/internal/adapters/runtime/quadlet"
	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// Which selections `release verify` reads: each one a deployment can make, so
// it refuses no release every selection of which validates, and refuses one
// whose smaller selection fails (RFC 0074 decision 84).

// bundleAt writes files under a new release root and returns it.
func bundleAt(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, body := range files {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o755))
		mode := os.FileMode(0o600)
		if strings.HasPrefix(name, "bin/") {
			mode = 0o755 // a program
		}
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(body), mode))
	}
	return root
}

// nativeRelease is a launchd release of the files under root, base first.
func nativeRelease(root string, decl domain.RuntimeDecl) domain.Release {
	return domain.Release{Root: root, Manifest: domain.Manifest{
		Metadata:      domain.Metadata{Name: "demo"},
		Compatibility: domain.Compatibility{MinManagerVersion: domain.MustParseVersion("0.26.0")},
		Requirements:  domain.Requirements{Platforms: []domain.Platform{domain.PlatformDarwin}},
		Runtimes:      domain.Runtimes{"launchd": decl},
		Backup:        domain.BackupSpec{Data: domain.BackupDataNone},
	}}
}

const twoServices = `services:
  a:
    program: {release: bin/a}
    user: _demo
  b:
    program: {release: bin/b}
    user: _demo
`

func files(names ...string) []domain.RuntimeFile {
	out := make([]domain.RuntimeFile, len(names))
	for i, n := range names {
		out[i] = domain.RuntimeFile{File: n}
	}
	return out
}

// Two alternatives each add one direction of an edge: together they make a
// cycle, which no selection has, since they never deploy together.
func TestVerifyReadsAlternativeProfilesApart(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"bin/a": "a", "bin/b": "b",
		"services.yaml": twoServices,
		"one.yaml":      "services:\n  a:\n    depends_on: [b]\n",
		"two.yaml":      "services:\n  b:\n    depends_on: [a]\n",
	})
	rel := nativeRelease(root, domain.RuntimeDecl{
		Files:    files("services.yaml"),
		Profiles: map[string][]domain.RuntimeFile{"one": files("one.yaml"), "two": files("two.yaml")},
	})
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{launchd.New()}, io.Discard)
	require.NoError(t, err, "a cycle only two alternatives make together is no selection's")
}

// A defect one selection has is refused, and named by it, though a larger
// selection, which a combinable profile completes, has none.
func TestVerifyRefusesADefectOnlyASmallerSelectionHas(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"bin/a": "a", "bin/b": "b", "bin/cache": "c",
		"services.yaml": twoServices,
		"embedded.yaml": "services:\n  a:\n    depends_on: [cache]\n",
		"cache.yaml":    "services:\n  cache:\n    program: {release: bin/cache}\n    user: _demo\n",
	})
	rel := nativeRelease(root, domain.RuntimeDecl{
		Files:      files("services.yaml"),
		Profiles:   map[string][]domain.RuntimeFile{"embedded": files("embedded.yaml"), "cache": files("cache.yaml")},
		Combinable: []string{"cache"},
	})
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{launchd.New()}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "with profile embedded")
	assert.Contains(t, err.Error(), `depends_on names "cache", which no file defines`)
}

// Past the cap, verify reads each alternative with every combinable profile
// and says the smaller selections went unread: the defect above passes.
func TestVerifyPastTheCapReadsEachAlternativeWithEveryCombinable(t *testing.T) {
	body := map[string]string{
		"bin/a": "a", "bin/b": "b", "bin/cache": "c",
		"services.yaml": twoServices,
		"embedded.yaml": "services:\n  a:\n    depends_on: [cache]\n",
		"cache.yaml":    "services:\n  cache:\n    program: {release: bin/cache}\n    user: _demo\n",
	}
	decl := domain.RuntimeDecl{
		Files:      files("services.yaml"),
		Profiles:   map[string][]domain.RuntimeFile{"embedded": files("embedded.yaml"), "cache": files("cache.yaml")},
		Combinable: []string{"cache"},
	}
	// Eight more combinable profiles: (1 + 1) · 2^9 = 1024 selections.
	for i := range 8 {
		name := fmt.Sprintf("x%d", i)
		body[name+".yaml"] = fmt.Sprintf("services:\n  b:\n    environment: {X%d: \"1\"}\n", i)
		decl.Profiles[name] = files(name + ".yaml")
		decl.Combinable = append(decl.Combinable, name)
	}
	var warn strings.Builder
	_, err := checkRuntimeFiles(nativeRelease(bundleAt(t, body), decl), domain.SecretSchema{},
		[]ports.Runtime{launchd.New()}, &warn)
	require.NoError(t, err, "the defect is in a smaller selection, which past the cap is not read")
	assert.Contains(t, warn.String(), "1024 selections of profiles on darwin, more than the 256 verify reads")
}

// The unit reader refuses a unit file listed twice. Two alternatives that
// each carry the same one never deploy together, so neither is refused.
func TestVerifyReadsAlternativesThatCarryOneUnitApart(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"quadlet/demo-app.container":         "[Container]\nImage=app\n",
		"quadlet/embedded/demo-db.container": "[Container]\nImage=db\n",
		"quadlet/external/demo-db.container": "[Container]\nImage=proxy\n",
	})
	rel := domain.Release{Root: root, Manifest: domain.Manifest{
		Metadata: domain.Metadata{Name: "demo"},
		Runtimes: domain.Runtimes{"quadlet": {
			Files: files("quadlet/demo-app.container"),
			Profiles: map[string][]domain.RuntimeFile{
				"embedded": files("quadlet/embedded/demo-db.container"),
				"external": files("quadlet/external/demo-db.container"),
			},
		}},
	}}
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{quadlet.New(nil)}, io.Discard)
	require.NoError(t, err, "each alternative's demo-db.container is the only one its selection has")
}

// A profile narrowed to Linux is not layered into the darwin files, so what
// its files hold is found on Linux alone.
func TestVerifyLayersANarrowedProfileOnlyWhereItRuns(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"compose.yaml": "services:\n  app:\n    image: app\n",
		"tun.yaml":     "services:\n  vpn:\n    image: ${DEMO_IMAGE_VPN}\n",
	})
	rel := domain.Release{Root: root, Manifest: domain.Manifest{
		Metadata:      domain.Metadata{Name: "demo"},
		Compatibility: domain.Compatibility{MinManagerVersion: domain.MustParseVersion("0.26.0")},
		Requirements:  domain.Requirements{Platforms: []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}},
		Runtimes: domain.Runtimes{"compose": {
			Files:     files("compose.yaml"),
			Profiles:  map[string][]domain.RuntimeFile{"tun": files("tun.yaml")},
			Platforms: map[string][]domain.Platform{"tun": {domain.PlatformLinux}},
		}},
	}}
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{compose.New(nil)}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "linux with profile tun: DEMO_IMAGE_VPN is interpolated")
}

// Selections whose files are the same are read once, and a problem found in
// those files names each of them.
func TestVerifyNamesEverySelectionThatSharesTheFiles(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"bin/a": "a", "bin/b": "b",
		"services.yaml": twoServices + "    environment: {X: \"${DEMO_PARAM_NOPE}\"}\n",
		"x.yaml":        "services:\n  b:\n    args: [--tun]\n",
		"y.yaml":        "services:\n  b:\n    environment: {X: fixed}\n",
	})
	rel := nativeRelease(root, domain.RuntimeDecl{
		Files: files("services.yaml"),
		Profiles: map[string][]domain.RuntimeFile{
			// On darwin, x layers nothing, so it reads what no profile does.
			"x": {{File: "x.yaml", Platforms: []domain.Platform{domain.PlatformLinux}}},
			"y": files("y.yaml"),
		},
	})
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{launchd.New()}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "with no profile and 1 other selection: DEMO_PARAM_NOPE is interpolated")
}

// Two platforms whose files are the same, but layered by different
// selections, are read apart, so a problem names both selections.
func TestVerifyKeepsEachPlatformsSelectionsWhenTheirFilesAgree(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"compose.yaml": "services:\n  app:\n    image: app\n",
		"overlay.yaml": "services:\n  vpn:\n    image: ${DEMO_PARAM_NOPE}\n",
	})
	rel := domain.Release{Root: root, Manifest: domain.Manifest{
		Metadata:      domain.Metadata{Name: "demo"},
		Compatibility: domain.Compatibility{MinManagerVersion: domain.MustParseVersion("0.26.0")},
		Requirements:  domain.Requirements{Platforms: []domain.Platform{domain.PlatformLinux, domain.PlatformDarwin}},
		Runtimes: domain.Runtimes{"compose": {
			Files:    files("compose.yaml"),
			Profiles: map[string][]domain.RuntimeFile{"x": files("overlay.yaml"), "y": files("overlay.yaml")},
			Platforms: map[string][]domain.Platform{
				"x": {domain.PlatformLinux}, "y": {domain.PlatformDarwin},
			},
		}},
	}}
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{compose.New(nil)}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "linux, darwin with profile x and 1 other selection: DEMO_PARAM_NOPE")
}

// A file that cannot be read for selections sharing it names them all.
func TestVerifyNamesEverySelectionAReaderRefuses(t *testing.T) {
	root := bundleAt(t, map[string]string{
		"bin/a": "a", "bin/b": "b",
		"services.yaml": twoServices,
		"overlay.yaml":  "services:\n  a:\n    depends_on: [ghost]\n",
	})
	rel := nativeRelease(root, domain.RuntimeDecl{
		Files:    files("services.yaml"),
		Profiles: map[string][]domain.RuntimeFile{"x": files("overlay.yaml"), "y": files("overlay.yaml")},
	})
	_, err := checkRuntimeFiles(rel, domain.SecretSchema{}, []ports.Runtime{launchd.New()}, io.Discard)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "with profile x and 1 other selection: ")
	assert.Contains(t, err.Error(), `depends_on names "ghost", which no file defines`)
}
