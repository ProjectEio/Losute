// Package portmap automatically discovers the local private IPv4 gateway's
// PCP, NAT-PMP, and UPnP IGD services and requests short-lived port mappings
// for active local ICE sockets.
package portmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"time"
)

var (
	be           = binary.BigEndian
	errResponse  = errors.New("gateway declined mapping or returned an invalid lease")
	errNoGateway = errors.New("no automatic port-mapping gateway discovered")
	shared       = netip.MustParsePrefix("100.64.0.0/10")
)

const requestedLifetime = 120

// RouteEntry describes a local private IPv4 address and its private gateway.
type RouteEntry struct {
	Local   netip.Addr
	Gateway netip.Addr
	Default bool
}

// UPnPService describes one validated UPnP IGD WAN connection control endpoint.
type UPnPService struct {
	ControlURL  string
	ServiceType string
}

type Lease struct {
	Method   string
	External netip.AddrPort
	Lifetime time.Duration
	internal netip.AddrPort
	proto    byte
	nonce    [12]byte
	gateway  netip.AddrPort
	control  string
	service  string
}

// Target holds an automatically discovered local private IPv4 gateway and
// its available mapping protocols.
type Target struct {
	IP           netip.Addr
	Local        netip.Addr
	HasPCP       bool
	HasPMP       bool
	UPnPServices []UPnPService
}

// Available reports whether the target has at least one usable mapping protocol.
func (target Target) Available() bool {
	return target.IP.IsValid() && (target.HasPCP || target.HasPMP || len(target.UPnPServices) > 0)
}

// Route identifies the interface the OS routes to the given private gateway.
// Dialing UDP alone sends no datagram.
func Route(gateway netip.Addr) (netip.Addr, error) {
	if !gateway.Is4() || !gateway.IsPrivate() {
		return netip.Addr{}, errors.New("gateway must be a private IPv4 address")
	}
	c, err := net.DialUDP("udp4", nil, net.UDPAddrFromAddrPort(netip.AddrPortFrom(gateway, 5351)))
	if err != nil {
		return netip.Addr{}, err
	}
	defer func() { _ = c.Close() }()
	ip := c.LocalAddr().(*net.UDPAddr).AddrPort().Addr().Unmap()
	if !ip.IsPrivate() || ip == gateway {
		return netip.Addr{}, errors.New("gateway must be reachable from a local private IPv4 interface")
	}
	return ip, nil
}

// Open requests a short-lived mapping using the discovered protocols in
// preference order: PCP -> NAT-PMP -> UPnP (IGDv2 -> IGDv1 -> WANPPPConnection).
func (target Target) Open(ctx context.Context, local netip.AddrPort, tcp bool) (*Lease, error) {
	if !target.Available() || !target.IP.Is4() || !target.IP.IsPrivate() || !local.Addr().Is4() || !local.Addr().IsPrivate() || local.Port() < 1024 {
		return nil, errResponse
	}
	return target.openAt(ctx, local, tcp, netip.AddrPortFrom(target.IP, 5351))
}

func (target Target) openAt(ctx context.Context, local netip.AddrPort, tcp bool, pcpAddr netip.AddrPort) (*Lease, error) {
	proto := byte(17)
	if tcp {
		proto = 6
	}
	tryLease := func(l *Lease) (*Lease, error) {
		rand.Read(l.nonce[:])
		if err := l.Renew(ctx); err != nil {
			return nil, err
		}
		return l, nil
	}

	triedPMP := false
	if target.HasPCP {
		l := &Lease{Method: "PCP", internal: local, proto: proto, gateway: pcpAddr}
		if granted, err := tryLease(l); err == nil {
			return granted, nil
		}
		if l.Method == "NAT-PMP" {
			triedPMP = true
		}
	}
	if target.HasPMP && !triedPMP {
		l := &Lease{Method: "NAT-PMP", internal: local, proto: proto, gateway: pcpAddr}
		if granted, err := tryLease(l); err == nil {
			return granted, nil
		}
	}
	for _, svc := range target.UPnPServices {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		l := &Lease{
			Method:   upnpMethodName(svc.ServiceType),
			internal: local,
			proto:    proto,
			control:  svc.ControlURL,
			service:  svc.ServiceType,
		}
		if granted, err := tryLease(l); err == nil {
			return granted, nil
		}
	}
	return nil, errResponse
}

func (l *Lease) Renew(ctx context.Context) error {
	err := l.update(ctx, requestedLifetime)
	if err != nil {
		return err
	}
	ip := l.External.Addr()
	if l.Lifetime < 10*time.Second || l.External.Port() < 1024 || !publicIPv4(ip) {
		_ = l.Close()
		return errResponse
	}
	return nil
}

