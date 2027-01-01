package netsim

import (
	"net"
	"net/netip"
	"time"
)

func (r *natRouter) filterKey(remote *net.UDPAddr) netip.AddrPort {
	if r.cfg.Type == NATRestrictedCone {
		return endpoint(remote.IP, 0)
	}
	return endpoint(remote.IP, remote.Port)
}

func (r *natRouter) translateOutbound(dst *net.UDPAddr) (*net.UDPAddr, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || !validPort(dst.Port) {
		return nil, false
	}
	now := time.Now()
	var m *natMapping
	switch r.cfg.Type {
	case NATOpen:
		return &net.UDPAddr{IP: r.pubIP, Port: r.cfg.LocalPort}, true
	case NATSymmetricSeq, NATSymmetricRandom, NATRainbow:
		remote := endpoint(dst.IP, dst.Port)
		m = r.expire(r.symByDst[remote], now)
		if m == nil {
			ip := r.allocPubIPLocked()
			port := r.allocPortLocked(ip, now)
			if port == 0 {
				return nil, false
			}
			m = &natMapping{public: endpoint(ip, port), remote: remote}
			r.symByDst[remote], r.symByPubEP[m.public] = m, m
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
		return nil, false
	}
	m.lastActive = now
	return net.UDPAddrFromAddrPort(m.public), true
}

func (r *natRouter) filterInboundIP(src *net.UDPAddr, dstIP net.IP, dstPort int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || !validPort(dstPort) || !validPort(src.Port) {
		return false
	}
	public := endpoint(dstIP, dstPort)
	switch r.cfg.Type {
	case NATOpen:
		return dstPort == r.cfg.LocalPort && dstIP.Equal(r.pubIP)
	case NATFullCone, NATRestrictedCone, NATPortRestrictedCone:
		m := r.expire(r.coneMapping, time.Now())
		return m != nil && m.public == public && (r.cfg.Type == NATFullCone || r.allowed[r.filterKey(src)])
	case NATSymmetricSeq, NATSymmetricRandom, NATRainbow:
		m := r.expire(r.symByPubEP[public], time.Now())
		return m != nil && m.remote == endpoint(src.IP, src.Port)
	default:
		return false
	}
}

// IPv6 uses a stateful firewall without port rewriting.
func (r *natRouter) translateOutboundIPv6(dstIP net.IP, dstPort int, isUDP bool) (net.Addr, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || r.pubIPv6 == nil || !validPort(dstPort) {
		return nil, false
	}
	if r.cfg.IPv6Firewall {
		r.ipv6Allowed[endpoint(dstIP, dstPort)] = true
	}
	if isUDP {
		return &net.UDPAddr{IP: r.pubIPv6, Port: r.cfg.LocalPort}, true
	}
	return &net.TCPAddr{IP: r.pubIPv6, Port: r.cfg.LocalPort}, true
}

func (r *natRouter) filterInboundIPv6(src *net.UDPAddr, dstPort int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.down || r.pubIPv6 == nil || dstPort != r.cfg.LocalPort || !validPort(src.Port) {
		return false
	}
	if !r.cfg.IPv6Firewall {
		return true
	}
	return r.ipv6Allowed[endpoint(src.IP, src.Port)]
}
