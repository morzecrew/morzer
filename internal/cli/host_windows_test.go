package cli

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// A command that would open %ProgramData%\morzer is refused until the tree is
// protected (RFC 0079 decision 2); one that never opens it, or a tree under
// --root, is not (row 31).
func TestWindowsRefusesTheUnprotectedTree(t *testing.T) {
	system := domain.DefaultPaths("acme")
	for _, command := range []string{
		"morzer status", "morzer init", "morzer list", "morzer secret set", "morzer console",
		"morzer release prune", "morzer release trust add", "morzer release list", "morzer release fetch",
	} {
		t.Run(command, func(t *testing.T) { assert.Error(t, refuseUnprotectedTree(command, system)) })
	}
	for _, command := range []string{
		"morzer", "morzer version", "morzer help", "morzer release verify", "morzer release sign",
		"morzer completion powershell",
	} {
		t.Run(command, func(t *testing.T) { assert.NoError(t, refuseUnprotectedTree(command, system)) })
	}
	assert.NoError(t, refuseUnprotectedTree("morzer status", domain.PathsUnder(t.TempDir(), "acme")))
	assert.Error(t, refuseUnprotectedTree("morzer versions", system), "a prefix is not a command")
}
