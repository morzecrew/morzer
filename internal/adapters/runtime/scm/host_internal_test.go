package scm

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// A service's SID is the one `sc showsid` printed for the same name on
// Windows 11 (p6#10), whatever the case it is given in.
func TestAServicesSIDIsDerivedFromItsName(t *testing.T) {
	const want = "S-1-5-80-3292389701-2561378477-2146641465-1454337973-3516939551"
	assert.Equal(t, want, serviceSID("Morzer.spike.probe"))
	assert.Equal(t, want, serviceSID("MORZER.SPIKE.PROBE"))
}
