package systemd

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// `Units` copies ports.UnitParams into this package's own UnitParams field by
// field, and a field added to one and not the other is dropped in silence: the
// rendering reads its zero value, which for `SkipBackupTimer` is a machine that
// keeps a backup timer it declared it did not want, and for `BackupSchedule` is
// somebody's maintenance window replaced by the default.
//
// Nothing about a hand-written conversion fails when a field is missing from
// it. What a test can see without knowing what each field means is that the two
// structs still describe the same thing, which is where the omission starts.
func TestTheTwoUnitParamsCarryTheSameFields(t *testing.T) {
	fields := func(v any) map[string]reflect.Type {
		rt := reflect.TypeOf(v)
		out := make(map[string]reflect.Type, rt.NumField())
		for i := range rt.NumField() {
			f := rt.Field(i)
			out[f.Name] = f.Type
		}
		return out
	}

	port := fields(ports.UnitParams{})
	adapter := fields(UnitParams{})

	for name, typ := range port {
		got, ok := adapter[name]
		if !ok {
			t.Errorf("ports.UnitParams.%s has no counterpart here, so `Units` "+
				"cannot be passing it on", name)
			continue
		}
		if got != typ {
			t.Errorf("%s is %s in the port and %s here", name, typ, got)
		}
	}
	for name := range adapter {
		if _, ok := port[name]; !ok {
			t.Errorf("UnitParams.%s exists only in this package, so nothing "+
				"upstream can set it", name)
		}
	}
}

