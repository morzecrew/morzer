package release_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/morzecrew/morzer/internal/release"
)

// nullManifest is a valid release with extra written into its Compose runtime
// and at the top level, declaring floor.
func nullManifest(runtimeExtra, topExtra, floor string) string {
	return `api_version: selfhost/v1alpha1
kind: application-release
metadata: {name: demo, version: 1.0.0}
runtimes: {compose: {options: {project: demo}, files: [compose/compose.yaml]` + runtimeExtra + `}}
images:
  app: registry.example/demo/app@sha256:` + strings.Repeat("a", 64) + `
` + topExtra + `
compatibility:
  min_manager_version: "` + floor + `"
`
}

// A key written as null decodes as absent, and a manager older than the key
// refuses it as unknown all the same, so it needs the key's floor (#673).
func TestAKeyWrittenAsNullNeedsItsFloor(t *testing.T) {
	task := "tasks: {facts: {service: app, command: [facts]}}\n"
	for name, tc := range map[string]struct{ runtime, top, floor, key, at string }{
		"a runtime's backup":      {runtime: ", backup: null", floor: "0.24.0", key: "runtimes.compose.backup", at: "0.25.0"},
		"a runtime's runs_on":     {runtime: ", runs_on: null", floor: "0.24.0", key: "runtimes.compose.runs_on", at: "0.25.0"},
		"a runtime's platforms":   {runtime: ", platforms: null", floor: "0.17.0", key: "runtimes.compose.platforms", at: "0.18.0"},
		"a runtime's combinable":  {runtime: ", combinable: null", floor: "0.14.0", key: "runtimes.compose.combinable", at: "0.15.0"},
		"requirements.platforms":  {top: "requirements: {platforms: null}", floor: "0.17.0", key: "requirements.platforms", at: "0.18.0"},
		"restore's restartable":   {top: "operations: {restore: {kind: hook, command: [hooks/restore], restartable: null}}", floor: "0.13.0", key: "operations.restore.restartable", at: "0.14.0"},
		"tasks":                   {top: "tasks: null", floor: "0.7.0", key: "tasks", at: "0.8.0"},
		"a task's inputs":         {top: "tasks: {facts: {service: app, command: [facts], inputs: null}}", floor: "0.10.0", key: "tasks.facts.inputs", at: "0.11.0"},
		"preflight":               {top: "preflight: null", floor: "0.11.0", key: "preflight", at: "0.12.0"},
		"boot":                    {top: "boot: null", floor: "0.22.0", key: "boot", at: "0.23.0"},
		"backup.off_machine":      {top: "backup: {off_machine: null}", floor: "0.19.0", key: "backup.off_machine", at: "0.20.0"},
		"backup.data":             {top: "backup: {data: null}", floor: "0.19.0", key: "backup.data", at: "0.20.0"},
		"managed":                 {top: "managed: null", floor: "0.15.0", key: "managed", at: "0.16.0"},
		"published":               {top: "published: null", floor: "0.15.0", key: "published", at: "0.16.0"},
		"published.refresh_every": {top: task + "published: {task: facts, refresh_every: null}", floor: "0.23.0", key: "published.refresh_every", at: "0.24.0"},
		"published.refresh":       {top: task + "published: {task: facts, refresh: null}", floor: "0.16.0", key: "published.refresh", at: "0.17.0"},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := release.ParseManifest([]byte(nullManifest(tc.runtime, tc.top, tc.floor)), "manifest.yaml")
			if err == nil || !strings.Contains(err.Error(), "compatibility.min_manager_version") ||
				!strings.Contains(err.Error(), tc.key) {
				t.Fatalf("below the floor: want a refusal naming %s, got %v", tc.key, err)
			}
			if _, err := release.ParseManifest([]byte(nullManifest(tc.runtime, tc.top, tc.at)), "manifest.yaml"); err != nil {
				t.Fatalf("at the floor: refused: %v", err)
			}
		})
	}
}

// The secret schema is decoded as strictly, so a key written as null there
// needs its floor too: a secret's owner and its env (#673).
func TestASecretSchemaKeyWrittenAsNullNeedsItsFloor(t *testing.T) {
	withNull := func(key, floor string) string {
		return bundle(t, func(d string) {
			edit(t, filepath.Join(d, "secrets.schema.yaml"), func(s string) string {
				return strings.Replace(s, "    services: [app]\n", "    "+key+": null\n    services: [app]\n", 1)
			})
			edit(t, filepath.Join(d, "manifest.yaml"), func(s string) string {
				return strings.Replace(s, "  min_manager_version: \"0.0.0\"\n",
					"  min_manager_version: \""+floor+"\"\n", 1)
			})
		})
	}
	for _, tc := range []struct{ key, below, at string }{
		{"owner", "0.5.0", "0.6.0"},
		{"env", "0.19.0", "0.20.0"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			rel, err := release.Load(withNull(tc.key, tc.below))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if _, err := release.LoadSecretSchema(rel); err == nil ||
				!strings.Contains(err.Error(), "compatibility.min_manager_version") ||
				!strings.Contains(err.Error(), "secrets.[]."+tc.key) {
				t.Fatalf("below the floor: want a refusal naming secrets.[].%s, got %v", tc.key, err)
			}
			rel, err = release.Load(withNull(tc.key, tc.at))
			if err != nil {
				t.Fatalf("Load: %v", err)
			}
			if _, err := release.LoadSecretSchema(rel); err != nil {
				t.Fatalf("at the floor: refused: %v", err)
			}
		})
	}
}
