package ops

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// Only a Mac's own sync tick defers the units, and only while a document's
// timer change waits to be written: with none waiting the sync job's plist is
// unchanged, and the tick writes the units as it always has, for a setting or
// after an update (.telltale/specs/0070-a-desired-state-document-sets-how-often-a-machine-syncs-and-reports/logs/rfc-0070-intervals.md, U4 and the audit's finding).
func TestOnlyAMacsTickWithATimerChangeWaitingDefersTheUnits(t *testing.T) {
	pending := domain.Installation{Sync: domain.SyncConfig{UnitsPending: true}}
	tick := withinSyncJob(context.Background())
	for _, tc := range []struct {
		name     string
		platform string
		ctx      context.Context
		inst     domain.Installation
		want     bool
	}{
		{"a Mac's tick with a change waiting", "darwin", tick, pending, true},
		{"a Mac's tick with none", "darwin", tick, domain.Installation{}, false},
		{"a command on a Mac", "darwin", context.Background(), pending, false},
		{"a Linux tick", "linux", tick, pending, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d := &Deps{Platform: tc.platform}
			assert.Equal(t, tc.want, d.unitsDeferred(tc.ctx, tc.inst))
		})
	}
}
