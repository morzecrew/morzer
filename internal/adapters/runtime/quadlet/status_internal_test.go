package quadlet

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/infra/exec"
	"github.com/morzecrew/morzer/internal/ports"
)

// podmanHost answers Status's three reads: the units' state, the container
// listing, and the inspection of the containers asked for.
type podmanHost struct {
	active     map[string]string // unit -> ActiveState; absent is inactive, failed
	containers map[string]string // name -> State.Status
}

func (h *podmanHost) Run(_ context.Context, cmd exec.Command) (exec.Result, error) {
	argv := cmd.Argv
	switch {
	case slices.Contains(argv, "show"):
		var out strings.Builder
		for _, unit := range argv {
			if !strings.HasSuffix(unit, ".service") {
				continue
			}
			if state, ok := h.active[unit]; ok {
				out.WriteString("ActiveState=" + state + "\nSubState=running\nResult=success\nExecMainStatus=0\n\n")
			} else {
				out.WriteString("ActiveState=failed\nSubState=failed\nResult=exit-code\nExecMainStatus=1\n\n")
			}
		}
		return exec.Result{Stdout: out.String()}, nil
	case slices.Contains(argv, "ps"):
		var names []string
		for name := range h.containers {
			names = append(names, name)
		}
		slices.Sort(names)
		return exec.Result{Stdout: strings.Join(names, "\n") + "\n"}, nil
	case slices.Contains(argv, "inspect"):
		var all []map[string]any
		for _, name := range argv {
			if status, ok := h.containers[name]; ok {
				all = append(all, map[string]any{
					"Name": name, "ImageName": "docker.io/library/busybox:1.36",
					"State": map[string]any{"Status": status, "ExitCode": 0},
				})
			}
		}
		data, _ := json.Marshal(all)
		return exec.Result{Stdout: string(data)}, nil
	}
	return exec.Result{}, nil
}

func (h *podmanHost) Look(name string) (string, error) { return name, nil }

// A one-off run is no service, but one still running may hold a volume a
// restore would write, so it is reported under its service, as Compose's are;
// one that ended is not, and neither is the copy of a unit a run left behind,
// or a run of another product (#704).
func TestStatusReportsAOneOffRunStillRunning(t *testing.T) {
	runtimeDir := t.TempDir()
	cfg := bundleOf(t, "demo", map[string]string{
		"demo-web.container": web,
		"demo-job.container": web + "[Service]\nType=oneshot\n",
	})
	b, err := checkBundle(cfg)
	require.NoError(t, err)
	host := &podmanHost{
		active: map[string]string{"demo-web.service": "active"},
		containers: map[string]string{
			"systemd-demo-web":       "running",
			"demo-job-run-0a1b2c3d":  "running",
			"demo-job-run-ffff0000":  "exited",
			"other-job-run-12345678": "running",
		},
	}
	r := &Runtime{runner: host, podman: "podman", systemctl: "systemctl", runtimeDir: runtimeDir}
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, install(dir, b, cfg.Env, installOptions{parameters: true, containers: true}))
	// The copy a run of web wrote, left behind by a morzer that was killed:
	// its unit failed and its container is gone.
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-web-run-1a2b3c4d.container"), []byte(web), 0o600))

	states, err := r.Status(context.Background(), cfg)
	require.NoError(t, err)

	got := map[string]ports.ServiceState{}
	for _, s := range states {
		got[s.Container] = s
		assert.NotEqual(t, "web-run-1a2b3c4d", s.Name, "a run's leftover copy is no service")
	}
	require.Len(t, states, 2, "%+v", states)
	assert.Equal(t, ports.StateRunning, got["systemd-demo-web"].State)
	run := got["demo-job-run-0a1b2c3d"]
	assert.Equal(t, "job", run.Name, "a run is reported under its service")
	assert.Equal(t, ports.StateRunning, run.State)
	assert.True(t, run.OccupiesVolume())
	assert.True(t, run.OneOff, "the backup engine cannot stop a run, and must know it is one")
	assert.False(t, got["systemd-demo-web"].OneOff)
}

// A product of one-shots alone has no service Up starts, and its run is still
// found (#704).
func TestStatusReportsARunOfAProductOfOneShotsAlone(t *testing.T) {
	cfg := bundleOf(t, "demo", map[string]string{"demo-job.container": web + "[Service]\nType=oneshot\n"})
	b, err := checkBundle(cfg)
	require.NoError(t, err)
	host := &podmanHost{containers: map[string]string{"demo-job-run-0a1b2c3d": "running"}}
	r := &Runtime{runner: host, podman: "podman", systemctl: "systemctl", runtimeDir: t.TempDir()}
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, install(dir, b, cfg.Env, installOptions{parameters: true, containers: true}))

	states, err := r.Status(context.Background(), cfg)
	require.NoError(t, err)

	require.Len(t, states, 1, "%+v", states)
	assert.Equal(t, "job", states[0].Name)
	assert.True(t, states[0].OneOff)
}

// A service's own container may be named like a run of another unit: it is that
// service, listed once, and no run (#704).
func TestStatusTakesNoServiceContainerForARun(t *testing.T) {
	cfg := bundleOf(t, "demo", map[string]string{
		"demo-web.container": web + "ContainerName=demo-job-run-deadbeef\n",
		"demo-job.container": web + "[Service]\nType=oneshot\n",
	})
	b, err := checkBundle(cfg)
	require.NoError(t, err)
	host := &podmanHost{
		active:     map[string]string{"demo-web.service": "active"},
		containers: map[string]string{"demo-job-run-deadbeef": "running"},
	}
	r := &Runtime{runner: host, podman: "podman", systemctl: "systemctl", runtimeDir: t.TempDir()}
	dir, err := r.unitDir("demo")
	require.NoError(t, err)
	require.NoError(t, install(dir, b, cfg.Env, installOptions{parameters: true, containers: true}))

	states, err := r.Status(context.Background(), cfg)
	require.NoError(t, err)

	require.Len(t, states, 1, "%+v", states)
	assert.Equal(t, "web", states[0].Name)
	assert.False(t, states[0].OneOff)
}

// A file named as a run's copy of another unit is one a run could replace, and
// one Status would take for that copy (#704).
func TestAFileNamedAsARunOfAnotherIsRefused(t *testing.T) {
	_, err := checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container":              web,
		"demo-web-run-0a1b2c3d.container": web,
	}))
	assert.ErrorContains(t, err, "demo-web-run-0a1b2c3d.container is named as a one-off run of the service web")

	_, err = checkBundle(bundleOf(t, "demo", map[string]string{
		"demo-web.container":       web,
		"demo-web-run-a.container": web,
	}))
	assert.NoError(t, err, "only RunOneShot's own shape is refused")
}
