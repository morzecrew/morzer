package ops

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/morzecrew/morzer/internal/domain"
)

// The remedy names each volume the gate asks about, RunDir's and the age
// identity's, and a data volume, which a TPM protector cannot be, gets a
// recovery password and auto-unlock (RFC 0079 decision 5).
func TestBitLockersRemedyNamesEachVolumeTheGateAsksAbout(t *testing.T) {
	t.Setenv("SystemDrive", "C:")
	both := (&Deps{Platform: "windows", Paths: domain.Paths{RunDir: `D:\morzer\run\demo`, EtcDir: `C:\morzer\etc\demo`}}).encryption()
	assert.Contains(t, both.remedy, "for D:, `Enable-BitLocker -MountPoint D: -RecoveryPasswordProtector`")
	assert.Contains(t, both.remedy, "`Enable-BitLockerAutoUnlock -MountPoint D:`")
	assert.Contains(t, both.remedy, "and for C:, `Enable-BitLocker -MountPoint C: -TpmProtector`")
	assert.NotContains(t, both.remedy, "-MountPoint D: -TpmProtector")

	one := (&Deps{Platform: "windows", Paths: domain.Paths{RunDir: `D:\run`, EtcDir: `d:\etc`}}).encryption()
	assert.Equal(t, "with any install media out of the drives, in an elevated PowerShell run "+
		"`Enable-BitLocker -MountPoint D: -RecoveryPasswordProtector`, keeping the recovery password it prints "+
		"somewhere other than this machine, then `Enable-BitLockerAutoUnlock -MountPoint D:`, which needs the "+
		"system volume protected first", one.remedy)
	assert.Equal(t, "run `Get-BitLockerVolume` in an elevated PowerShell to see what it reports", one.status)
}
