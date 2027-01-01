package direct

import (
	"net"
	"net/netip"
	"time"

	"losute/internal/traversal"
)

// runPunchSpray runs the Symmetric/Sprayer (Controlled) role, opening up to
// punchSpraySockets UDP sockets and sending probes from each to remote.Addr:Port.
func (s *Session) runPunchSpray(
	p *peer, l *path, gen int,
	baseSock net.PacketConn, remote traversal.Offer,
	txAAD, rxAAD []byte, budget time.Duration, keepBaseOnMiss bool,
) (punchResult, bool) {
	pool := newPunchPool(p.pair, rxAAD)
	pool.add(baseSock)

	target := net.UDPAddrFromAddrPort(netip.AddrPortFrom(remote.Addr, remote.Port))
	probePkt := sealPunch(p.pair, txAAD, punchProbe, 0)
	_, _ = baseSock.WriteTo(probePkt, target)

	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	pace := time.NewTicker(6 * time.Millisecond)
	defer pace.Stop()
	wave2 := time.NewTimer(320 * time.Millisecond)
	defer wave2.Stop()
	wave3 := time.NewTimer(720 * time.Millisecond)
	defer wave3.Stop()

	waveCursor := -1

	openBatch := func(n int) {
		for range n {
			if len(pool.socks) >= punchSpraySockets {
				return
			}
			sock, err := s.observationSocket(false)
			if err != nil {
				return
			}
			pool.add(sock)
			_, _ = sock.WriteTo(probePkt, target)
		}
	}

	openBatch(16)

	for {
		select {
		case <-p.ctx.Done():
			pool.detach(-1, keepBaseOnMiss)
			return punchResult{}, false
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				pool.detach(-1, keepBaseOnMiss)
				return punchResult{}, false
			}
		case <-deadline.C:
			pool.detach(-1, keepBaseOnMiss)
			return punchResult{}, false
		case <-wave2.C:
			waveCursor = 0
		case <-wave3.C:
			waveCursor = 0
		case <-pace.C:
			if len(pool.socks) < punchSpraySockets {
				openBatch(16)
			} else if waveCursor >= 0 {
				for range 32 {
					if waveCursor >= len(pool.socks) {
						waveCursor = -1
						break
					}
					_, _ = pool.socks[waveCursor].WriteTo(probePkt, target)
					waveCursor++
				}
			}
		case ev := <-pool.events:
			if ev.from.Addr() != remote.Addr {
				continue
			}
			if res, ok := punchRespond(pool, p.pair, txAAD, rxAAD, ev, "birthday", "srflx"); ok {
				return res, true
			}
		}
	}
}
