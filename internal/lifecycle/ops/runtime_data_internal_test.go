package ops

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// RFC 0084 decision 9: the fleet row of an installation on a runtime that
// keeps no data reports no off-machine expectation, which the release gives
// its other runtimes.
func TestTheFleetRowAsksAboutTheInstallationsRuntime(t *testing.T) {
	rel := domain.Release{Manifest: domain.Manifest{
		Backup: domain.BackupSpec{OffMachine: domain.OffMachineExpected},
		Runtimes: domain.Runtimes{
			"compose": {Files: []domain.RuntimeFile{{File: "compose.yaml"}}},
			"launchd": {
				Files:  []domain.RuntimeFile{{File: "services.yaml"}},
				Backup: &domain.RuntimeBackup{Data: domain.BackupDataNone},
			},
		},
	}}
	d := &Deps{}
	assert.True(t, d.fleetBackup(context.Background(), domain.Installation{Runtime: "compose"}, rel, nil).Expected)
	assert.False(t, d.fleetBackup(context.Background(), domain.Installation{Runtime: "launchd"}, rel, nil).Expected)
}
