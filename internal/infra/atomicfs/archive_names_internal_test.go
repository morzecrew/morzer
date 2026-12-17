package atomicfs

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Each name NTFS cannot hold as an archive writes it is refused on Windows,
// naming it (RFC 0079 decision 23); names it can hold pass.
func TestWindowsNamesAreRefusedByWhatNTFSCannotHold(t *testing.T) {
	for rel, want := range map[string]string{
		"bin/app.exe":      "",
		"etc/con-fig.yaml": "",
		"lib/COM10":        "",
		"data/a:b":         `"a:b" holds ':'`,
		"data/file:stream": `holds ':'`,
		`dir\file`:         `holds '\\'`,
		"what?":            `holds '?'`,
		"tab\there":        `holds '\t'`,
		"CON":              `"CON" is a device name`,
		"logs/nul.txt":     `"nul.txt" is a device name`,
		"x/Com1.log":       "is a device name",
		"x/LPT¹":           "is a device name",
		"x/aux .txt":       "is a device name",
		"trailing.":        "ends in a dot or a space",
		"dir /file":        "ends in a dot or a space",
	} {
		got := windowsNameRefusal(rel)
		if want == "" {
			assert.Empty(t, got, rel)
		} else {
			assert.Contains(t, got, want, rel)
		}
	}
}

// Two paths that differ only in case are one path on Windows, and so are the
// folders they imply; the same path twice is not a collision.
func TestWindowsRefusesPathsThatCollideUnderCaseFolding(t *testing.T) {
	r := &tarRules{windows: true}
	require.NoError(t, r.windowsName("bin/app"))
	require.NoError(t, r.windowsName("bin/app"), "a name repeated is the same entry")
	require.NoError(t, r.windowsName("bin/tool"))

	err := r.windowsName("BIN/other")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"bin" and "BIN"`)

	err = r.windowsName("bin/App")
	require.Error(t, err)
	assert.Contains(t, err.Error(), `"bin/app" and "bin/App"`)
}
