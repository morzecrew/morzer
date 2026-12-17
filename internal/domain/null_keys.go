package domain

import "strings"

// flooredKeys are the manifest keys a manager older than the floor beside each
// refuses as unknown, by path: `*` is any map key, `[]` any list item.
//
// Validate's floor checks read the decoded manifest, where a key written as
// null is absent, so each passes such a key by. An older manager decodes
// strictly and refuses the key whatever it holds, null included, so the
// release would claim a manager that cannot read it (#673).
var flooredKeys = []struct{ path, floor string }{
	{"managed", DesiredStateMinManagerVersion},
	{"published", DesiredStateMinManagerVersion},
	{"published.refresh", FactsRefreshMinManagerVersion},
	{"published.refresh_every", FactsRefreshEveryMinManagerVersion},
	{"requirements.platforms", PlatformsMinManagerVersion},
	{"runtimes.*.platforms", PlatformsMinManagerVersion},
	{"runtimes.*.combinable", CombinableProfilesMinManagerVersion},
	{"runtimes.*.runs_on", RuntimePlatformsMinManagerVersion},
	{"runtimes.*.backup", RuntimeDataMinManagerVersion},
	{"runtimes.*.requirements", RuntimeToolsMinManagerVersion},
	{"operations.restore.restartable", RestartableRestoreMinManagerVersion},
	{"operations.restore.[].restartable", RestartableRestoreMinManagerVersion},
	{"operations.*.platforms", HookPlatformsMinManagerVersion},
	{"operations.*.[].platforms", HookPlatformsMinManagerVersion},
	{"preflight.*.platforms", HookPlatformsMinManagerVersion},
	{"health.checks.[].platforms", HookPlatformsMinManagerVersion},
	{"tasks", TasksMinManagerVersion},
	{"tasks.*.inputs", TaskInputsMinManagerVersion},
	{"preflight", PreflightMinManagerVersion},
	{"boot", BootMinManagerVersion},
	{"backup.off_machine", BackupOffMachineMinManagerVersion},
	{"backup.data", BackupNoDataMinManagerVersion},
}

// flooredSecretKeys are the secret schema's keys an older manager refuses as
// unknown, as flooredKeys are the manifest's; the manifest declares the floor.
var flooredSecretKeys = []struct{ path, floor string }{
	{"secrets.[].owner", SecretOwnerMinManagerVersion},
	{"secrets.[].env", SecretEnvMinManagerVersion},
}

// CheckNullKeys holds each key the manifest writes as null, given by path, to
// the floor it would need if it held a value.
func (m Manifest) CheckNullKeys(nulls [][]string) error {
	return m.checkNullKeys(flooredKeys, "the release", nulls)
}

// CheckSecretSchemaNullKeys holds each key the release's secret schema writes
// as null to the floor it would need if it held a value.
func (m Manifest) CheckSecretSchemaNullKeys(nulls [][]string) error {
	return m.checkNullKeys(flooredSecretKeys, "the secret schema", nulls)
}

func (m Manifest) checkNullKeys(keys []struct{ path, floor string }, writer string, nulls [][]string) error {
	var v validationErrors
	for _, path := range nulls {
		for _, k := range keys {
			if minimum := MustParseVersion(k.floor); matchesKeyPath(k.path, path) &&
				m.Compatibility.MinManagerVersion.LessThan(minimum) {
				v.add("compatibility.min_manager_version",
					"must be at least %s, because %s writes %s, which an older "+
						"manager refuses as an unknown field even when it is null", minimum, writer, strings.Join(path, "."))
			}
		}
	}
	return v.err()
}

func matchesKeyPath(pattern string, path []string) bool {
	want := strings.Split(pattern, ".")
	if len(want) != len(path) {
		return false
	}
	for i, w := range want {
		if w != "*" && w != path[i] {
			return false
		}
	}
	return true
}
