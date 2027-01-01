// Package tcpopen manages a TCP server-reflexive mapping for one pair of
// peers. The STUN socket, the short-lived peer listener, and outbound dial
// sockets share a local endpoint. Incoming connections from any other IP are
// closed immediately.
package tcpopen

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"

	"losute/pkg/stun"
)

type Binding struct {
	anchor *net.TCPConn
	mapped netip.AddrPort
}

func (b *Binding) Mapped() netip.AddrPort { return b.mapped }
func (b *Binding) Local() netip.AddrPort  { return addrPortOf(b.anchor.LocalAddr()) }
func (b *Binding) Close() error           { return b.anchor.Close() }

// ResetClose tears down the STUN anchor with an immediate TCP RST (SO_LINGER=0)
// instead of a graceful FIN so strict 1-flow-per-port home routers evict the
// discovery conntrack entry promptly instead of pinning it in TIME_WAIT.
func (b *Binding) ResetClose() error {
	_ = b.anchor.SetLinger(0)
	return b.anchor.Close()
}

// Verify optionally authenticates a newly established TCP connection before
// a punch strategy claims victory. Returning nil accepts the connection;
// returning an error closes it and allows remaining attempts to continue.
type Verify func(context.Context, *net.TCPConn) error

func reuse(_, _ string, c syscall.RawConn) error {
	var optErr error
	if err := c.Control(func(fd uintptr) { optErr = setReuseAddr(fd) }); err != nil {
		return err
	}
	return optErr
}

func (b *Binding) Server() netip.AddrPort { return addrPortOf(b.anchor.RemoteAddr()) }

// Discover keeps the original connection open while the authenticated
// offer is exchanged, so its socket cannot disappear into TIME_WAIT.
func Discover(ctx context.Context, server string, ipv6 bool) (*Binding, error) {
	return discover(ctx, server, &net.TCPAddr{}, ipv6)
}

func discover(ctx context.Context, server string, local *net.TCPAddr, ipv6 bool) (*Binding, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	d := net.Dialer{Control: reuse, LocalAddr: local}
	network := "tcp4"
	if ipv6 {
		network = "tcp6"
	}
	conn, err := d.DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	c := conn.(*net.TCPConn)
	if local.Port != 0 && addrPortOf(c.LocalAddr()) != addrPortOf(local) {
		_ = c.Close()
		return nil, errors.New("TCP source endpoint changed")
	}
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	deadline, _ := ctx.Deadline()
	if err = c.SetDeadline(deadline); err == nil {
		var ep netip.AddrPort
		ep, err = exchange(c)
		if err == nil && ep.Addr().Is6() != ipv6 {
			err = stun.ErrNoMapped
		}
		if err == nil && stop() {
			return &Binding{anchor: c, mapped: ep}, nil
		}
	}
	stop()
	_ = c.Close()
	if err == nil {
		err = ctx.Err()
	}
	return nil, err
}

// Observe reuses the exact source address and port. Return the actual
// server endpoint too, so two DNS aliases cannot count as distinct hosts.
func (b *Binding) Observe(ctx context.Context, server string) (netip.AddrPort, netip.AddrPort, error) {
	other, err := discover(ctx, server, b.anchor.LocalAddr().(*net.TCPAddr), b.Local().Addr().Is6())
	if err != nil {
		return netip.AddrPort{}, netip.AddrPort{}, err
	}
	defer func() { _ = other.Close() }()
	dst := other.Server()
	if dst.Addr() == b.Server().Addr() {
		return dst, netip.AddrPort{}, errors.New("same STUN host")
	}
	return dst, other.mapped, nil
}

func addrPortOf(addr net.Addr) netip.AddrPort {
	ta, ok := addr.(*net.TCPAddr)
	if !ok {
		return netip.AddrPort{}
	}
	ap := ta.AddrPort()
	if !ap.IsValid() {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
}
