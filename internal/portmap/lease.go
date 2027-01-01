// Package portmap requests a short-lived mapping for one existing local
// ICE socket. It never discovers, scans or configures arbitrary devices.
package portmap

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"net/url"
	"time"
)

var (
	be          = binary.BigEndian
	errResponse = errors.New("gateway declined mapping or returned an invalid lease")
	shared      = netip.MustParsePrefix("100.64.0.0/10")
)

const requestedLifetime = 120

type Lease struct {
	Method   string
	External netip.AddrPort
	Lifetime time.Duration
	internal netip.AddrPort
	proto    byte
	nonce    [12]byte
	gateway  netip.AddrPort
	control  string
}

// Target is set by local preferences. Other members cannot select the gateway.
type Target struct {
	IP      netip.Addr
	control string
}

func Parse(gateway, control string) (Target, error) {
	if control != "" {
		u, err := url.Parse(control)
		if gateway != "" || err != nil || u.Scheme != "http" || u.User != nil || u.Path == "" || u.RawQuery != "" || u.Fragment != "" {
			return Target{}, errors.New("请单独指定私网路由器的 UPnP 控制地址")
		}
		gateway = u.Hostname()
	}
	ip, err := netip.ParseAddr(gateway)
	if err != nil || !ip.Is4() || !ip.IsPrivate() {
		return Target{}, errors.New("网关须为私网 IPv4 地址")
	}
	return Target{IP: ip, control: control}, nil
}

// Route identifies the interface the OS routes to the explicitly
// configured private gateway. Dialing UDP alone sends no datagram.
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

func (target Target) Open(ctx context.Context, local netip.AddrPort, tcp bool) (*Lease, error) {
	if !target.IP.Is4() || !target.IP.IsPrivate() || !local.Addr().Is4() || !local.Addr().IsPrivate() || local.Port() < 1024 {
		return nil, errResponse
	}
	l := &Lease{Method: "PCP", internal: local, proto: 17, gateway: netip.AddrPortFrom(target.IP, 5351), control: target.control}
	if target.control != "" {
		l.Method = "UPnP IGD2"
	}
	if tcp {
		l.proto = 6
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
