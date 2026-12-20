package ops

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
	"github.com/morzecrew/morzer/test/fakes"
)

// A runtime that can neither inspect nor capture a volume, as launchd, runs
// only a release that keeps no data: the capability decides, as at verify
// (RFC 0074 row 5; .telltale/specs/0074-a-native-service-runtime-launchd-on-macos-and-scm-on-windows/logs/rfc-0074.md, U6).
func TestDataIsRefusedToARuntimeThatCannotKeepIt(t *testing.T) {
	rel := domain.Release{Manifest: domain.Manifest{Metadata: domain.Metadata{
		Name: "demo", Version: domain.MustParseVersion("1.2.0"),
	}}}
	bare := struct{ ports.Runtime }{fakes.NewRuntime()}

	err := refuseDataItCannotKeep(bare, rel)
	require.ErrorIs(t, err, domain.ErrValidation)
	assert.Contains(t, err.Error(), "keeps no data a backup can capture, and release 1.2.0 does not declare backup.data: none")

	require.NoError(t, refuseDataItCannotKeep(fakes.NewRuntime(), rel), "a runtime with volumes keeps data")
	inspects := struct {
		ports.Runtime
		ports.VolumeInspector
	}{bare, fakes.NewRuntime()}
	require.NoError(t, refuseDataItCannotKeep(inspects, rel), "either capability will do")
	captures := struct {
		ports.Runtime
		ports.VolumeCapturer
	}{bare, fakes.NewRuntime()}
	require.NoError(t, refuseDataItCannotKeep(captures, rel), "either capability will do")

	rel.Manifest.Backup.Data = domain.BackupDataNone
	require.NoError(t, refuseDataItCannotKeep(bare, rel))
}
