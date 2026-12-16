package domain_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// The machine's layout is under %ProgramData%\morzer (RFC 0079 decision 1),
// and is the system layout although its root is not "".
func TestTheWindowsLayoutIsUnderProgramData(t *testing.T) {
	p := domain.DefaultPaths("acme")
	root := p.Root()
	assert.True(t, filepath.IsAbs(root), root)
	assert.Equal(t, "morzer", filepath.Base(root))
	if dir := os.Getenv("ProgramData"); dir != "" {
		assert.True(t, strings.EqualFold(filepath.Join(dir, "morzer"), root), "root %s, ProgramData %s", root, dir)
	}
	assert.True(t, strings.EqualFold(filepath.Join(root, "etc", "acme"), p.EtcDir), p.EtcDir)
	assert.True(t, p.SystemLayout())
	assert.False(t, domain.PathsUnder(t.TempDir(), "acme").SystemLayout())
}

// Windows reads a path without regard to case, so the machine's root spelled
// in other case, or under a junction to %ProgramData%, is still the machine's.
func TestTheWindowsMachineRootInOtherSpellingsIsTheSystemLayout(t *testing.T) {
	root := domain.MachineRoot()
	assert.True(t, domain.PathsUnder(strings.ToLower(root), "acme").SystemLayout())
	assert.True(t, domain.PathsUnder(strings.ToUpper(root)+`\`, "acme").SystemLayout())

	junction := filepath.Join(t.TempDir(), "pd")
	if err := os.Symlink(filepath.Dir(root), junction); err != nil {
		t.Skipf("this account cannot create a link: %v", err)
	}
	assert.True(t, domain.PathsUnder(filepath.Join(junction, "morzer"), "acme").SystemLayout())
	assert.False(t, domain.PathsUnder(filepath.Join(junction, "other"), "acme").SystemLayout())
}
