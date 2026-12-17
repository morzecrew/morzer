package atomicfs

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/klauspost/compress/zstd"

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

// windowsTarZst writes entries, each a file holding its own name, as a tar.zst
// with Windows' name rules on for the test.
func windowsTarZst(t *testing.T, names ...string) string {
	t.Helper()
	old := windowsNames
	windowsNames = true
	t.Cleanup(func() { windowsNames = old })

	var raw bytes.Buffer
	tw := tar.NewWriter(&raw)
	for _, name := range names {
		require.NoError(t, tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0o644, Size: int64(len(name))}))
		_, err := tw.Write([]byte(name))
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	var zst bytes.Buffer
	zw, err := zstd.NewWriter(&zst)
	require.NoError(t, err)
	_, err = zw.Write(raw.Bytes())
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	src := filepath.Join(t.TempDir(), "bundle.tar.zst")
	require.NoError(t, os.WriteFile(src, zst.Bytes(), 0o600))
	return src
}

// Through the extractor: a name holding '\' is refused before it is cleaned
// into a path, and a case variant of the manifest the size negotiation
// already wrote collides with it.
func TestWindowsExtractionRefusesWhatOnlyTheRawNameShows(t *testing.T) {
	negotiated := DefaultExtractLimits()
	negotiated.FirstEntry = "manifest.yaml"
	negotiated.Budget = func([]byte) (int64, error) { return 1 << 20, nil }

	for _, tc := range []struct {
		name    string
		entries []string
		limits  ExtractLimits
		want    string
	}{
		{"a backslash in a name", []string{`dir\file`}, DefaultExtractLimits(), `"dir\\file" cannot be unpacked on Windows: it holds '\'`},
		{"slash-separated paths", []string{"dir/file", "dir/other"}, DefaultExtractLimits(), ""},
		{"the negotiated manifest's case variant", []string{"manifest.yaml", "MANIFEST.YAML"}, negotiated, "differ only in case"},
		{"the manifest without negotiation", []string{"manifest.yaml", "MANIFEST.YAML"}, DefaultExtractLimits(), "differ only in case"},
		{"the negotiated manifest alone", []string{"manifest.yaml", "bin/app"}, negotiated, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ExtractTarZst(windowsTarZst(t, tc.entries...), t.TempDir(), tc.limits)
			if tc.want == "" {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.want)
			}
		})
	}
}
