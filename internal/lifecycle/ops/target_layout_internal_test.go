package ops

import (
	"testing"
	"time"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/ports"
)

// TestPickBackupBreaksATieByID. Two backups taken in the same second on two
// targets: the newest is the one with the later id, as every listing orders
// them, not whichever target was read first.
func TestPickBackupBreaksATieByID(t *testing.T) {
	at := domain.NewTime(time.Date(2026, 11, 28, 3, 0, 0, 0, time.UTC))
	backup := func(id string) remoteChoice {
		return remoteChoice{Manifest: ports.BackupManifest{
			ID: id, CreatedAt: at, InstallationID: "inst_01A", Product: "demo",
		}}
	}
	got, err := pickBackup([]remoteChoice{backup("20261128T030000Z"), backup("20261128T030000Z-1")}, "")
	if err != nil {
		t.Fatal(err)
	}
	if got.Manifest.ID != "20261128T030000Z-1" {
		t.Errorf("picked %s, the earlier of two backups taken in one second", got.Manifest.ID)
	}
}
