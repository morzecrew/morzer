package cli

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ui"
)

// An archive written on Windows records no executable bit, which matters to a
// release that runs anywhere else: one that lists no platform runs on Linux.
func TestAnArchiveWithNoExecutableBitIsWarnedAboutOffWindows(t *testing.T) {
	for _, tc := range []struct {
		name  string
		on    []domain.Platform
		warns bool
	}{
		{"no platform listed", nil, true},
		{"Windows and a Mac", []domain.Platform{domain.PlatformWindows, domain.PlatformDarwin}, true},
		{"Windows alone", []domain.Platform{domain.PlatformWindows}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var said bytes.Buffer
			app := &App{Stream: ui.Streams{Out: &bytes.Buffer{}, Err: &said}}
			warnNoExecutableBit(app, domain.Release{Manifest: domain.Manifest{
				Requirements: domain.Requirements{Platforms: tc.on},
			}})
			if tc.warns {
				assert.Contains(t, said.String(), "warning: Windows keeps no executable bit")
			} else {
				assert.Empty(t, said.String())
			}
		})
	}
}
