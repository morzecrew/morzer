package ops

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// The re-apply after a restore runs the release's migrations before it starts
// the services, so it gets their time on top of its own, never a share of it.
func TestTheReapplyAfterARestoreGrantsTheMigrationsTheirTime(t *testing.T) {
	rel := domain.Release{Manifest: domain.Manifest{Operations: map[string]domain.OperationSteps{
		domain.OpMigrate: {
			{Kind: domain.OperationKindHook, Command: []string{"hooks/migrate"}, Timeout: domain.Duration(20 * time.Minute)},
			{Kind: domain.OperationKindHook, Command: []string{"hooks/seed"}, Timeout: domain.Duration(5 * time.Minute)},
		},
	}}}
	step := stepReapply(&Deps{}, domain.Installation{}, rel)
	assert.Equal(t, 30*time.Minute+20*time.Minute+5*time.Minute, step.Timeout)
	assert.Equal(t, 30*time.Minute, stepReapply(&Deps{}, domain.Installation{}, domain.Release{}).Timeout)
}
