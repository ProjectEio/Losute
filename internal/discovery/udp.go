package discovery

import (
	"net/netip"
	"sort"
	"time"

	"github.com/pion/stun/v4"
)

// ICEURLs returns all endpoints for small lists, or a bounded healthy
// distinct-IP subset for large pools.
func (p *Pool) ICEURLs(gen int) []*stun.URI {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.udp) <= maxActiveUDPSTUN {
		out := make([]*stun.URI, len(p.udp))
		for i := range p.udp {
			out[i] = p.udp[i].uri
		}
		return out
	}
	idxs := p.pickUDP(time.Now(), max(gen-1, 0), maxActiveUDPSTUN, false)
	out := make([]*stun.URI, len(idxs))
	for i, idx := range idxs {
		out[i] = p.udp[idx].uri
	}
	return out
}

func (p *Pool) ObserveTargets() ([]*stun.URI, []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.udp) <= maxActiveUDPSTUN {
		uris := make([]*stun.URI, len(p.udp))
		idxs := make([]int, len(p.udp))
		for i := range p.udp {
			uris[i], idxs[i] = p.udp[i].uri, i
		}
		return uris, idxs
	}
	idxs := p.pickUDP(time.Now(), p.udpCursor, maxObserveSTUN, true)
	uris := make([]*stun.URI, len(idxs))
	for i, idx := range idxs {
		uris[i] = p.udp[idx].uri
	}
	return uris, idxs
}

func (p *Pool) pickUDP(now time.Time, rotate, limit int, advance bool) []int {
	var healthy, untried, backedOff []int
	for i := range p.udp {
		e := &p.udp[i]
		switch {
		case e.ok && !now.Before(e.backoffUntil):
			healthy = append(healthy, i)
		case !e.ok && !now.Before(e.backoffUntil):
			untried = append(untried, i)
		default:
			backedOff = append(backedOff, i)
		}
	}
	sort.Slice(healthy, func(i, j int) bool { return p.udp[healthy[i]].rtt < p.udp[healthy[j]].rtt })
	sort.Slice(backedOff, func(i, j int) bool {
		return p.udp[backedOff[i]].backoffUntil.Before(p.udp[backedOff[j]].backoffUntil)
	})

	picked := make([]int, 0, limit)
	usedIdx := make(map[int]bool, limit)
	usedIP := make(map[netip.Addr]bool, limit)
	add := func(idx int, distinctIP bool) {
		if len(picked) >= limit || usedIdx[idx] {
			return
		}
		ip := p.udp[idx].ip
		if distinctIP && ip.IsValid() && usedIP[ip] {
			return
		}
		usedIdx[idx] = true
		if ip.IsValid() {
			usedIP[ip] = true
		}
		picked = append(picked, idx)
	}

	if n := len(healthy); n > 0 {
		for off := range n {
			add(healthy[(rotate+off)%n], true)
		}
	}
	if n := len(untried); len(picked) < limit && n > 0 {
		start := (rotate * limit) % n
		for off := range n {
			add(untried[(start+off)%n], false)
		}
		if advance {
			p.udpCursor++
		}
	}
	for _, idx := range healthy {
		add(idx, false)
	}
	for _, idx := range backedOff {
		add(idx, false)
	}
	return picked
}

func (p *Pool) RecordUDP(idx int, ip netip.Addr, rtt time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if idx < 0 || idx >= len(p.udp) {
		return
	}
	e := &p.udp[idx]
	if ip.IsGlobalUnicast() {
		e.ip = ip
	}
	if ok {
		e.ok, e.failures, e.backoffUntil = true, 0, time.Time{}
		if rtt > 0 {
			if e.rtt == 0 {
				e.rtt = rtt
			} else {
				e.rtt = (e.rtt*3 + rtt) / 4
			}
		}
		return
	}
	e.ok = false
	e.failures++
	e.backoffUntil = time.Now().Add(min(stunBaseBackoff<<min(e.failures-1, 6), stunMaxBackoff))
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
