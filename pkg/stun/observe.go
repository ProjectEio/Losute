package stun

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"
)

// Bindings maps the actual STUN server endpoint to the endpoint observed
// by that server. Compare rounds only on the same local socket.
type Bindings map[netip.AddrPort]netip.AddrPort

// Observe sends one ordered batch on one socket. Cancellation releases
// a blocked read and the deadline is cleared before the caller reuses it.
func Observe(ctx context.Context, conn net.PacketConn, servers []netip.AddrPort, timeout time.Duration, ipv6 bool) (Bindings, error) {
	out := make(Bindings, len(servers))
	if ctx.Err() != nil {
		return out, ctx.Err()
	}
	deadline := time.Now().Add(timeout)
	if err := conn.SetDeadline(deadline); err != nil {
		return out, err
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()); close(cancelled) })
	defer func() {
		if !stop() {
			<-cancelled
		}
		_ = conn.SetDeadline(time.Time{})
	}()
	pending := make(map[netip.AddrPort][12]byte, len(servers))
	for _, dst := range servers {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		if _, sent := pending[dst]; sent || !dst.IsValid() || dst.Addr().Unmap().Is6() != ipv6 || dst.Port() == 0 {
			continue
		}
		tx := NewTxID()
		if _, err := conn.WriteTo(BuildBindingRequest(tx), net.UDPAddrFromAddrPort(dst)); err == nil {
			pending[dst] = tx
		}
	}
	var buf [1500]byte
	for len(pending) != 0 && time.Now().Before(deadline) {
		n, addr, err := conn.ReadFrom(buf[:])
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			var e net.Error
			if errors.As(err, &e) && e.Timeout() {
				break
			}
			return out, err
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		ap := udp.AddrPort()
		src := netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port())
		expected, ok := pending[src]
		if !ok {
			continue
		}
		tx, mapped, err := ParseBindingResponse(buf[:n])
		if err != nil || tx != expected || mapped.Port == 0 || (mapped.IP.To4() == nil) != ipv6 || !mapped.IP.IsGlobalUnicast() {
			continue
		}
		out[src] = netip.AddrPortFrom(mapped.AddrPort().Addr().Unmap(), uint16(mapped.Port))
		delete(pending, src)
	}
	return out, nil
}
