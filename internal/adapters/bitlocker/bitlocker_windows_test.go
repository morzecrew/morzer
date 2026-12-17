package bitlocker

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/infra/exec"
)

// Windows PowerShell from System32 answers for the system volume with a
// number, elevated, and with the parent's PSModulePath dropped (spike S4).
func TestBitLockerAnswersForTheSystemVolume(t *testing.T) {
	system, err := windows.GetSystemDirectory()
	require.NoError(t, err)
	t.Setenv("PSModulePath", `C:\Program Files\PowerShell\7\Modules`)

	_, err = On(context.Background(), exec.New(),
		filepath.Join(system, "WindowsPowerShell", "v1.0", "powershell.exe"), []string{filepath.VolumeName(system)})
	require.NoError(t, err)
}
