package preflight

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows"

	"github.com/morzecrew/morzer/internal/domain"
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
