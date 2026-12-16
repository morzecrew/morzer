//go:build windows

package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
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
	// The run step is PowerShell 7, as an operator's prompt may be. A child
	// powershell.exe that keeps its PSModulePath cannot load 5.1's modules.
	inherited, err := run("powershell.exe", "-NoProfile", "-NonInteractive", "-Command",
		`$null = ConvertTo-SecureString 'x' -AsPlainText -Force; Get-Command Get-CimInstance | Out-Null; 'loaded'`)
	info("S4.4", "Windows PowerShell 5.1 started from PowerShell 7, PSModulePath kept: %v %s", errOrNil(err), firstLine(inherited))
	cleared, err := powershell(`$null = ConvertTo-SecureString 'x' -AsPlainText -Force; 'loaded'`)
	info("S4.4", "the same, PSModulePath removed: %v %s", errOrNil(err), firstLine(cleared))
	// The same query as manage-bde would answer, for comparison only.
	text, err := run("manage-bde.exe", "-status", "C:")
	info("S4", "manage-bde -status C: (localised text, not read by the design): %v %s", err, strings.Join(strings.Fields(text), " "))
	s4Protected()
	unmeasured("S4.3", "Windows Home: the hosted runner is %s; whether Home exposes Win32_EncryptableVolume, and what it returns, needs a Home machine", edition)
}

// s4Protected makes a small virtual disk, turns BitLocker on for it with a
// password protector, which a data volume needs no TPM for, and reads its
// ProtectionStatus as it goes.
func s4Protected() {
	vhd := `C:\morzer-spike-bitlocker.vhdx`
	script := filepath.Join(os.TempDir(), "morzer-spike-diskpart.txt")
	writeFile(script, "create vdisk file="+vhd+" maximum=512 type=expandable\nselect vdisk file="+vhd+
		"\nattach vdisk\ncreate partition primary\nformat fs=ntfs quick label=spike\nassign letter=W\n")
	out, err := run("diskpart.exe", "/s", script)
	if err != nil {
		unmeasured("S4.2", "a protected volume: diskpart could not make one: %v %s", err, strings.Join(strings.Fields(out), " "))
		return
	}
	out, err = powershell(`Enable-BitLocker -MountPoint 'W:' -RecoveryPasswordProtector -UsedSpaceOnly -ErrorAction Stop | Out-Null; 'enabled'`)
	if err != nil {
		unmeasured("S4.2", "a protected volume: Enable-BitLocker refused on this runner: %v %s", err, strings.Join(strings.Fields(out), " "))
		return
	}
	var seen []string
	last := ""
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		raw, err := powershell(`(Get-CimInstance -Namespace root/cimv2/Security/MicrosoftVolumeEncryption -ClassName Win32_EncryptableVolume -Filter "DriveLetter='W:'" -ErrorAction Stop).ProtectionStatus | ConvertTo-Json`)
		v := strings.TrimSpace(raw) + errOrNil(err)
		if v != last {
			seen = append(seen, v)
			last = v
		}
		if v == "1" {
			break
		}
		time.Sleep(2 * time.Second)
	}
	info("S4.2", "W: ProtectionStatus as BitLocker came on, in order: %v", seen)
	check(last == "1", "S4.2", "a BitLocker-protected volume reads as the number 1: %s", last)
}
