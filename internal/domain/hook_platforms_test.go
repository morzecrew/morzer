package domain

import (
	"maps"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A hook runs on no Windows host yet, so a release that runs there narrows its
// hooks off it (RFC 0079 decision 6).

// manifestWithHooks is a release for platforms declaring one of each entry run
// under the hook ABI, each narrowed to only, at the manager that reads it.
func manifestWithHooks(platforms []Platform, only []Platform) Manifest {
	m := manifestForPlatforms(platforms, nil)
	m.Compatibility.MinManagerVersion = MustParseVersion(HookPlatformsMinManagerVersion)
	m.Operations = map[string]OperationSteps{
		OpMigrate: {{Kind: OperationKindHook, Command: []string{"hooks/migrate"}, Platforms: only}},
	}
	m.Preflight = map[string]PreflightCheck{
		"disk": {Description: "the disk is fast", Command: []string{"checks/disk"}, Platforms: only},
	}
	m.Health.Checks = []HealthCheck{{Name: "ready", Type: HealthCommand, Command: []string{"hooks/ready"}, Platforms: only}}
	return m
}

func TestAHookThatWouldRunOnWindowsIsRefused(t *testing.T) {
	everywhere := manifestWithHooks([]Platform{PlatformLinux, PlatformWindows}, nil)
	err := everywhere.Validate()
	require.ErrorIs(t, err, ErrValidation)
	for _, field := range []string{"operations.migrate", "preflight.disk", "health.checks[0]"} {
		assert.Contains(t, err.Error(), field+": runs on windows, which requirements.platforms lists and "+
			"where no hook runs yet; its platforms narrow it to the others")
	}

	listed := manifestWithHooks([]Platform{PlatformLinux, PlatformWindows}, []Platform{PlatformLinux, PlatformWindows})
	err = listed.Validate()
	require.ErrorIs(t, err, ErrValidation)
	for _, field := range []string{"operations.migrate", "preflight.disk", "health.checks[0]"} {
		assert.Contains(t, err.Error(), field+".platforms: lists windows, where no hook runs yet")
	}

	narrowed := manifestWithHooks([]Platform{PlatformLinux, PlatformWindows}, []Platform{PlatformLinux})
	require.NoError(t, narrowed.Validate())
}

// A data operation's hook runs nowhere a runtime keeps no data: one no
// runtime the release runs on Windows keeps data for is not refused, and the
// other hooks still are. A runtime not narrowed off Windows counts, since this
// package cannot say its adapter does not run there (RFC 0079 row 81).
func TestADataHookTheWindowsRuntimeSkipsIsNotRefused(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux, PlatformWindows}, nil)
	m.Operations[OpBackup] = OperationSteps{{Kind: OperationKindHook, Command: []string{"hooks/backup"}}}
	m.Operations[OpRestore] = OperationSteps{{Kind: OperationKindHook, Command: []string{"hooks/restore"}}}
	m.Operations[OpSmokeTest] = OperationSteps{{Kind: OperationKindHook, Command: []string{"hooks/smoke-test"}}}
	m.Runtimes["scm"] = RuntimeDecl{
		Files:  []RuntimeFile{{File: "services.yaml"}},
		Backup: &RuntimeBackup{Data: BackupDataNone},
	}
	legacy := m.Runtimes[LegacyRuntimeName]
	assert.Contains(t, m.Validate().Error(), "operations.migrate: runs on windows",
		"a runtime that may run on windows and keeps data runs it")
	legacy.RunsOn = []Platform{PlatformLinux}
	m.Runtimes[LegacyRuntimeName] = legacy
	err := m.Validate()
	require.ErrorIs(t, err, ErrValidation)
	for _, field := range []string{"operations.migrate", "operations.backup", "operations.restore"} {
		assert.NotContains(t, err.Error(), field+": runs on windows", "scm runs no data operation here")
	}
	for _, field := range []string{"operations.smoke_test", "preflight.disk", "health.checks[0]"} {
		assert.Contains(t, err.Error(), field+": runs on windows")
	}

	keeps := m
	keeps.Runtimes = maps.Clone(m.Runtimes)
	keeps.Runtimes["scm"] = RuntimeDecl{Files: []RuntimeFile{{File: "services.yaml"}}}
	assert.Contains(t, keeps.Validate().Error(), "operations.migrate: runs on windows", "a runtime that keeps data runs it")

	none := m
	none.Runtimes = maps.Clone(m.Runtimes)
	delete(none.Runtimes, "scm")
	assert.Contains(t, none.Validate().Error(), "operations.migrate: runs on windows", "no runtime runs there to skip it")
}

// What does not run under the hook ABI runs on Windows unnarrowed.
func TestOnlyHooksAreRefusedOnWindows(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux, PlatformWindows}, []Platform{PlatformLinux})
	m.Health.Checks = append(m.Health.Checks, HealthCheck{Name: "web", Type: HealthTCP, Address: "127.0.0.1:80"})
	m.Operations[OpMigrate] = append(m.Operations[OpMigrate],
		OperationSpec{Kind: OperationKindRuntimeService, Service: "app"})
	require.NoError(t, m.Validate())
}

