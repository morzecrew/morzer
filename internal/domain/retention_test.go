package domain

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Installation state is a file an operator can edit, and a negative count
// reaches the attestation prune as a slice bound (RFC 0049).
func TestAnInstallationRefusesANegativeAttestationCount(t *testing.T) {
	inst := Installation{SchemaVersion: InstallationSchemaVersion, ID: "inst_01", Product: "demo"}
	require.NoError(t, inst.Validate())
	inst.Policy.RetainAttestations = -1
	err := inst.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy.retain_attestations")
}

// The remote bound is read by the same prune, as a count of statements to keep
// on each target (RFC 0082 decision 6).
func TestAnInstallationRefusesANegativeRemoteAttestationCount(t *testing.T) {
	inst := Installation{SchemaVersion: InstallationSchemaVersion, ID: "inst_01", Product: "demo"}
	inst.Policy.RetainAttestationsRemote = -1
	err := inst.Validate()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "policy.retain_attestations_remote")
}

// Only a backup taken at or after a stop with a known time holds the product as
// the stop left it; every other case leaves the backup's age to judge.
func TestABackupHoldsTheStopOnlyFromTheStopOn(t *testing.T) {
	stop := NewTime(time.Date(2026, 11, 1, 18, 52, 51, 0, time.UTC))
	stopped := Installation{Stopped: &Stop{At: stop}}

	assert.True(t, stopped.BackupSinceStop(NewTime(stop.Add(time.Hour))), "after")
	assert.True(t, stopped.BackupSinceStop(stop), "at")
	assert.False(t, stopped.BackupSinceStop(NewTime(stop.Add(-time.Second))), "before")
	assert.False(t, Installation{}.BackupSinceStop(stop), "nobody stopped it")
	assert.False(t, Installation{Stopped: &Stop{}}.BackupSinceStop(stop), "a stop with no time")
}
