package preflight

import (
	"path/filepath"
	"unsafe"

	"golang.org/x/sys/windows"
)

const osListElsewhere = "the release's OS list names Linux distributions, and this host is Windows"

// setReuseAddr sets nothing: on Windows SO_REUSEADDR lets a bind take a port
// another socket holds, so the probe would find every port free.
func setReuseAddr(uintptr) error { return nil }

// memoryStatusEx is MEMORYSTATUSEX, which x/sys/windows does not declare.
type memoryStatusEx struct {
	Length, MemoryLoad                        uint32
	TotalPhys, AvailPhys                      uint64
	TotalPageFile, AvailPageFile              uint64
	TotalVirtual, AvailVirtual, AvailExtended uint64
}

var procGlobalMemoryStatusEx = windows.NewLazySystemDLL("kernel32.dll").NewProc("GlobalMemoryStatusEx")

func totalMemory() (int64, error) {
	st := memoryStatusEx{}
	st.Length = uint32(unsafe.Sizeof(st))
	if ok, _, err := procGlobalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st))); ok == 0 { //nolint:gosec // the call's out structure
		return 0, err
	}
	return int64(st.TotalPhys), nil //nolint:gosec // physical memory fits an int64
}

// FilesystemType is the file system of the volume holding path, NTFS or ReFS
// say, or "" when it cannot be read.
func FilesystemType(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	in, err := windows.UTF16PtrFromString(abs)
	if err != nil {
		return ""
	}
	volume := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumePathName(in, &volume[0], uint32(len(volume))); err != nil { //nolint:gosec // MAX_PATH+1
		return ""
	}
	name := make([]uint16, windows.MAX_PATH+1)
	if err := windows.GetVolumeInformation(&volume[0], nil, 0, nil, nil, nil, &name[0], uint32(len(name))); err != nil { //nolint:gosec // MAX_PATH+1
		return ""
	}
	return windows.UTF16ToString(name)
}
