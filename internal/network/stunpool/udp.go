package stunpool

import (
	"net/netip"
	"slices"
	"time"

	"github.com/pion/stun/v4"
)

// ICE and measurement rounds share the same evidence, including small
// catalogs. Keep all configured endpoints when the catalog fits the limit.
func (p *Pool) ICEURLs(gen int) []*stun.URI {
	p.mu.Lock()
	defer p.mu.Unlock()
	var ids [maxActiveUDPSTUN]int
	urls, _ := p.selectUDP(max(gen-1, 0), ids[:0])
	return urls
}

func (p *Pool) ObserveTargets() ([]*stun.URI, []int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	limit := maxObserveSTUN
	if len(p.udp) <= maxActiveUDPSTUN {
		limit = len(p.udp)
	}
	uris, ids := p.selectUDP(p.udpCursor, make([]int, 0, limit))
	if len(p.udp) > limit {
		p.udpCursor += limit
	}
	return uris, ids
}

func (p *Pool) selectUDP(rotate int, ids []int) ([]*stun.URI, []int) {
	order := &p.udpRank
	order.refresh(time.Now(), len(p.udp), func(i int) *health { return &p.udp[i].health })

	// Only a small number of independent server IPs are needed. Leave
	// aliases behind unmeasured servers when the pool has few good replies.
	var used [maxActiveUDPSTUN]netip.Addr
	var aliases [maxActiveUDPSTUN]int
	n := 0
	for _, i := range order.ready {
		ip := p.udp[i].ip
		if ip.IsValid() && slices.Contains(used[:len(ids)], ip) {
			if n < cap(ids) {
				aliases[n] = i
				n++
			}
			continue
		}
		used[len(ids)] = ip
		ids = append(ids, i)
		if len(ids) == cap(ids) {
			break
		}
	}
	first, last := order.rotated(rotate)
	for _, group := range [][]int{first, last, aliases[:n], order.delayed} {
		ids = append(ids, group[:min(len(group), cap(ids)-len(ids))]...)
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
	p.recordUDPLocked(time.Now(), idx, ip, rtt, ok)
}

func (p *Pool) recordUDPLocked(now time.Time, idx int, ip netip.Addr, rtt time.Duration, ok bool) {
	e := &p.udp[idx]
	if ip.IsValid() {
		e.ip = ip.Unmap()
	}
	e.record(now, rtt, ok)
	p.udpRank.valid = false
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
