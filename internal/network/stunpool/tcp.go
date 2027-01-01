package stunpool

import "time"

func (p *Pool) tcpServers(gen int, exclude string, limit int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	order := &p.tcpRank
	order.refresh(time.Now(), len(p.tcp), func(i int) *health { return &p.tcp[i].health })
	first, last := order.rotated(p.tcpCursor + max(gen-1, 0))
	out := make([]string, 0, min(limit, len(p.tcp)))
	for _, group := range [][]int{order.ready, first, last, order.delayed} {
		for _, i := range group {
			if len(out) == limit {
				return out
			}
			if addr := p.tcp[i].addr; addr != exclude {
				out = append(out, addr)
			}
		}
	}
	return out
}

func (p *Pool) RecordTCP(addr string, rtt time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	idx, found := p.tcpIndex[addr]
	if !found {
		return
	}
	p.tcp[idx].record(time.Now(), rtt, ok)
	p.tcpRank.valid = false
	if !ok {
		p.tcpCursor++
	}
}
