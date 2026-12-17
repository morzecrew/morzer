package bitlocker

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// What Win32_EncryptableVolume prints, read as decision 5 reads it: only
// ProtectionStatus 1 protects, and every volume asked about must be.
func TestProtectionStatusIsRead(t *testing.T) {
	two := `[{"DriveLetter":"C:","ProtectionStatus":1},{"DriveLetter":"D:","ProtectionStatus":0},{"DriveLetter":null,"ProtectionStatus":0}]`
	for _, c := range []struct {
		name, out string
		volumes   []string
		want      bool
	}{
		{"one protected", `{"DriveLetter":"C:","ProtectionStatus":1}`, []string{"C:"}, true},
		{"a stock machine, encrypted with no protector", `{"DriveLetter":"C:","ProtectionStatus":0}`, []string{"C:"}, false},
		{"the protected one of two", two, []string{"c:"}, true},
		{"one of two volumes unprotected", two, []string{"C:", "D:"}, false},
		{"a volume BitLocker does not list", two, []string{"E:"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := protected(c.out, c.volumes)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	_, err := protected(`{"DriveLetter":"C:","ProtectionStatus":2}`, []string{"C:"})
	require.ErrorContains(t, err, "the state BitLocker reports for C: is unknown")
	_, err = protected("Get-CimInstance : Access denied", []string{"C:"})
	require.ErrorContains(t, err, "reading Win32_EncryptableVolume gave")
	_, err = protected("", []string{"C:"})
	require.Error(t, err)
}
