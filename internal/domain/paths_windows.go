package domain

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// runRoot holds RunDir: `run` under the machine's root, on disk. Nothing
// clears it at boot, so rendered secrets rest there between boots, under
// BitLocker and the tree's DACL (RFC 0079 decision 17).
const runRoot = "/run"

// sharedDirMode is the mode of the managed directories a service passes
// through: the shared template, which is the private one until a supervisor
// names the installation's service accounts, and then adds read for them
// (RFC 0079 decision 3).
const sharedDirMode = 0o750

// machineRoot is the root of the production layout, `%ProgramData%\morzer`
// (RFC 0079 decision 1). The shape under it is Linux's, so Root and
// DiscoverProducts read it as any tree.
var machineRoot = filepath.Join(programData(), "morzer")

// sameRoot reports whether two roots name one directory, as Windows reads a
// path: case aside, and by identity, so a short name or a junction for the
// root is the machine's root too. While the machine's root does not exist yet
// the folder it would sit in is compared instead, so a junction for
// %ProgramData% is caught before the root is made.
func sameRoot(a, b string) bool {
	a, b = filepath.Clean(a), filepath.Clean(b)
	if strings.EqualFold(a, b) {
		return true
	}
	if same, known := sameFile(a, b); known {
		return same
	}
	if !strings.EqualFold(filepath.Base(a), filepath.Base(b)) {
		return false
	}
	same, _ := sameFile(filepath.Dir(a), filepath.Dir(b))
	return same
}

// sameFile reports whether a and b are one file, and whether both exist to
// tell.
func sameFile(a, b string) (same, known bool) {
	fa, errA := os.Stat(a)
	fb, errB := os.Stat(b)
	if errA != nil || errB != nil {
		return false, false
	}
	return os.SameFile(fa, fb), true
}

// programData is the ProgramData folder, asked of the shell rather than read
// from the environment a caller hands the process.
func programData() string {
	if dir := knownProgramData(); dir != "" {
		return dir
	}
	if dir := os.Getenv("ProgramData"); filepath.IsAbs(dir) {
		return dir
	}
	return `C:\ProgramData`
}

// folderIDProgramData is FOLDERID_ProgramData. The domain layer takes only the
// standard library, so the shell is called through syscall.
var folderIDProgramData = syscall.GUID{
	Data1: 0x62AB5D82, Data2: 0xFDC1, Data3: 0x4DC3,
	Data4: [8]byte{0xA9, 0xDD, 0x07, 0x0D, 0x1D, 0x49, 0x5D, 0x97},
}

var (
	procSHGetKnownFolderPath = syscall.NewLazyDLL("shell32.dll").NewProc("SHGetKnownFolderPath")
	procCoTaskMemFree        = syscall.NewLazyDLL("ole32.dll").NewProc("CoTaskMemFree")
)

// knownProgramData is SHGetKnownFolderPath's answer for ProgramData, or "".
func knownProgramData() string {
	var path *uint16
	//nolint:gosec // the Win32 call's in and out parameters
	hr, _, _ := procSHGetKnownFolderPath.Call(uintptr(unsafe.Pointer(&folderIDProgramData)), 0, 0,
		uintptr(unsafe.Pointer(&path)))
	if path != nil {
		defer func() { _, _, _ = procCoTaskMemFree.Call(uintptr(unsafe.Pointer(path))) }() //nolint:gosec // freeing what the call allocated
	}
	if hr != 0 || path == nil {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(path, wcslen(path))) //nolint:gosec // the string Windows returned
}

// wcslen is the length of a NUL-terminated UTF-16 string.
func wcslen(p *uint16) int {
	n := 0
	for s := unsafe.Pointer(p); *(*uint16)(s) != 0; s = unsafe.Add(s, 2) { //nolint:gosec // walking a string Windows returned
		n++
	}
	return n
}
