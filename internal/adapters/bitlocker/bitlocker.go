// Package bitlocker reads whether BitLocker protects the volumes a Windows host
// keeps decrypted secrets and the age identity on (RFC 0079 decision 5).
package bitlocker

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/morzecrew/morzer/internal/infra/exec"
)

// script lists every volume's drive letter and ProtectionStatus as JSON:
// Win32_EncryptableVolume's number, never manage-bde's text, which is
// translated (spike S4).
const script = "Get-CimInstance -Namespace root/cimv2/Security/MicrosoftVolumeEncryption " +
	"-ClassName Win32_EncryptableVolume -ErrorAction Stop | " +
	"Select-Object DriveLetter,ProtectionStatus | ConvertTo-Json -Compress"

// On reports whether BitLocker protects every one of volumes, drive letters
// such as C:, read by Windows PowerShell at powershell, its full path. The
// environment is filtered: Windows PowerShell started with PowerShell 7's
// PSModulePath cannot load its own modules (spike S4).
func On(ctx context.Context, runner exec.Runner, powershell string, volumes []string) (bool, error) {
	res, err := runner.Run(ctx, exec.Command{
		Argv:          []string{powershell, "-NoProfile", "-NonInteractive", "-Command", script},
		Env:           exec.FilteredEnv(exec.PassthroughEnv, nil),
		Timeout:       time.Minute,
		CaptureOutput: true,
	})
	if err != nil {
		return false, err
	}
	return protected(res.Stdout, volumes)
}

// volume is one of Win32_EncryptableVolume's instances.
type volume struct {
	DriveLetter      *string
	ProtectionStatus *int
}

// protected reads what script prints, one object or a list of them, and
// reports whether each of volumes is protected: ProtectionStatus 1. A volume
// at 0, which includes one encrypted with no key protector, its key in clear
// on the disk, is not; one BitLocker does not list is not either. Status 2,
// unknown, is no answer.
func protected(out string, volumes []string) (bool, error) {
	out = strings.TrimSpace(out)
	var listed []volume
	if strings.HasPrefix(out, "{") {
		var one volume
		if err := json.Unmarshal([]byte(out), &one); err != nil {
			return false, fmt.Errorf("reading Win32_EncryptableVolume gave %q", out)
		}
		listed = []volume{one}
	} else if err := json.Unmarshal([]byte(out), &listed); err != nil {
		return false, fmt.Errorf("reading Win32_EncryptableVolume gave %q", out)
	}
	for _, want := range volumes {
		status, found := -1, false
		for _, v := range listed {
			if v.DriveLetter != nil && strings.EqualFold(*v.DriveLetter, want) && v.ProtectionStatus != nil {
				status, found = *v.ProtectionStatus, true
				break
			}
		}
		switch {
		case !found, status == 0:
			return false, nil
		case status != 1:
			return false, fmt.Errorf("the state BitLocker reports for %s is unknown (ProtectionStatus %d)", want, status)
		}
	}
	return true, nil
}