// And that the copy actually happens: every field set to a non-zero value has
// to reach the rendered units.
//
// The field-set test above catches a field added to one struct and not the
// other. It cannot catch the likelier slip -- both structs updated, the line in
// `Units` forgotten -- so this drives the conversion with everything set and
// asserts on what comes out.
func TestUnitsCarriesEveryFieldIntoTheRendering(t *testing.T) {
	s := New(nil, WithUnitDir(t.TempDir()))

	units, err := s.Units(ports.UnitParams{
		Product:        "demo",
		ManagerPath:    "/opt/morzer/bin/morzer",
		ConfigPath:     "/etc/demo/config.yaml",
		Description:    "a description nothing else would produce",
		BackupSchedule: "Mon *-*-* 04:00:00",
		UpdateSchedule: "Tue *-*-* 05:00:00",
		UpdateTimer:    true,
		FleetSchedule:  "Wed *-*-* 06:00:00",
		FleetTimer:     true,
		SyncTimer:      true,
		SyncInterval:   7 * time.Minute,
		BootSteps: []ports.BootStep{{
			Name: "carried", Stage: domain.BootBeforeServices, Dir: "/opt/demo/releases/9.9.9",
			Command: []string{"hooks/carried"}, Timeout: 7 * time.Second, EnvFile: "/var/lib/demo/boot/carried.env",
		}},
		BootStopMarker: "/var/lib/demo/boot/a-marker-nothing-else-names",
		// Not set here: it is the one field whose effect is a unit's
		// *absence*, which the case below asserts instead.
	})
	if err != nil {
		t.Fatal(err)
	}

	all := ""
	names := map[string]bool{}
	for _, u := range units {
		all += string(u.Contents)
		names[u.Name] = true
	}

	for _, want := range []string{
		"/opt/morzer/bin/morzer",
		"/etc/demo/config.yaml",
		"a description nothing else would produce",
		"Mon *-*-* 04:00:00",
		"Tue *-*-* 05:00:00",
		"Wed *-*-* 06:00:00",
		"OnUnitActiveSec=420",
		"ExecStart=/opt/demo/releases/9.9.9/hooks/carried\n",
		"ConditionPathExists=!/var/lib/demo/boot/a-marker-nothing-else-names\n",
	} {
		if !strings.Contains(all, want) {
			t.Errorf("%q reached no unit, so `Units` dropped it on the way in", want)
		}
	}
	for _, want := range []string{
		"demo.service", "demo-backup.timer", "demo-update.timer", "demo-fleet.timer", "demo-sync.timer",
		"demo.boot-carried.service",
	} {
		if !names[want] {
			t.Errorf("%s was not rendered", want)
		}
	}

	skipped, err := s.Units(ports.UnitParams{Product: "demo", SkipBackupTimer: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, u := range skipped {
		if u.Name == "demo-backup.timer" || u.Name == "demo-backup.service" {
			t.Errorf("SkipBackupTimer did not reach the rendering: %s was built", u.Name)
		}
	}

	// The other absence: a line rather than a unit.
	unjittered, err := s.Units(ports.UnitParams{
		Product: "demo", UpdateTimer: true, SkipUpdateJitter: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Found first, or a rendering that dropped the timer would pass as one
	// that dropped only the line.
	var timer *ports.Unit
	for i := range unjittered {
		if unjittered[i].Name == "demo-update.timer" {
			timer = &unjittered[i]
		}
	}
	if timer == nil {
		t.Fatal("SkipUpdateJitter took the update timer away rather than its delay line")
	}
	if strings.Contains(string(timer.Contents), "RandomizedDelaySec") {
		t.Errorf("SkipUpdateJitter did not reach the rendering:\n%s", timer.Contents)
	}

	// And the delay itself, which an operator sets as `update.randomized_delay`.
	for _, tc := range []struct {
		jitter time.Duration
		want   string
	}{
		{10 * time.Minute, "RandomizedDelaySec=600\n"},
		{0, "RandomizedDelaySec=1800\n"},
	} {
		units, err := s.Units(ports.UnitParams{Product: "demo", UpdateTimer: true, UpdateJitter: tc.jitter})
		if err != nil {
			t.Fatal(err)
		}
		var found bool
		for _, u := range units {
			if u.Name == "demo-update.timer" {
				found = true
				if !strings.Contains(string(u.Contents), tc.want) {
					t.Errorf("UpdateJitter %s did not render %q:\n%s", tc.jitter, tc.want, u.Contents)
				}
			}
		}
		if !found {
			t.Fatalf("UpdateJitter %s took the update timer away", tc.jitter)
		}
	}
}

// The binaries the units run are read from every one of the product's units
// that is installed, not only its service: an installation whose service unit
// is gone still has timers running the manager, and units another copy left
// behind run that copy. self-update warns about each.
func TestUnitsManagerPathsReadsEveryInstalledUnit(t *testing.T) {
	dir := t.TempDir()
	s := New(nil, WithUnitDir(dir))
	ctx := context.Background()

	paths, err := s.UnitsManagerPaths(ctx, "demo")
	require.NoError(t, err)
	assert.Empty(t, paths, "a product with no units runs no binary")

	require.NoError(t, os.WriteFile(filepath.Join(dir, BackupServiceUnitName("demo")),
		[]byte("[Service]\nExecStart=/opt/morzer/bin/morzer backup --unattended\n"), 0o600))
	paths, err = s.UnitsManagerPaths(ctx, "demo")
	require.NoError(t, err)
	assert.Equal(t, []string{"/opt/morzer/bin/morzer"}, paths)

	// A unit left by another copy of the manager is named too, once.
	for _, name := range []string{UpdateServiceUnitName("demo"), DoctorServiceUnitName("demo")} {
		require.NoError(t, os.WriteFile(filepath.Join(dir, name),
			[]byte("[Service]\nExecStart=/usr/local/bin/morzer update --unattended\n"), 0o600))
	}
	paths, err = s.UnitsManagerPaths(ctx, "demo")
	require.NoError(t, err)
	assert.Equal(t, []string{"/opt/morzer/bin/morzer", "/usr/local/bin/morzer"}, paths)

	// Every command a unit runs, a reload's included, and those a drop-in
	// sets, which systemd runs in place of the unit's own.
	require.NoError(t, os.WriteFile(filepath.Join(dir, ServiceUnitName("demo")),
		[]byte("[Service]\nExecStart=/usr/local/bin/morzer apply --startup\nExecReload=/srv/reload/morzer apply\n"), 0o600))
	dropIns := filepath.Join(dir, ServiceUnitName("demo")+".d")
	require.NoError(t, os.MkdirAll(dropIns, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(dropIns, "override.conf"),
		[]byte("[Service]\nExecStart=\nExecStart=-/srv/override/morzer apply --startup\n"), 0o600))
	paths, err = s.UnitsManagerPaths(ctx, "demo")
	require.NoError(t, err)
	assert.Subset(t, paths, []string{"/srv/reload/morzer", "/srv/override/morzer"})
}

// The metrics pair exists only with a directory, and its service carries the
// directory in its command, so a run whose state does not load still knows where
// to write (RFC 0047 decision 15). A directory a command line cannot carry as
// one argument is refused before it reaches a unit.
func TestTheMetricsUnitCarriesItsDirectory(t *testing.T) {
	base := UnitParams{Product: "demo", ManagerPath: "/usr/local/bin/morzer"}
	units, err := BuildUnits(base)
	require.NoError(t, err)
	for _, u := range units {
		assert.NotContains(t, u.Name, "metrics", "a pair was written with no directory")
	}

	base.MetricsDir = "/var/lib/prometheus/node-exporter"
	units, err = BuildUnits(base)
	require.NoError(t, err)
	var service string
	for _, u := range units {
		if u.Name == MetricsServiceUnitName("demo") {
			service = string(u.Contents)
		}
	}
	assert.Contains(t, service, "ExecStart=/usr/local/bin/morzer metrics --textfile /var/lib/prometheus/node-exporter --plain")

	base.MetricsDir = "/var/lib/node exporter"
	_, err = BuildUnits(base)
	assert.Error(t, err, "a directory with a space was written into ExecStart")
}

// The backup timer's run is told by the control group systemd puts a service's
// processes in, named for the unit; an operator's shell is in a session scope.
// The v2 user line is what `systemd-run --user --unit=demo-backup.service`
// printed for /proc/self/cgroup.
func TestRunsAsBackupUnitReadsTheUnitsControlGroup(t *testing.T) {
	s := New(nil)
	for _, tc := range []struct {
		name, cgroup string
		want         bool
	}{
		{"v2 system unit", "0::/system.slice/demo-backup.service\n", true},
		{"v2 user unit", "0::/user.slice/user-1000.slice/user@1000.service/app.slice/demo-backup.service\n", true},
		{"v1, one line per hierarchy", "12:pids:/system.slice/demo-backup.service\n1:name=systemd:/system.slice/demo-backup.service\n", true},
		{"an operator's shell", "0::/user.slice/user-1000.slice/session-37.scope\n", false},
		{"the product's update unit", "0::/system.slice/demo-update.service\n", false},
		{"another product ending in the name", "0::/system.slice/x-demo-backup.service\n", false},
		{"a container's root", "0::/\n", false},
		// systemd puts the run in the unit's own group; a group below it
		// is a delegation this unit never asks for, so not placed.
		{"a group below the unit's", "0::/system.slice/demo-backup.service/payload\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "cgroup")
			require.NoError(t, os.WriteFile(path, []byte(tc.cgroup), 0o600))
			setCgroupFile(t, path)
			assert.Equal(t, tc.want, s.RunsAsBackupUnit("demo"))
		})
	}

	setCgroupFile(t, filepath.Join(t.TempDir(), "absent"))
	assert.False(t, s.RunsAsBackupUnit("demo"), "a file it cannot read placed the run in the unit")
}

// The file production reads, unset: `go test` runs in no product's backup unit.
func TestRunsAsBackupUnitReadsThisProcessesControlGroups(t *testing.T) {
	assert.Equal(t, "/proc/self/cgroup", cgroupFile)
	assert.False(t, New(nil).RunsAsBackupUnit("demo"))
}

func setCgroupFile(t *testing.T, path string) {
	t.Helper()
	saved := cgroupFile
	cgroupFile = path
	t.Cleanup(func() { cgroupFile = saved })
}
