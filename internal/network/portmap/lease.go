// Package portmap automatically discovers the local private IPv4 gateway's
// PCP, NAT-PMP, or UPnP IGD service and requests short-lived port mappings
// for active local ICE sockets.
package portmap

import (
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

// Protocol identifies the single gateway mapping protocol selected during discovery.
type Protocol uint8

const (
	ProtocolNone Protocol = iota
	ProtocolPCP
	ProtocolNATPMP
	ProtocolUPnP
)

// RouteEntry describes a local private IPv4 address and its private gateway.
type RouteEntry struct {
	Local   netip.Addr
	Gateway netip.Addr
	Default bool
}

type Lease struct {
	Method   string
	External netip.AddrPort
	Lifetime time.Duration
	internal netip.AddrPort
	proto    byte
	nonce    [12]byte
	gateway  netip.AddrPort
	protocol Protocol
	control  string
	service  string
}

// Target holds an automatically discovered local private IPv4 gateway and
// its single selected mapping protocol.
type Target struct {
	IP          netip.Addr
	Local       netip.Addr
	Protocol    Protocol
	ControlURL  string
	ServiceType string
}

// Available reports whether the target has a validated mapping protocol.
func (target Target) Available() bool {
	if !target.IP.IsValid() || !target.Local.IsValid() {
		return false
	}
	switch target.Protocol {
	case ProtocolPCP, ProtocolNATPMP:
		return true
	case ProtocolUPnP:
		return target.ControlURL != "" && upnpServiceRank(target.ServiceType) > 0
	default:
		return false
	}
}

// Open requests a short-lived mapping using the single protocol selected during discovery.
func (target Target) Open(ctx context.Context, local netip.AddrPort, tcp bool) (*Lease, error) {
	if !target.Available() || !target.IP.Is4() || !target.IP.IsPrivate() ||
		!local.Addr().Is4() || !local.Addr().IsPrivate() || local.Addr() != target.Local || local.Port() < 1024 {
		return nil, errResponse
	}
	return target.openAt(ctx, local, tcp, netip.AddrPortFrom(target.IP, 5351))
}

func (target Target) openAt(ctx context.Context, local netip.AddrPort, tcp bool, pcpAddr netip.AddrPort) (*Lease, error) {
	proto := byte(17)
	if tcp {
		proto = 6
	}
	l := &Lease{
		internal: local,
		proto:    proto,
		protocol: target.Protocol,
	}
	switch target.Protocol {
	case ProtocolPCP:
		l.Method = "PCP"
		l.gateway = pcpAddr
	case ProtocolNATPMP:
		l.Method = "NAT-PMP"
		l.gateway = pcpAddr
	case ProtocolUPnP:
		l.Method = upnpMethodName(target.ServiceType)
		l.control = target.ControlURL
		l.service = target.ServiceType
	default:
		return nil, errResponse
	}
	rand.Read(l.nonce[:])
	if err := l.Renew(ctx); err != nil {
		return nil, err
	}
	return l, nil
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
	switch l.protocol {
	case ProtocolUPnP:
		return l.upnp(ctx, lifetime)
	case ProtocolPCP, ProtocolNATPMP:
	default:
		return errResponse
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
	// Connected UDP limits replies to the discovered gateway endpoint.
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
	if l.protocol == ProtocolPCP {
		res, err := exchange(l.pcpRequest(lifetime))
		if err != nil {
			return err
		}
		return l.parsePCP(res, lifetime)
	}
	return l.pmp(exchange, lifetime)
}
