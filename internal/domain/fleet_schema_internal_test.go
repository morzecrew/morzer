package domain

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every schema a machine may be asked to write down from has its fields
// recorded, so a bump that forgets to say which of its fields need it fails
// here rather than writing an older row that silently drops them (#551).
func TestEveryFleetSchemaBumpSaysWhichFieldsNeedIt(t *testing.T) {
	for v := 7; v <= FleetSchemaVersion; v++ {
		assert.NotEmpty(t, fleetSchemaFields[v], "schema %d records no fields", v)
	}
	_, beyond := fleetSchemaFields[FleetSchemaVersion+1]
	assert.False(t, beyond, "a schema newer than FleetSchemaVersion is recorded")
}