func TestHookPlatformsAreValidatedAndNeedTheirFloor(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux}, []Platform{PlatformDarwin})
	err := m.Validate()
	require.ErrorIs(t, err, ErrValidation)
	assert.Contains(t, err.Error(), "preflight.disk.platforms: lists darwin, which requirements.platforms does not")

	m = manifestWithHooks([]Platform{PlatformLinux}, []Platform{})
	assert.ErrorContains(t, m.Validate(), "operations.migrate.platforms: must list at least one platform")

	// Each kind alone needs the floor.
	for kind, narrow := range map[string]func(*Manifest){
		"operation": func(m *Manifest) { m.Operations[OpMigrate][0].Platforms = []Platform{PlatformLinux} },
		"preflight": func(m *Manifest) {
			c := m.Preflight["disk"]
			c.Platforms = []Platform{PlatformLinux}
			m.Preflight["disk"] = c
		},
		"health": func(m *Manifest) { m.Health.Checks[0].Platforms = []Platform{PlatformLinux} },
	} {
		m = manifestWithHooks([]Platform{PlatformLinux, PlatformDarwin}, nil)
		m.Compatibility.MinManagerVersion = MustParseVersion(PlatformsMinManagerVersion)
		narrow(&m)
		assert.ErrorContains(t, m.Validate(), "compatibility.min_manager_version: must be at least "+
			HookPlatformsMinManagerVersion+", because an operation, a health check or a preflight check names its platforms", kind)
	}

	m = manifestWithHooks([]Platform{PlatformLinux, PlatformDarwin}, nil)
	m.Compatibility.MinManagerVersion = MustParseVersion(PlatformsMinManagerVersion)
	require.NoError(t, m.Validate(), "a release that narrows nothing needs no floor")
}

// A hook narrowed off a host is not there for it: not an operation's step, a
// preflight check or a health check.
func TestAHookNarrowedOffAHostDoesNotRunThere(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux, PlatformDarwin}, []Platform{PlatformLinux})
	m.Operations[OpBackup] = OperationSteps{{Kind: OperationKindHook, Command: []string{"hooks/backup"}}}
	m.Health.Checks = append(m.Health.Checks, HealthCheck{Name: "web", Type: HealthTCP, Address: "127.0.0.1:80"})

	assert.Len(t, m.OperationSteps(LegacyRuntimeName, OpMigrate, "linux"), 1)
	assert.Empty(t, m.OperationSteps(LegacyRuntimeName, OpMigrate, "darwin"))
	_, declared := m.Operation(LegacyRuntimeName, OpMigrate, "darwin")
	assert.False(t, declared)
	_, declared = m.Operation(LegacyRuntimeName, OpBackup, "darwin")
	assert.True(t, declared, "a step that names no platforms runs wherever the release does")

	assert.Equal(t, []string{"disk"}, m.PreflightOn("linux"))
	assert.Empty(t, m.PreflightOn("darwin"))

	checks, err := m.ResolveHealthChecks(nil, nil, "darwin")
	require.NoError(t, err)
	require.Len(t, checks, 1)
	assert.Equal(t, "web", checks[0].Name)
	assert.Len(t, m.HealthChecksOn("linux"), 2)
}

// platforms written as null is still a key an older manager refuses, so it
// needs the floor as a list does, for each kind (#673's rule).
func TestNullHookPlatformsNeedTheirFloor(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux}, nil)
	m.Compatibility.MinManagerVersion = MustParseVersion("0.26.0")
	for _, path := range [][]string{
		{"operations", "migrate", "platforms"},
		{"operations", "migrate", "[]", "platforms"},
		{"preflight", "disk", "platforms"},
		{"health", "checks", "[]", "platforms"},
	} {
		err := m.CheckNullKeys([][]string{path})
		require.Error(t, err, path)
		assert.Contains(t, err.Error(), "must be at least "+HookPlatformsMinManagerVersion, path)
	}
}

// A health check's URL error names the check by its place in the manifest,
// whatever a platform left out before it.
func TestAHealthChecksErrorNamesItsOwnIndex(t *testing.T) {
	m := manifestWithHooks([]Platform{PlatformLinux, PlatformDarwin}, nil)
	m.Compatibility.MinManagerVersion = MustParseVersion(HookPlatformsMinManagerVersion)
	m.Health.Checks = []HealthCheck{
		{Name: "linux-only", Type: HealthHTTP, URL: "http://127.0.0.1/", Platforms: []Platform{PlatformLinux}},
		{Name: "templated", Type: HealthHTTP, URL: "http://127.0.0.1:{{ .Params.missing }}/"},
	}
	_, err := m.ResolveHealthChecks(Parameters{}, nil, "darwin")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "health.checks[1].url")
}
