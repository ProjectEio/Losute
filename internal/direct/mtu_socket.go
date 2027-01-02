package direct

import (
	"net"
	"sync/atomic"

	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/stdnet"
)

// ICE can select another candidate without replacing its Conn. Set DF on
// every candidate socket, not on a second socket with a different NAT mapping.
type probeNet struct {
	transport.Net
	ipv6     bool
	disabled atomic.Bool
}

func newProbeNet(ipv6 bool) (*probeNet, error) {
	n, err := stdnet.NewNet()
	if err != nil {
		return nil, err
	}
	return &probeNet{Net: n, ipv6: ipv6}, nil
}

// Larger kernel socket buffers absorb 5G/Wi-Fi burst arrivals and keyframe
// spikes without dropping encrypted UDP packets in RcvbufErrors.
const transportSocketBuffer = 4 << 20

func tuneSocketBuffers(conn any) {
	if c, ok := conn.(interface {
		SetReadBuffer(int) error
		SetWriteBuffer(int) error
	}); ok {
		_ = c.SetReadBuffer(transportSocketBuffer)
		_ = c.SetWriteBuffer(transportSocketBuffer)
	}
}

func (n *probeNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	c, err := n.Net.ListenUDP(network, addr)
	if err == nil {
		tuneSocketBuffers(c)
		if !enableDF(c, n.ipv6) {
			n.disabled.Store(true)
		}
	}
	return c, err
}

func enableDF(conn net.PacketConn, ipv6 bool) bool {
	udp, ok := conn.(*net.UDPConn)
	if !ok {
		return false
	}
	raw, err := udp.SyscallConn()
	if err != nil {
		return false
	}
	var applied bool
	err = raw.Control(func(fd uintptr) { applied = setDontFragment(fd, ipv6) })
	return err == nil && applied
}
