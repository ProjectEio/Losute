package netsim

import (
	"net"
	"net/netip"
	"time"
)

func (r *natRouter) allocPubIPLocked() net.IP {
	if r.cfg.Type == NATRainbow && len(r.pubPool) > 0 {
		ip := r.pubPool[r.poolCursor%len(r.pubPool)]
		r.poolCursor++
		return ip
	}
	return r.pubIP
}

func validPort(port int) bool { return port >= 0 && port <= 65535 }

// Normalize IPv4 and IPv4-mapped input identically without formatting strings.
func endpoint(ip net.IP, port int) netip.AddrPort {
	addr, _ := netip.AddrFromSlice(ip)
	return netip.AddrPortFrom(addr.Unmap(), uint16(port))
}

func (r *natRouter) allocPortLocked(pubIP net.IP, now time.Time) int {
	if r.cfg.Type == NATSymmetricRandom || r.cfg.Type == NATRainbow {
		for tries := 0; tries < 50; tries++ {
			p := 10000 + r.rng.Intn(50000)
			key := endpoint(pubIP, p)
			if r.expire(r.symByPubEP[key], now) == nil {
				return p
			}
		}
	}
	// When the sequence wraps, never replace a still-live mapping.
	p := r.nextPort
	for range len(r.symByPubEP) + 1 {
		if r.expire(r.symByPubEP[endpoint(pubIP, p)], now) == nil {
			r.nextPort = p + max(1, r.cfg.PortDelta)
			if r.nextPort > 64000 || r.nextPort <= p {
				r.nextPort = 20000
			}
			return p
		}
		p++
		if p > 64000 {
			p = 20000
		}
	}
	return 0
}

// Both indexes must release a symmetric mapping together, including on
// inbound expiry. Otherwise an expired flow can later erase a reused port.
func (r *natRouter) expire(m *natMapping, now time.Time) *natMapping {
	if m == nil || now.Sub(m.lastActive) <= r.cfg.MappingTTL {
		return m
	}
	if m == r.coneMapping {
		r.coneMapping = nil
		clear(r.allowed)
	} else {
		delete(r.symByDst, m.remote)
		delete(r.symByPubEP, m.public)
	}
	return nil
}

func (r *natRouter) allocSprayPorts(n int) []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || n <= 0 {
		return nil
	}
	now := time.Now()
	seen := make(map[int]bool, n)
	out := make([]int, 0, n)
	for range n {
		p := r.allocPortLocked(r.pubIP, now)
		if p == 0 || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}
