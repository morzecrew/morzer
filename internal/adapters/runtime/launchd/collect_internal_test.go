package launchd

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"oras.land/oras-go/v2"
	"oras.land/oras-go/v2/content/oci"

	"github.com/morzecrew/morzer/internal/adapters/nativehost"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload"
	"github.com/morzecrew/morzer/internal/adapters/nativepayload/payloadtest"
	"github.com/morzecrew/morzer/internal/domain"
)

// Collection removes each payload no kept manifest names and each program
// copy no installed service runs, keeping what the installed services run.
func TestCollectPayloadsKeepsWhatRuns(t *testing.T) {
	h := newHost(t)
	h.up(t)
	running, err := filepath.Glob(filepath.Join(nativehost.ProgramsDir(h.paths), "sha256-*"))
	require.NoError(t, err)
	require.Len(t, running, 2)
	orphan, err := nativepayload.CopyProgram(nativehost.ProgramsDir(h.paths), filepath.Join(h.cfg.WorkingDir, "services.yaml"))
	require.NoError(t, err)

	h.r.platform = darwinArm
	layout := t.TempDir()
	ref := payloadtest.Layout(t, layout, "registry.example/xray", darwinArm, map[string]string{"xray": "x"})
	src, err := oci.NewFromFS(ctx, os.DirFS(layout))
	require.NoError(t, err)
	store := nativepayload.New(nativehost.ImagesDir(h.paths))
	_, err = store.Pull(ctx, oras.ReadOnlyTarget(src), "xray", ref, darwinArm)
	require.NoError(t, err)
	names := func(m domain.Manifest) []domain.Release { return []domain.Release{{Manifest: m}} }

	require.NoError(t, h.r.CollectPayloads(ctx, names(domain.Manifest{
		Images: map[string]domain.ImageSpec{"xray": {Ref: ref}},
	})))
	_, found, err := store.Lookup("xray", ref, darwinArm)
	require.NoError(t, err)
	assert.True(t, found, "a payload a kept release names stays")
	for _, dir := range running {
		assert.DirExists(t, dir, "a copy an installed service runs stays")
	}
	assert.NoDirExists(t, orphan.Root, "a copy nothing runs goes, made again by the Up that needs it")

	require.NoError(t, h.r.CollectPayloads(ctx, names(domain.Manifest{})))
	_, found, err = store.Lookup("xray", ref, darwinArm)
	require.NoError(t, err)
	assert.False(t, found, "a payload no kept release names goes")
}

// A record naming no program cannot say which copy it runs, so nothing goes
// until the next Up writes the record again, as the refusal's hint says.
func TestCollectPayloadsWaitsForARecordNamingNoProgram(t *testing.T) {
	h := newHost(t)
	h.up(t)
	m := h.r.manager(h.cfg)
	r := m.read("app")
	r.Program = ""
	require.NoError(t, m.write("app", r))
	orphan, err := nativepayload.CopyProgram(nativehost.ProgramsDir(h.paths), filepath.Join(h.cfg.WorkingDir, "services.yaml"))
	require.NoError(t, err)

	err = h.r.CollectPayloads(context.Background(), nil)
	require.ErrorContains(t, err, `launchd service "app" is not as the last apply wrote it`)
	assert.DirExists(t, orphan.Root)

	h.up(t)
	assert.NotEmpty(t, m.read("app").Program, "the next Up writes the record again")
	require.NoError(t, h.r.CollectPayloads(context.Background(), nil))
	assert.NoDirExists(t, orphan.Root)
}

// A job launchd holds from a definition other than the one written, which a
// restart whose bootout failed leaves, may still run what the record no
// longer names, so nothing goes until an Up loads it; a stopped one, which
// launchd does not hold, withholds nothing.
func TestCollectPayloadsWaitsForALoadedJobToBeReloaded(t *testing.T) {
	h := newHost(t)
	h.up(t)
	m := h.r.manager(h.cfg)
	r := m.read("app")
	r.Loaded = "sha256:the-definition-before"
	require.NoError(t, m.write("app", r))
	orphan, err := nativepayload.CopyProgram(nativehost.ProgramsDir(h.paths), filepath.Join(h.cfg.WorkingDir, "services.yaml"))
	require.NoError(t, err)

	err = h.r.CollectPayloads(context.Background(), nil)
	require.ErrorContains(t, err, `launchd service "app" runs a definition other than the one written`)
	assert.DirExists(t, orphan.Root)

	require.NoError(t, h.r.Stop(ctx, h.cfg, []string{"app"}, 0))
	require.NoError(t, h.r.CollectPayloads(context.Background(), nil))
	assert.NoDirExists(t, orphan.Root)
}

// An installed plist that is not the one recorded, which an apply stopped
// between the two writes leaves, may name a copy the record does not, and a
// record gone or unreadable names nothing: either withholds the collection.
func TestCollectPayloadsWaitsForAPlistAndRecordThatAgree(t *testing.T) {
	for name, spoil := range map[string]func(t *testing.T, m *manager){
		"a plist written after its record": func(t *testing.T, m *manager) {
			path := m.ownPlist("app")
			data, err := os.ReadFile(path)
			require.NoError(t, err)
			require.NoError(t, os.WriteFile(path, append(data, "<!-- newer -->\n"...), 0o644))
		},
		"a record gone": func(t *testing.T, m *manager) {
			require.NoError(t, os.Remove(m.recordPath("app")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHost(t)
			h.up(t)
			spoil(t, h.r.manager(h.cfg))
			orphan, err := nativepayload.CopyProgram(nativehost.ProgramsDir(h.paths), filepath.Join(h.cfg.WorkingDir, "services.yaml"))
			require.NoError(t, err)
			err = h.r.CollectPayloads(context.Background(), nil)
			require.ErrorContains(t, err, `launchd service "app" is not as the last apply wrote it`)
			assert.DirExists(t, orphan.Root)
		})
	}
}
