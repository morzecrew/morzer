package exec_test

import (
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

// Windows PowerShell keeps where its module analysis cache is; Compose does
// not see it, so no file interpolates it.
func TestOnlyWindowsPowerShellKeepsItsModuleCache(t *testing.T) {
	t.Setenv("PSModuleAnalysisCachePath", `C:\cache`)

	assert.Contains(t, exec.FilteredEnv(exec.PowerShellEnv, nil), `PSModuleAnalysisCachePath=C:\cache`)
	for _, kv := range exec.FilteredEnv(exec.PassthroughEnv, nil) {
		assert.NotContains(t, kv, "PSModuleAnalysisCachePath")
	}
	assert.Len(t, exec.PassthroughEnv, len(exec.PowerShellEnv)-1, "PowerShellEnv grew PassthroughEnv in place")
}
