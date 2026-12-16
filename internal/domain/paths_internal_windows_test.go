package domain

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A root that exists is the machine's whatever it is called, when it is the
// machine's root by identity: a link to the root itself, not only to the
// folder it sits in.
func TestALinkToTheRootIsTheRoot(t *testing.T) {
	root := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.Mkdir(root, 0o750))
	alias := filepath.Join(t.TempDir(), "alias")
	if err := os.Symlink(root, alias); err != nil {
		t.Skipf("this account cannot make a link: %v", err)
	}
	assert.True(t, sameRoot(alias, root))

	other := filepath.Join(t.TempDir(), "morzer")
	require.NoError(t, os.Mkdir(other, 0o750))
	assert.False(t, sameRoot(other, root), "another folder of the same name")
}
