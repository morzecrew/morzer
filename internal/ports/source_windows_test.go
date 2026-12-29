package ports_test

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/ports"
)

// The slash before a drive letter is the URL's, not the path's: kept, it made
// file:///C:/demo the path \C:\demo, which names nothing.
func TestWindowsFileReferenceNamesADrive(t *testing.T) {
	for raw, want := range map[string]string{
		"file:///C:/demo/1.2.0":          "C:/demo/1.2.0",
		"file://localhost/c:/demo/1.2.0": "c:/demo/1.2.0",
		`file:///C:\demo\1.2.0`:          `C:\demo\1.2.0`,
		// The drive's root, not the directory this process is in there.
		"file:///D:": "D:/",
		// No drive, and a name that only starts like one.
		"file:///demo/1.2.0": "/demo/1.2.0",
		"file:///C:demo":     "/C:demo",
	} {
		ref, err := ports.ParseRef(raw)
		require.NoError(t, err, raw)
		assert.Equal(t, want, ref.Location, raw)
	}
}
