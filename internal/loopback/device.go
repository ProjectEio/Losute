// Package loopback exposes local TCP and UDP services at the member's
// virtual address using the same port, without binding host port ranges.
package loopback

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"

	"gvisor.dev/gvisor/pkg/buffer"
	"gvisor.dev/gvisor/pkg/tcpip"
	"gvisor.dev/gvisor/pkg/tcpip/adapters/gonet"
	"gvisor.dev/gvisor/pkg/tcpip/link/channel"
	"gvisor.dev/gvisor/pkg/tcpip/network/ipv4"
	"gvisor.dev/gvisor/pkg/tcpip/stack"
	"gvisor.dev/gvisor/pkg/tcpip/transport/icmp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/tcp"
	"gvisor.dev/gvisor/pkg/tcpip/transport/udp"

	"losute/internal/vnet"
)

type Device struct {
	ctx       context.Context
	cancel    context.CancelFunc
	link      *channel.Endpoint
	net       *stack.Stack
	mtu       int
	mu        sync.Mutex
	ip        netip.Addr
	incoming  map[*incoming]struct{}
	listeners map[uint16]*listener
	workers   sync.WaitGroup
}

func Open(parent context.Context, ep vnet.Endpoint, mtu int) (vnet.Device, error) {
	ctx, cancel := context.WithCancel(parent)
	d := &Device{
		ctx: ctx, cancel: cancel, mtu: mtu,
		incoming: make(map[*incoming]struct{}),
		link:     channel.New(256, uint32(mtu), ""),
		net: stack.New(stack.Options{
			NetworkProtocols:   []stack.NetworkProtocolFactory{ipv4.NewProtocol},
			TransportProtocols: []stack.TransportProtocolFactory{tcp.NewProtocolCUBIC, udp.NewProtocol, icmp.NewProtocol4},
		}),
	}
	// Reply to interactive streams immediately instead of waiting up to 40ms
	// for a second segment. Nagle's algorithm is already off by default.
	delayedACK := tcpip.TCPDelayedACKEnabled(false)
	_ = d.net.SetTransportProtocolOption(tcp.ProtocolNumber, &delayedACK)
	if err := d.net.CreateNIC(1, d.link); err != nil {
		d.Close()
		return nil, errors.New(err.String())
	}
	if err := d.SetIP(ep.IP); err != nil {
		d.Close()
		return nil, err
	}
	d.forwardServices()
	return d, nil
}

func (d *Device) Read(b []byte) (int, error) {
	pkt := d.link.ReadContext(d.ctx)
	if pkt == nil {
		return 0, net.ErrClosed
	}
	defer pkt.DecRef()
	n := 0
	for _, piece := range pkt.AsSlices() {
		if len(piece) > len(b)-n {
			return 0, nil
		}
		n += copy(b[n:], piece)
	}
	return n, nil
}

func (d *Device) Write(b []byte) error {
	// The room reuses its output buffer immediately after Write returns.
	// MakeWithData copies b into a new chunk before returning, so the packet
	// stays valid without an extra clone here.
	pkt := stack.NewPacketBuffer(stack.PacketBufferOptions{Payload: buffer.MakeWithData(b)})
	defer pkt.DecRef()
	d.link.InjectInbound(ipv4.ProtocolNumber, pkt)
	return nil
}

func (d *Device) SetIP(ip [4]byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	addr := netip.AddrFrom4(ip)
	if d.ip == addr {
		return nil
	}
	subnet := netip.PrefixFrom(addr, 24)
	if err := d.net.AddProtocolAddress(1, tcpip.ProtocolAddress{Protocol: ipv4.ProtocolNumber, AddressWithPrefix: subnet}, stack.AddressProperties{}); err != nil {
		return errors.New(err.String())
	}
	if d.ip.IsValid() {
		d.clear()
		d.net.RemoveAddress(1, d.ip)
	}
	d.ip = addr
	d.net.SetRouteTable([]tcpip.Route{{Destination: subnet.Masked(), NIC: 1}})
	return nil
}

func (d *Device) Close() {
	d.cancel()
	d.mu.Lock()
	d.clear()
	d.mu.Unlock()
	// Wake pending transport handshakes before waiting for their workers.
	d.net.Close()
	d.workers.Wait()
	d.net.Wait()
	d.link.Close()
}

// Stop forwarding as soon as a peer leaves, before a new owner can
// inherit any flows still open on the previous occupant's address.
func (d *Device) DropPeer(slot byte) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, l := range d.listeners {
		if l.destination.Addr().As4()[3] == slot {
			l.stop()
		}
	}
	for f := range d.incoming {
		if f.slot == slot {
			f.cancel()
		}
	}
}

func (d *Device) clear() {
	for _, l := range d.listeners {
		l.stop()
	}
	for f := range d.incoming {
		f.cancel()
	}
}

func (d *Device) Active() int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return len(d.incoming)
}

func validPeer(local, peer netip.Addr, port uint16) bool {
	return port != 0 && peer.Is4() && peer != local && netip.PrefixFrom(local, 24).Contains(peer) &&
		peer.As4()[3] != 0 && peer.As4()[3] != 255
}

// Dial connects within the userspace network. It cannot dial host addresses.
func (d *Device) Dial(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error) {
	d.mu.Lock()
	ip := d.ip
	d.mu.Unlock()
	if !validPeer(ip, to.Addr(), to.Port()) {
		return nil, net.InvalidAddrError("invalid member endpoint")
	}
	if d.ctx.Err() != nil {
		return nil, net.ErrClosed
	}
	target := tcpip.FullAddress{NIC: 1, Addr: to.Addr(), Port: to.Port()}
	switch network {
	case "tcp":
		return gonet.DialContextTCP(ctx, d.net, target, ipv4.ProtocolNumber)
	case "udp":
		return gonet.DialUDP(d.net, nil, &target, ipv4.ProtocolNumber)
	}
	return nil, net.UnknownNetworkError(network)
}
