package direct

import (
	"net"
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

	target := net.UDPAddrFromAddrPort(remote.Endpoint())
	probePkt := sealPunch(p.pair, txAAD, punchProbe, 0)
	_, _ = baseSock.WriteTo(probePkt, target)

	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	const openInterval = 12 * time.Millisecond
	const openBatch = 8
	pace := time.NewTicker(openInterval)
	defer pace.Stop()
	// The base and first batch send immediately. Leave a full 100 ms
	// after the last opening tick even in the shorter role-swap window.
	const lastOpen = (punchSpraySockets - 2) / openBatch * openInterval
	wave2 := time.NewTimer(max(budget*4/10, lastOpen+100*time.Millisecond))
	defer wave2.Stop()
	wave3 := time.NewTimer(budget * 7 / 10)
	defer wave3.Stop()

	waveCursor := -1
	openDone := !s.openPunchBatch(pool, target, probePkt, openBatch)

	for {
		select {
		case <-p.ctx.Done():
			return pool.miss(keepBaseOnMiss)
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				return pool.miss(keepBaseOnMiss)
			}
		case <-deadline.C:
			return pool.miss(keepBaseOnMiss)
		case <-wave2.C:
			waveCursor = 0
		case <-wave3.C:
			waveCursor = 0
		case <-pace.C:
			if !openDone {
				openDone = !s.openPunchBatch(pool, target, probePkt, openBatch)
			} else if waveCursor >= 0 {
				for range 16 {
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
			if res, ok := pool.respond(txAAD, ev, "birthday", "srflx"); ok {
				return res, true
			}
		}
	}
}

func (s *Session) openPunchBatch(pool *punchPool, target *net.UDPAddr, probePkt []byte, n int) bool {
	for range n {
		if len(pool.socks) >= punchSpraySockets {
			return false
		}
		sock, err := s.observationSocket(false)
		if err != nil {
			return false
		}
		pool.add(sock)
		_, _ = sock.WriteTo(probePkt, target)
	}
	return len(pool.socks) < punchSpraySockets
}
