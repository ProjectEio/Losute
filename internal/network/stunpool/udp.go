package stunpool

import (
	"net/netip"
	"time"

	"github.com/pion/stun/v4"
)

// ICE and measurement rounds share the same evidence, including small
// catalogs. Keep all configured endpoints when the catalog fits the limit.
func (p *Pool) ICEURLs(gen int) []*stun.URI {
	p.mu.Lock()
	defer p.mu.Unlock()
	urls, _ := p.selectUDP(max(gen-1, 0), maxActiveUDPSTUN)
	return urls
}

func (p *Pool) ObserveTargets() ([]*stun.URI, []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := maxObserveSTUN
	if len(p.udp) <= maxActiveUDPSTUN {
		limit = len(p.udp)
	}
	uris, ids := p.selectUDP(p.udpCursor, limit)
	if len(p.udp) > limit {
		p.udpCursor += limit
	}
	return uris, ids
}

func (p *Pool) selectUDP(rotate, limit int) ([]*stun.URI, []int) {
	now := time.Now()
	var order ranking
	for i, e := range p.udp {
		order.add(i, e.health, now)
	}
	order.order(rotate, func(i int) health { return p.udp[i].health })

	// Multiple ports on the same IP are useful as a fallback, but they
	// cannot contribute independent observations.
	used := make(map[netip.Addr]bool)
	var aliases []int
	ids := make([]int, 0, min(limit, len(p.udp)))
	for _, i := range order.ready {
		ip := p.udp[i].ip
		if ip.IsValid() && used[ip] {
			aliases = append(aliases, i)
			continue
		}
		used[ip] = true
		ids = append(ids, i)
		if len(ids) == limit {
			break
		}
	}
	for _, group := range [][]int{order.fresh, aliases, order.delayed} {
		ids = append(ids, group[:min(len(group), limit-len(ids))]...)
	}
	uris := make([]*stun.URI, len(ids))
	for i, id := range ids {
		uris[i] = p.udp[id].uri
	}
	return uris, ids
}

func (p *Pool) RecordUDP(idx int, ip netip.Addr, rtt time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	e := &p.udp[idx]
	if ip.IsValid() {
		e.ip = ip.Unmap()
	}
	e.record(time.Now(), rtt, ok)
}

func (p *Pool) HealthyUDP() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	ips := make(map[netip.Addr]bool)
	count := 0
	for i := range p.udp {
		e := &p.udp[i]
		if !e.ok || now.Before(e.backoffUntil) {
			continue
		}
		if e.ip.IsValid() {
			ips[e.ip] = true
		} else {
			count++
		}
	}
	return len(ips) + count
}
