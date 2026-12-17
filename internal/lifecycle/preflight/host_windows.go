package preflight

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
)

// osListElsewhere is unused on Windows: hostAnswer answers system.os first.
const osListElsewhere = ""

// hostAnswer is system.os on Windows: the edition, version and build the
// registry records, since the release's OS list names Linux distributions, and
// a warning below Windows 10 1809, build 17763, the oldest whose replacing
// rename goes over a read-only file (RFC 0079 decisions 18 and 40).
func hostAnswer() (events.CheckResult, bool) {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows NT\CurrentVersion`, registry.QUERY_VALUE)
	if err != nil {
		return Warn("", "cannot read the Windows version from the registry: %v", err), true
	}
	defer func() { _ = k.Close() }()
	product, _, _ := k.GetStringValue("ProductName")
	display, _, _ := k.GetStringValue("DisplayVersion")
	build, _, _ := k.GetStringValue("CurrentBuildNumber")
	return windowsAnswer(product, display, build), true
}

// windowsAnswer is system.os for what the registry says.
func windowsAnswer(product, display, text string) events.CheckResult {
	build, err := strconv.Atoi(text)
	if err != nil {
		return Warn("", "cannot read the Windows build from the registry: %q", text)
	}
	name := windowsName(product, display, build)
	if build < minWindowsBuild {
		return Warn("upgrade to Windows 10 1809 or Windows Server 2019, or later",
			"%s is older than Windows 10 1809 (build %d), the oldest morzer runs on", name, minWindowsBuild)
	}
	return OK("%s", name)
}

// minWindowsBuild is Windows 10 1809's and Windows Server 2019's build.
const minWindowsBuild = 17763

// windowsName is how the registry's edition reads to a person. ProductName
// still says Windows 10 on Windows 11, whose first build is 22000.
func windowsName(product, display string, build int) string {
	if rest, ok := strings.CutPrefix(product, "Windows 10"); ok && build >= 22000 {
		product = "Windows 11" + rest
	}
	if display != "" {
		product += " " + display
	}
	return fmt.Sprintf("%s (build %d)", product, build)
}

// soExclusiveAddrUse is SO_EXCLUSIVEADDRUSE, ~SO_REUSEADDR, which x/sys/windows
// does not declare.
const soExclusiveAddrUse = ^windows.SO_REUSEADDR

// setProbeOption sets SO_EXCLUSIVEADDRUSE, so the probe's bind fails on a port
// any socket holds, one bound to every address or sharing it included.
func setProbeOption(fd uintptr) error {
	return windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, soExclusiveAddrUse, 1)
}

// The bind errors the port check tells apart: Winsock's own, which Go
// passes on rather than mapping to syscall's.
var (
	errAddrInUse  error = windows.WSAEADDRINUSE
	errAddrAbsent error = windows.WSAEADDRNOTAVAIL
)

// listening reports whether something accepts TCP connections on r's port.
// On Windows a bind to one address succeeds beside a listener on every
// address, and an IPv4 bind beside one on both stacks (measured on Windows
// 11), so the bind alone misses both; whatever answers a connection holds the
// port. A requirement on every address is dialled on loopback.
//
// ponytail: UDP has no such answer, so a UDP port held on every address passes
// a probe for one address; GetExtendedUdpTable would see it.
func listening(ctx context.Context, r domain.PortRequirement) bool {
	addrs := []netip.Addr{r.Address}
	switch {
	case !r.Address.IsValid():
		addrs = []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1}), netip.IPv6Loopback()}
	case r.Address.IsUnspecified() && r.Address.Is4():
		addrs = []netip.Addr{netip.AddrFrom4([4]byte{127, 0, 0, 1})}
	case r.Address.IsUnspecified():
		addrs = []netip.Addr{netip.IPv6Loopback()}
	}
	for _, a := range addrs {
		d := net.Dialer{Timeout: time.Second}
		if c, err := d.DialContext(ctx, "tcp", netip.AddrPortFrom(a, r.Port).String()); err == nil {
			_ = c.Close()
			return true
		}
	}
	return false
}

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
