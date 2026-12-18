package ops

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// A morzer.exe in a folder its user can write is refused before a task is
// written to run it as SYSTEM: whoever could replace it would run as SYSTEM at
// the next tick (RFC 0079 §6).
func TestWindowsRefusesTasksThatWouldRunAReplaceableManager(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "morzer.exe")
	require.NoError(t, os.WriteFile(exe, []byte("MZ"), 0o600))
	d := &Deps{Platform: "windows", Paths: domain.DefaultPaths("demo"), ManagerPath: exe}

	err := d.checkManagerBinary()
	require.ErrorIs(t, err, domain.ErrPreflight)
	assert.Contains(t, err.Error(), "the units would run "+exe+" as SYSTEM")
	assert.Contains(t, domain.AsError(err).Hint, "only SYSTEM and Administrators can replace it")
	assert.NotContains(t, domain.AsError(err).Hint, "sudo")
}
