package stunpool

import "time"

func (p *Pool) tcpServers(gen int, exclude string, limit int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var order ranking
	for i, e := range p.tcp {
		if e.addr != exclude {
			order.add(i, e.health, now)
		}
	}
	order.order(p.tcpCursor+max(gen-1, 0), func(i int) health { return p.tcp[i].health })
	out := make([]string, 0, min(limit, len(p.tcp)))
	for _, group := range [][]int{order.ready, order.fresh, order.delayed} {
		for _, i := range group {
			if len(out) == limit {
				return out
			}
			out = append(out, p.tcp[i].addr)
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
	if !ok {
		p.tcpCursor++
	}
}
