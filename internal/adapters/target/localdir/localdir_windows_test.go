package localdir

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// fileURL is a folder on a drive as an operator writes it: file:///C:/backups.
func fileURL(t *testing.T, dir string) ports.TargetRef {
	t.Helper()
	require.NotEmpty(t, filepath.VolumeName(dir), "the folder has no drive, so this proves nothing")
	ref, err := ports.TargetURL("file:///" + filepath.ToSlash(dir))
	require.NoError(t, err)
	return ref
}

// A target on a drive takes a backup into that folder and gives it back.
func TestWindowsTargetOnADrive(t *testing.T) {
	const id = "20260101T000000Z"
	ctx := context.Background()
	offsite := filepath.Join(t.TempDir(), "offsite")
	ref := fileURL(t, offsite)

	remote, err := New().Push(ctx, ref, writeBackup(t, id), id)
	require.NoError(t, err)
	assert.FileExists(t, filepath.Join(offsite, id, "database.sql.age"))

	manifests, err := New().List(ctx, ref)
	require.NoError(t, err)
	require.Len(t, manifests, 1)
	require.NoError(t, New().Fetch(ctx, remote, filepath.Join(t.TempDir(), "back")))
}

// The backup's own folder is refused as its target on a drive too.
func TestWindowsTargetInsideTheBackupItWouldHoldIsRefused(t *testing.T) {
	const id = "20260101T000000Z"
	local := writeBackup(t, id)

	_, err := New().Push(context.Background(), fileURL(t, filepath.Join(local, "offsite")), local, id)
	require.Error(t, err)
	assert.Contains(t, domain.AsError(err).Hint, "disk failing")
	assert.NoDirExists(t, filepath.Join(local, "offsite"))
}
