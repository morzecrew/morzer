package exec_test

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/infra/exec"
)

// A Mac job's manager stamps its own lines, and a child it starts must not
// inherit that: a hook that captures `morzer config get` would capture a time
// with the value. Everything else the parent has still reaches it.
func TestAChildDoesNotInheritLineStamping(t *testing.T) {
	t.Setenv(domain.StampLinesEnv, "1")
	t.Setenv("MORZER_PROBE_KEPT", "yes")

	env := exec.BaseEnv(map[string]string{"PROBE_OVERRIDE": "1"})
	for _, kv := range env {
		if strings.HasPrefix(kv, domain.StampLinesEnv+"=") {
			t.Errorf("a child inherits %s", kv)
		}
	}
	assert.Contains(t, env, "MORZER_PROBE_KEPT=yes")
	assert.Contains(t, env, "PROBE_OVERRIDE=1")
}

// Windows PowerShell finds its own modules beside it, whatever path the
// caller's shell had (spike S4), and never searches with none at all, which
// costs 20 seconds a start on a host with many modules.
func TestWindowsPowerShellFindsOnlyItsOwnModules(t *testing.T) {
	t.Setenv("PSModulePath", "/pwsh/Modules")
	powershell := filepath.Join("system32", "WindowsPowerShell", "v1.0", "powershell.exe")
	var paths []string
	for _, kv := range exec.WindowsPowerShellEnv(powershell) {
		if k, v, _ := strings.Cut(kv, "="); strings.EqualFold(k, "PSModulePath") {
			paths = append(paths, v)
		}
	}
	assert.Equal(t, []string{filepath.Join("system32", "WindowsPowerShell", "v1.0", "Modules")}, paths)
}
