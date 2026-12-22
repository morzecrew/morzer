package suite

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/lifecycle/ops"
	"github.com/morzecrew/morzer/internal/release"
)

// RFC 0080 P2: a runtime file or a configuration entry restricted to the
// platforms it is for. The harness runs on Linux and says which platform it is,
// so a file chosen by runtime.GOOS rather than by the platform the manager
// compares a release with would show here.

// withPlatformFiles is an installation of a release made for both platforms, at
// the floor that reads a file's platforms, after edit has changed its bundle.
func withPlatformFiles(t *testing.T, edit func(h *harness)) *harness {
	t.Helper()
	h := newHarness(t)
	madeForDarwin(t, h.Release.Root)
	patchManifest(t, h.Release.Root, `min_manager_version: "`+domain.PlatformsMinManagerVersion+`"`,
		`min_manager_version: "`+domain.PlatformFilesMinManagerVersion+`"`)
	edit(h)
	rel, err := release.Load(h.Release.Root)
	require.NoError(t, err)
	h.Release = rel
	h.install()
	h.setHookEnv()
	return h
}

func writeBundleFile(t *testing.T, root, name, content string) {
	t.Helper()
	require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(content), 0o644))
}

// An installation moved from Linux to a Mac stops layering the file made for
// Linux, and the container it defined goes with the orphans (decision 10).
func TestAMacLeavesOutARuntimeFileMadeForLinux(t *testing.T) {
	h := withPlatformFiles(t, func(h *harness) {
		patchManifest(t, h.Release.Root, "      - compose/compose.yaml\n",
			"      - compose/compose.yaml\n      - {file: compose/killswitch.yaml, platforms: [linux]}\n")
		writeBundleFile(t, h.Release.Root, "compose/killswitch.yaml", "services: {}\n")
	})
	h.Deps.Platform = "linux"
	applyBaseline(t, h)
	cfg, _ := lastUp(t, h)
	assert.Equal(t, []string{"compose.yaml", "killswitch.yaml", "compose.embedded.yaml"}, composeFiles(cfg))

	h.Deps.Platform = "darwin"
	_, err := ops.Apply(context.Background(), h.Deps, ops.Options{})
	require.NoError(t, err)
	cfg, up := lastUp(t, h)
	assert.Equal(t, []string{"compose.yaml", "compose.embedded.yaml"}, composeFiles(cfg))
	assert.True(t, up.RemoveOrphans, "the container the Linux file defined was left running")
}

// Two entries name one file for disjoint platforms, the Mac's first, beside one
// for Linux alone whose target already holds a file of the operator's. A Mac
// renders its own entry, with its own mode, leaves the other file alone, and
// neither the drift check nor the attestation counts it (decision 11).
func TestAMacRendersOnlyTheConfigurationMadeForIt(t *testing.T) {
	const resolvTarget, killswitchTarget = "/etc/demo/resolv.conf", "/etc/demo/killswitch.conf"
	h := verifying(withPlatformFiles(t, func(h *harness) {
		patchManifest(t, h.Release.Root, "configuration:\n", "configuration:\n"+
			"  - {template: templates/resolv.darwin.tmpl, target: "+resolvTarget+`, mode: "0600", platforms: [darwin]}`+"\n"+
			"  - {template: templates/resolv.linux.tmpl, target: "+resolvTarget+", platforms: [linux]}\n"+
			"  - {template: templates/killswitch.tmpl, target: "+killswitchTarget+", platforms: [linux]}\n")
		writeBundleFile(t, h.Release.Root, "templates/resolv.darwin.tmpl", "nameserver darwin\n")
		writeBundleFile(t, h.Release.Root, "templates/resolv.linux.tmpl", "nameserver linux\n")
		writeBundleFile(t, h.Release.Root, "templates/killswitch.tmpl", "killswitch on\n")
	}))
	resolv, killswitch := filepath.Join(h.Root, resolvTarget), filepath.Join(h.Root, killswitchTarget)
	h.Deps.Platform = "darwin"
	ctx := context.Background()
	writeOperatorFile(t, killswitch, "the operator's own file\n")
	signingInstallation(t, h)

	res, err := ops.Apply(ctx, h.Deps, ops.Options{})
	require.NoError(t, err)
	assert.Equal(t, "nameserver darwin\n", readFile(t, resolv))
	info, err := os.Stat(resolv)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "the file took another entry's mode")
	assert.Equal(t, "the operator's own file\n", readFile(t, killswitch))
	assert.NotContains(t, res.Summary, "kept at", "a file the release does not render here was claimed")
	assert.NoDirExists(t, filepath.Join(h.Paths.VarDir, "replaced"))

	diff, err := ops.ConfigDiff(ctx, h.Deps)
	require.NoError(t, err)
	assert.Empty(t, diff.Drift, "the drift check compared what a Mac does not render")

	report, err := ops.AttestVerify(ctx, h.Deps, ops.VerifyOptions{AgainstLive: true})
	require.NoError(t, err)
	assert.Empty(t, report.Live, "the attestation digested what a Mac does not render")
}

// A target the installed release renders on Linux alone was never this Mac's,
// so an update that renders it here keeps the file it finds and says where, and
// a rollback to that release names the copy, as for any target it does not
// render (RFC 0048 decisions 1 and 6, which read a release's targets on this
// host).
func TestATargetMadeForLinuxIsNotTheReleasesOnAMac(t *testing.T) {
	h := withPlatformFiles(t, func(h *harness) {
		addTarget(t, h.Release.Root)
		patchManifest(t, h.Release.Root, "    target: "+addedTarget+"\n",
			"    target: "+addedTarget+"\n    platforms: [linux]\n")
	})
	target := filepath.Join(h.Root, addedTarget)
	h.Deps.Platform = "darwin"
	ctx := context.Background()
	applyBaseline(t, h)
	src := madeForDarwin(t, stageRecoverableUpgradeSource(t, h))
	addTarget(t, src)
	writeOperatorFile(t, target, "the operator's own block\n")

	res, err := ops.Update(ctx, h.Deps, ops.UpdateOptions{Ref: src})
	require.NoError(t, err)
	copied := filepath.Join(h.Paths.VarDir, "replaced", res.Record.ID, target)
	assert.Equal(t, proxyRendered, readFile(t, target))
	assert.Equal(t, "the operator's own block\n", readFile(t, copied), "the file was replaced and not kept")

	back, err := ops.Rollback(ctx, h.Deps, ops.RollbackOptions{Options: ops.Options{Force: true}})
	require.NoError(t, err)
	assert.Contains(t, back.Summary, copied, "rollback does not name the copy of a file 1.2.0 does not render here")
}
