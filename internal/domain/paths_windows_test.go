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
	root := filepath.Join(os.Getenv("ProgramData"), "morzer")
	assert.True(t, strings.EqualFold(root, p.Root()), "root %s, want %s", p.Root(), root)
	assert.True(t, strings.EqualFold(filepath.Join(root, "etc", "acme"), p.EtcDir), p.EtcDir)
	assert.True(t, p.SystemLayout())
	assert.False(t, domain.PathsUnder(t.TempDir(), "acme").SystemLayout())
}
