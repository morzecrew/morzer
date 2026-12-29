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
	for _, tc := range []struct{ name, raw, want string }{
		{"a drive", "file:///C:/demo/1.2.0", "C:/demo/1.2.0"},
		{"localhost and a small letter", "file://localhost/c:/demo/1.2.0", "c:/demo/1.2.0"},
		{"backslashes", `file:///C:\demo\1.2.0`, `C:\demo\1.2.0`},
		{"the drive's root, not the directory this process is in there", "file:///D:", "D:/"},
		{"no drive", "file:///demo/1.2.0", "/demo/1.2.0"},
		{"a name that only starts like a drive", "file:///C:demo", "/C:demo"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ref, err := ports.ParseRef(tc.raw)
			require.NoError(t, err)
			assert.Equal(t, tc.want, ref.Location)
		})
	}
}
