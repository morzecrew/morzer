package preflight

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
	"github.com/morzecrew/morzer/internal/events"
	"github.com/morzecrew/morzer/internal/infra/atomicfs"
)

// A port bound on every address is in use for the probe of one address
// (RFC 0079 §5.10).
func TestTheWindowsProbeFindsAPortHeldOnEveryAddress(t *testing.T) {
	ln, err := net.Listen("tcp4", "0.0.0.0:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	port := uint16(addr.Port) //nolint:gosec // a port
	err = probePort(context.Background(), domain.PortRequirement{
		Protocol: domain.PortTCP, Address: netip.MustParseAddr("127.0.0.1"), Port: port,
	})
	require.Error(t, err)
}

// A port held on both stacks is in use for a probe of every IPv4 address,
// which an IPv4 bind alone does not see on Windows.
func TestTheWindowsProbeFindsAPortHeldOnBothStacks(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	addr, ok := ln.Addr().(*net.TCPAddr)
	require.True(t, ok)
	port := uint16(addr.Port) //nolint:gosec // a port
	err = probePort(context.Background(), domain.PortRequirement{
		Protocol: domain.PortTCP, Address: netip.IPv4Unspecified(), Port: port,
	})
	require.Error(t, err)
}

// A UDP port held by a socket that allows sharing is in use for the probe:
// with SO_REUSEADDR the probe would take it.
func TestTheWindowsProbeFindsAUDPPortHeldForSharing(t *testing.T) {
	share := net.ListenConfig{Control: func(_, _ string, c syscall.RawConn) error {
		var serr error
		if err := c.Control(func(fd uintptr) {
			serr = windows.SetsockoptInt(windows.Handle(fd), windows.SOL_SOCKET, windows.SO_REUSEADDR, 1)
		}); err != nil {
			return err
		}
		return serr
	}}
	conn, err := share.ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	addr, ok := conn.LocalAddr().(*net.UDPAddr)
	require.True(t, ok)
	port := uint16(addr.Port) //nolint:gosec // a port
	err = probePort(context.Background(), domain.PortRequirement{
		Protocol: domain.PortUDP, Address: netip.MustParseAddr("127.0.0.1"), Port: port,
	})
	require.Error(t, err)
}

// Memory and a volume's file system are read as Windows reports them.
func TestWindowsMemoryAndFilesystem(t *testing.T) {
	total, err := totalMemory()
	require.NoError(t, err)
	assert.Positive(t, total)
	assert.NotEmpty(t, FilesystemType(t.TempDir()))
}

// The port check tells a port in use from an address the machine lacks on
// Windows too, where the bind fails with Winsock's own errors.
func TestTheWindowsPortCheckNamesWhyAPortCannotBeBound(t *testing.T) {
	check := func(r domain.PortRequirement) string {
		res := Ports([]domain.PortRequirement{r}).Run(context.Background())
		return res.Message
	}
	absent := domain.PortRequirement{Protocol: domain.PortTCP, Address: netip.MustParseAddr("192.0.2.1"), Port: 443}
	assert.Equal(t, "192.0.2.1 is not an address of this machine", check(absent))

	for _, on := range []string{"127.0.0.1:0", "0.0.0.0:0"} {
		ln, err := net.Listen("tcp4", on)
		require.NoError(t, err)
		addr, ok := ln.Addr().(*net.TCPAddr)
		require.True(t, ok)
		held := domain.PortRequirement{
			Protocol: domain.PortTCP, Address: netip.MustParseAddr("127.0.0.1"), Port: uint16(addr.Port), //nolint:gosec // a port
		}
		assert.Equal(t, "port "+held.String()+" already in use", check(held), on)
		_ = ln.Close()
	}
}

// system.os names this host's edition and build from the registry, whatever
// the release's OS list says, since that list names Linux distributions (RFC
// 0079 decision 18).
func TestSystemOSNamesTheWindowsEditionAndBuild(t *testing.T) {
	for _, req := range []domain.Requirements{{}, {OS: []domain.OSRequirement{{ID: "ubuntu"}}}} {
		got := OperatingSystem(req).Run(context.Background())
		assert.Equal(t, events.CheckOK, got.Status, got.Message)
		assert.Regexp(t, `^Windows .* \(build \d{5}\)$`, got.Message)
	}
}

// ProductName says Windows 10 on Windows 11; the build tells them apart.
func TestWindowsNameReadsTheEditionByItsBuild(t *testing.T) {
	assert.Equal(t, "Windows 11 Pro 24H2 (build 26100)", windowsName("Windows 10 Pro", "24H2", 26100))
	assert.Equal(t, "Windows 10 Pro 22H2 (build 19045)", windowsName("Windows 10 Pro", "22H2", 19045))
	assert.Equal(t, "Windows Server 2022 Datacenter (build 20348)", windowsName("Windows Server 2022 Datacenter", "", 20348))
}

// Below Windows 10 1809 the replacing rename cannot go over a read-only file,
// so system.os warns (RFC 0079 decision 40); 1809 itself passes.
func TestWindowsBelow1809IsWarnedAbout(t *testing.T) {
	old := windowsAnswer("Windows 10 Pro", "", "17134")
	assert.Equal(t, events.CheckWarn, old.Status)
	assert.Equal(t, "Windows 10 Pro (build 17134) is older than Windows 10 1809 (build 17763), the oldest morzer runs on", old.Message)
	assert.Equal(t, events.CheckOK, windowsAnswer("Windows Server 2019 Standard", "", "17763").Status)
	assert.Equal(t, events.CheckWarn, windowsAnswer("Windows 10 Pro", "", "").Status)
}

// A managed folder is judged by its access list, as init writes it, not by a
// mode Go reports as 0777 for every folder on Windows.
func TestWindowsDirectoriesAreJudgedByTheirAccessList(t *testing.T) {
	made := filepath.Join(t.TempDir(), "made")
	require.NoError(t, atomicfs.MkdirExact(made, 0o750))
	res := Directories([]domain.ManagedDir{{Path: made, Mode: 0o750}}).Run(context.Background())
	assert.Equal(t, events.CheckOK, res.Status, res.Message)

	// A folder that inherits the temporary folder's access list is not one
	// init made.
	inherited := filepath.Join(t.TempDir(), "inherited")
	require.NoError(t, os.Mkdir(inherited, 0o750))
	res = Directories([]domain.ManagedDir{{Path: inherited, Mode: 0o750}}).Run(context.Background())
	assert.Equal(t, events.CheckWarn, res.Status, res.Message)
	assert.Contains(t, res.Message, inherited)
}