func publicIPv4(ip netip.Addr) bool {
	return ip.Is4() && ip.IsGlobalUnicast() && !ip.IsPrivate() && !shared.Contains(ip)
}

// A lost deletion request is bounded by the lifetime granted by the router.
func (l *Lease) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancel()
	return l.update(ctx, 0)
}

func (l *Lease) update(ctx context.Context, lifetime uint32) error {
	if l.control != "" {
		return l.upnp(ctx, lifetime)
	}
	local := net.UDPAddrFromAddrPort(netip.AddrPortFrom(l.internal.Addr(), 0))
	c, err := net.DialUDP("udp4", local, net.UDPAddrFromAddrPort(l.gateway))
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()
	stop := context.AfterFunc(ctx, func() { _ = c.Close() })
	defer stop()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	// Connected UDP limits replies to the configured endpoint. Keep
	// request/response pairs serialized on the same socket for NAT-PMP.
	var buf [1100]byte
	exchange := func(req []byte) ([]byte, error) {
		if err := c.SetDeadline(time.Now().Add(time.Second)); err != nil {
			return nil, err
		}
		if _, err := c.Write(req); err != nil {
			return nil, err
		}
		n, err := c.Read(buf[:])
		if err != nil {
			return nil, err
		}
		if n < 8 || buf[1] != req[1]|0x80 {
			return nil, errResponse
		}
		return buf[:n], nil
	}
	if l.Method == "PCP" {
		req := l.pcpRequest(lifetime)
		res, err := exchange(req)
		if err != nil {
			return err
		}
		// RFC 6887 Appendix A. Never downgrade on a denial or timeout.
		if len(res) == 8 && res[0] == 0 && be.Uint16(res[2:]) == 1 && !l.External.IsValid() {
			l.Method = "NAT-PMP"
		} else {
			return l.parsePCP(res, lifetime)
		}
	}
	return l.pmp(exchange, lifetime)
}

func (l *Lease) pcpRequest(lifetime uint32) []byte {
	req := make([]byte, 60)
	req[0], req[1] = 2, 1
	be.PutUint32(req[4:], lifetime)
	ip := l.internal.Addr().As16()
	copy(req[8:], ip[:])
	copy(req[24:], l.nonce[:])
	req[36] = l.proto
	be.PutUint16(req[40:], l.internal.Port())
	if l.External.IsValid() {
		be.PutUint16(req[42:], l.External.Port())
		addr := l.External.Addr().As16()
		copy(req[44:], addr[:])
	}
	return req
}

func (l *Lease) parsePCP(res []byte, lifetime uint32) error {
	if len(res) < 60 || len(res) > 1100 || len(res)%4 != 0 || res[0] != 2 || res[1] != 129 || res[3] != 0 ||
		!bytes.Equal(res[24:36], l.nonce[:]) || res[36] != l.proto || be.Uint16(res[40:]) != l.internal.Port() {
		return errResponse
	}
	seconds := be.Uint32(res[4:])
	if (seconds == 0) != (lifetime == 0) {
		return errResponse
	}
	l.Lifetime = time.Duration(seconds) * time.Second
	if seconds > 0 {
		ip := netip.AddrFrom16([16]byte(res[44:60])).Unmap()
		l.External = netip.AddrPortFrom(ip, be.Uint16(res[42:]))
	}
	return nil
}

func (l *Lease) pmp(exchange func([]byte) ([]byte, error), lifetime uint32) error {
	var ip netip.Addr
	if lifetime > 0 {
		res, err := exchange([]byte{0, 0})
		if err != nil {
			return err
		}
		if len(res) != 12 || res[0] != 0 || be.Uint16(res[2:]) != 0 {
			return errResponse
		}
		ip = netip.AddrFrom4([4]byte(res[8:]))
	}
	req := make([]byte, 12)
	req[1] = 1
	if l.proto == 6 {
		req[1] = 2
	}
	be.PutUint16(req[4:], l.internal.Port())
	if lifetime > 0 {
		be.PutUint16(req[6:], l.External.Port())
	}
	be.PutUint32(req[8:], lifetime)
	res, err := exchange(req)
	if err != nil {
		return err
	}
	if len(res) != 16 || res[0] != 0 || be.Uint16(res[2:]) != 0 || be.Uint16(res[8:]) != l.internal.Port() {
		return errResponse
	}
	seconds := be.Uint32(res[12:])
	if (seconds == 0) != (lifetime == 0) {
		return errResponse
	}
	l.Lifetime = time.Duration(seconds) * time.Second
	if seconds > 0 {
		l.External = netip.AddrPortFrom(ip, be.Uint16(res[10:]))
	}
	return nil
}
