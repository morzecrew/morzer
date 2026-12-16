//go:build windows

package main

import (
	"encoding/json"
	"strings"
)

// s4 reads BitLocker as decision 5 does: Win32_EncryptableVolume's numeric
// ProtectionStatus, through Windows PowerShell, never manage-bde's text.
func s4() {
	edition, _ := powershell(`(Get-CimInstance Win32_OperatingSystem).Caption`)
	info("S4", "edition: %s", edition)
	feature, err := powershell(`(Get-WindowsFeature BitLocker -ErrorAction Stop).InstallState`)
	info("S4", "BitLocker feature (Server only): %s %s", feature, errOrNil(err))
	raw, err := powershell(`Get-CimInstance -Namespace root/cimv2/Security/MicrosoftVolumeEncryption -ClassName Win32_EncryptableVolume -ErrorAction Stop | Select-Object DriveLetter,ProtectionStatus | ConvertTo-Json -Compress`)
	if err != nil {
		unmeasured("S4.1", "Win32_EncryptableVolume cannot be read on this host, so ProtectionStatus has no number to read: %v %s", err, firstLine(raw))
	} else {
		info("S4", "Win32_EncryptableVolume: %s", raw)
		type vol struct {
			DriveLetter      string
			ProtectionStatus json.RawMessage
		}
		var vols []vol
		t := strings.TrimSpace(raw)
		if strings.HasPrefix(t, "{") {
			var one vol
			err = json.Unmarshal([]byte(t), &one)
			vols = []vol{one}
		} else {
			err = json.Unmarshal([]byte(t), &vols)
		}
		for _, v := range vols {
			var n int
			numeric := json.Unmarshal(v.ProtectionStatus, &n) == nil
			check(err == nil && numeric, "S4.1", "%s ProtectionStatus reads as the number %s (0 off, 1 on, 2 unknown)", v.DriveLetter, v.ProtectionStatus)
		}
	}
	// The same query as manage-bde would answer, for comparison only.
	text, err := run("manage-bde.exe", "-status", "C:")
	info("S4", "manage-bde -status C: (localised text, not read by the design): %v %s", err, strings.Join(strings.Fields(text), " "))
	unmeasured("S4.2", "a BitLocker-protected volume: a hosted runner cannot enable BitLocker without installing the feature and rebooting")
	unmeasured("S4.3", "Windows Home: the hosted runner is %s; whether Home exposes Win32_EncryptableVolume, and what it returns, needs a Home machine", edition)
}
