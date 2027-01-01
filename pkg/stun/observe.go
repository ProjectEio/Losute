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

// Round keeps timings separate from the mapped endpoints. A missing reply
// has no RTT. The next round compares only the bindings on this socket.
type Round struct {
	Bindings
	RTT map[netip.AddrPort]time.Duration
}

// Observe sends one ordered batch on one socket. Cancellation releases
// a blocked read and the deadline is cleared before the caller reuses it.
func Observe(ctx context.Context, conn net.PacketConn, servers []netip.AddrPort, timeout time.Duration, ipv6 bool) (Round, error) {
	out := Round{Bindings: make(Bindings, len(servers)), RTT: make(map[netip.AddrPort]time.Duration, len(servers))}
	if err := ctx.Err(); err != nil {
		return out, err
	}
	deadline := time.Now().Add(timeout)
	if err := conn.SetDeadline(deadline); err != nil {
		return out, err
	}
	cancelled := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		_ = conn.SetDeadline(time.Now())
		close(cancelled)
	})
	defer func() {
		if !stop() {
			<-cancelled
		}
		_ = conn.SetDeadline(time.Time{})
	}()
	pending := make(transactions, len(servers))
	for _, server := range servers {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		dst := serverEndpoint(server)
		if _, sent := pending[dst]; sent || !dst.IsValid() || dst.Addr().Is6() != ipv6 || dst.Port() == 0 {
			continue
		}
		tx := NewTxID()
		sent := time.Now()
		if _, err := conn.WriteTo(BuildBindingRequest(tx), net.UDPAddrFromAddrPort(dst)); err == nil {
			pending[dst] = transaction{id: tx, sent: sent}
		}
	}
	var buf [1500]byte
	for len(pending) != 0 && time.Now().Before(deadline) {
		n, addr, err := conn.ReadFrom(buf[:])
		if err != nil {
			if ctx.Err() != nil {
				return out, ctx.Err()
			}
			if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
				break
			}
			return out, err
		}
		if udp, ok := addr.(*net.UDPAddr); ok {
			pending.accept(out, udp.AddrPort(), buf[:n], ipv6)
		}
	}
	return out, nil
}

// Use one endpoint key for requests, incoming replies and ordered analysis.
func serverEndpoint(server netip.AddrPort) netip.AddrPort {
	return netip.AddrPortFrom(server.Addr().Unmap(), server.Port())
}

type transaction struct {
	id   [12]byte
	sent time.Time
}

type transactions map[netip.AddrPort]transaction

// A well-formed reply is only evidence for the endpoint and transaction
// that received the request. Ignore late, duplicate and unrelated packets.
func (pending transactions) accept(out Round, from netip.AddrPort, packet []byte, ipv6 bool) {
	src := serverEndpoint(from)
	expected, ok := pending[src]
	if !ok {
		return
	}
	tx, mapped, err := ParseBindingResponse(packet)
	if err != nil || tx != expected.id {
		return
	}
	ip := mapped.AddrPort().Addr().Unmap()
	if mapped.Port == 0 || ip.Is6() != ipv6 || !ip.IsGlobalUnicast() {
		return
	}
	out.RTT[src] = max(time.Microsecond, time.Since(expected.sent))
	out.Bindings[src] = netip.AddrPortFrom(ip, uint16(mapped.Port))
	delete(pending, src)
}
