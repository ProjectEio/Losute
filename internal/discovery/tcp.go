package discovery

import (
	"sort"
	"time"
)

func (p *Pool) TCPCandidates(gen int, exclude string, limit int) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := time.Now()
	var healthy, untried, backedOff []int
	for i := range p.tcp {
		e := &p.tcp[i]
		if e.addr == exclude {
			continue
		}
		switch {
		case e.ok && !now.Before(e.backoffUntil):
			healthy = append(healthy, i)
		case !e.ok && !now.Before(e.backoffUntil):
			untried = append(untried, i)
		default:
			backedOff = append(backedOff, i)
		}
	}
	sort.Slice(healthy, func(i, j int) bool { return p.tcp[healthy[i]].rtt < p.tcp[healthy[j]].rtt })
	sort.Slice(backedOff, func(i, j int) bool {
		return p.tcp[backedOff[i]].backoffUntil.Before(p.tcp[backedOff[j]].backoffUntil)
	})

	rotate := max(gen-1, 0)
	out := make([]string, 0, min(limit, len(p.tcp)))
	appendFrom := func(list []int, start int) {
		for off := range len(list) {
			if len(out) >= limit {
				return
			}
			out = append(out, p.tcp[list[(start+off)%len(list)]].addr)
		}
	}
	if len(healthy) > 0 {
		appendFrom(healthy, rotate%len(healthy))
	}
	if len(untried) > 0 {
		appendFrom(untried, (p.tcpCursor+rotate)%len(untried))
	}
	appendFrom(backedOff, 0)
	return out
}

func (p *Pool) RecordTCP(addr string, rtt time.Duration, ok bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	idx, found := p.tcpIndex[addr]
	if !found {
		return
	}
	e := &p.tcp[idx]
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
	p.tcpCursor++
}
