package netsim

import (
	"net"
	"net/netip"
	"time"
)

func (r *natRouter) filterKey(remote netip.AddrPort) netip.AddrPort {
	if r.cfg.Type == NATRestrictedCone {
		return netip.AddrPortFrom(remote.Addr(), 0)
	}
	return remote
}

func (r *natRouter) translateOutbound(dst *net.UDPAddr) (*net.UDPAddr, bool) {
	if !validPort(dst.Port) {
		return nil, false
	}
	src := r.outboundAt(endpoint(dst.IP, dst.Port), time.Now())
	return net.UDPAddrFromAddrPort(src), src.IsValid()
}

func (r *natRouter) filterInboundIP(src *net.UDPAddr, dstIP net.IP, dstPort int) bool {
	return validPort(dstPort) && validPort(src.Port) &&
		r.acceptAt(endpoint(src.IP, src.Port), endpoint(dstIP, dstPort), time.Now())
}

// Use value endpoints through both directions. Simulated time can advance
// across a mapping lifetime even if the host runs the trace in milliseconds.
func (r *natRouter) outboundAt(dst netip.AddrPort, now time.Time) netip.AddrPort {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || !dst.IsValid() {
		return netip.AddrPort{}
	}
	if dst.Addr().Is6() {
		if r.pubIPv6 == nil {
			return netip.AddrPort{}
		}
		if r.cfg.IPv6Firewall {
			r.ipv6Allowed[dst] = true
		}
		return endpoint(r.pubIPv6, r.cfg.LocalPort)
	}
	var m *natMapping
	switch r.cfg.Type {
	case NATOpen:
		return endpoint(r.pubIP, r.cfg.LocalPort)
	case NATSymmetricSeq, NATSymmetricRandom, NATRainbow:
		m = r.expire(r.symByDst[dst], now)
		if m == nil {
			ip := r.allocPubIPLocked()
			port := r.allocPortLocked(ip, now)
			if port == 0 {
				return netip.AddrPort{}
			}
			m = &natMapping{public: endpoint(ip, port), remote: dst}
			r.symByDst[dst], r.symByPubEP[m.public] = m, m
		}
	case NATFullCone, NATRestrictedCone, NATPortRestrictedCone:
		m = r.expire(r.coneMapping, now)
		if m == nil {
			m = &natMapping{public: endpoint(r.pubIP, r.allocPortLocked(r.pubIP, now))}
			r.coneMapping = m
		}
		if r.cfg.Type != NATFullCone {
			if r.allowed == nil {
				r.allowed = make(map[netip.AddrPort]bool)
			}
			r.allowed[r.filterKey(dst)] = true
		}
	default:
		return netip.AddrPort{}
	}
	if now.After(m.lastActive) {
		m.lastActive = now
	}
	return m.public
}

func (r *natRouter) acceptAt(src, dst netip.AddrPort, now time.Time) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || !dst.IsValid() || !src.IsValid() || src.Addr().Is6() != dst.Addr().Is6() {
		return false
	}
	if dst.Addr().Is6() {
		return dst == endpoint(r.pubIPv6, r.cfg.LocalPort) && (!r.cfg.IPv6Firewall || r.ipv6Allowed[src])
	}
	switch r.cfg.Type {
	case NATOpen:
		return dst == endpoint(r.pubIP, r.cfg.LocalPort)
	case NATFullCone, NATRestrictedCone, NATPortRestrictedCone:
		m := r.expire(r.coneMapping, now)
		return m != nil && m.public == dst && (r.cfg.Type == NATFullCone || r.allowed[r.filterKey(src)])
	case NATSymmetricSeq, NATSymmetricRandom, NATRainbow:
		m := r.expire(r.symByPubEP[dst], now)
		return m != nil && m.remote == src
	default:
		return false
	}
}
