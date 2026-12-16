package cli

import "testing"

// The bare --restore names no backup; any other value is the id as given,
// spaces and all, as restore --backup takes it.
func TestReturnBackupIDTakesTheIdAsGiven(t *testing.T) {
	for flag, want := range map[string]string{" ": "", "": "", "20260803T120100Z": "20260803T120100Z", " x ": " x "} {
		if got := returnBackupID(flag); got != want {
			t.Errorf("returnBackupID(%q) = %q, want %q", flag, got, want)
		}
	}
}
