package ops

import (
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
)

// A configuration target lands in the tree it belongs to. On Windows that is
// %ProgramData%\morzer, whose DACL init sets: used as written, the target was
// \etc on the current drive, a folder any user may create first and own
// (#895). On Linux and a Mac the machine's root is "", and the target is the
// path the manifest names.
func TestAConfigurationTargetIsUnderTheMachinesRoot(t *testing.T) {
	got := (&Deps{}).configTarget("/etc/demo/app/10-main.json")
	if runtime.GOOS != "windows" {
		assert.Equal(t, "/etc/demo/app/10-main.json", got)
		return
	}
	root := domain.MachineRoot()
	require.True(t, filepath.IsAbs(root), "the machine's root %q", root)
	assert.Equal(t, filepath.Join(root, "etc", "demo", "app", "10-main.json"), got)
}

// --root's prefix outranks the machine's root, on every OS.
func TestRootsPrefixOutranksTheMachinesRoot(t *testing.T) {
	prefix := t.TempDir()
	assert.Equal(t, filepath.Join(prefix, "etc", "demo", "x.json"),
		(&Deps{TargetPrefix: prefix}).configTarget("/etc/demo/x.json"))
}
