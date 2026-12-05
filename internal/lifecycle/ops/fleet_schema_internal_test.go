package ops

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// `state publish` states the fleet schema only to a manager later than 0.22.0,
// whose parser reads it; 0.22.0 and before refuse a key they do not know, and a
// dev build reports 0.0.0 (#551).
func TestTheFleetSchemaGoesOnlyToAManagerThatReadsIt(t *testing.T) {
	for version, reads := range map[string]bool{
		"0.23.0": true, "0.22.1": true, "0.23.0-rc.1": true, "1.0.0+build.5": true,
		"0.22.0": false, "0.21.0": false, "0.22.0-rc.1": false, "0.0.0": false, "dev": false, "": false,
	} {
		assert.Equal(t, reads, readsFleetSchema(version), "%q", version)
	}
}

// Production leaves Deps.FleetSchema zero, which reads and states the newest.
func TestAManagerReadsAndStatesItsOwnFleetSchema(t *testing.T) {
	assert.Equal(t, domain.FleetSchemaVersion, (&Deps{}).fleetSchema())
	assert.Equal(t, 6, (&Deps{FleetSchema: 6}).fleetSchema())
}
