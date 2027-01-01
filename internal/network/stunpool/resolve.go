package stunpool

import (
	"context"
	"net"
	"net/netip"
	"time"

	"losute/pkg/stun"
)

type UDPResolver interface {
	ResolveUDPAddr(network, address string) (*net.UDPAddr, error)
}

func lookup(ctx context.Context, resolver UDPResolver, ipv6 bool, host, endpoint string) netip.Addr {
	network, family := "udp4", "ip4"
	if ipv6 {
		network, family = "udp6", "ip6"
	}
	if resolver != nil {
		addr, err := resolver.ResolveUDPAddr(network, endpoint)
		if err == nil && addr != nil {
			return addr.AddrPort().Addr().Unmap()
		}
	} else if ips, err := net.DefaultResolver.LookupNetIP(ctx, family, host); err == nil && len(ips) > 0 {
		return ips[0].Unmap()
	}
	return netip.Addr{}
}

// Resolve concurrently, then restore request order. DNS response timing
// must never create an apparent port sequence or a false mapping change.
func (p *Pool) Resolve(parent context.Context, resolver UDPResolver, ipv6 bool) ([]netip.AddrPort, func(stun.Round)) {
	if parent.Err() != nil {
		return nil, func(stun.Round) {}
	}
	uris, ids := p.ObserveTargets()
	ctx, cancel := context.WithTimeout(parent, time.Second)
	defer cancel()
	type result struct {
		index int
		ip    netip.Addr
	}
	done := make(chan result, len(uris))
	for i, u := range uris {
		go func() { done <- result{i, lookup(ctx, resolver, ipv6, u.Host, address(u))} }()
	}
	ips := make([]netip.Addr, len(uris))
collect:
	for range uris {
		select {
		case <-ctx.Done():
			break collect
		case r := <-done:
			ips[r.index] = r.ip
		}
	}
	index := make(map[netip.AddrPort]int, len(uris))
	var servers []netip.AddrPort
	for i, ip := range ips {
		if !usableServer(uris[i].Host, ip, ipv6) {
			if parent.Err() == nil {
				p.RecordUDP(ids[i], netip.Addr{}, 0, false)
			}
			continue
		}
		ep := netip.AddrPortFrom(ip, uint16(uris[i].Port))
		if _, duplicate := index[ep]; !duplicate {
			servers = append(servers, ep)
			index[ep] = ids[i]
		}
	}
	return servers, func(replies stun.Round) {
		// Publish a single observation atomically. Tied failures have the
		// same retry time regardless of map iteration or reply order.
		p.mu.Lock()
		defer p.mu.Unlock()
		if parent.Err() != nil {
			return
		}
		now := time.Now()
		for ep, id := range index {
			_, ok := replies.Bindings[ep]
			p.recordUDPLocked(now, id, ep.Addr(), replies.RTT[ep], ok)
		}
	}
}
