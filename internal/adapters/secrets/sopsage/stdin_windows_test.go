package sopsage

import (
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Windows has no /dev/stdin: the state is encrypted by sops encrypt reading
// standard input, which needs a file name to pick its rules by.
func TestWindowsEncryptsThroughStandardInput(t *testing.T) {
	argv := encryptArgv(`C:\Program Files\morzer\sops.exe`, "--age", "age1x")

	assert.Equal(t, []string{`C:\Program Files\morzer\sops.exe`, "encrypt"}, argv[:2])
	assert.Contains(t, argv, "--filename-override")
	assert.False(t, slices.Contains(argv, "/dev/stdin"), "%v", argv)
}
