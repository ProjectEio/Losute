package direct

import (
	"net"
	"slices"
	"time"

	"losute/internal/traversal"
)

// runPunchScan runs the Cone/Scanner (Nominator) role on baseSock, probing
// sequential predictions first and then birthday-paradox random ports.
func (s *Session) runPunchScan(
	p *peer, l *path, gen int,
	baseSock net.PacketConn, remote traversal.Offer,
	txAAD, rxAAD []byte, totalTargets int, budget time.Duration, keepBaseOnMiss bool,
) (punchResult, bool) {
	ports, seqCount := predictPorts(remote.Port, int(remote.Delta), totalTargets, punchSpraySockets/2, randomUint64())

	pool := newPunchPool(p.pair, rxAAD)
	pool.add(baseSock)

	probePkt := sealPunch(p.pair, txAAD, punchProbe, 0)
	ip := net.IP(remote.Addr.AsSlice())
	cursor := 0
	sendBatch := func(n int) {
		for range n {
			if cursor >= len(ports) {
				return
			}
			dst := &net.UDPAddr{IP: ip, Port: int(ports[cursor])}
			cursor++
			_, _ = baseSock.WriteTo(probePkt, dst)
		}
	}

	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	pace := time.NewTicker(10 * time.Millisecond)
	defer pace.Stop()
	reprobeSeq := time.NewTimer(260 * time.Millisecond)
	defer reprobeSeq.Stop()

	nom := punchNominator{pool: pool, pair: p.pair, txAAD: txAAD}
	defer nom.stop()

	sendBatch(24)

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
		case <-pace.C:
			if !nom.nominated {
				sendBatch(24)
			}
		case <-reprobeSeq.C:
			if !nom.nominated {
				for _, port := range ports[:seqCount] {
					_, _ = baseSock.WriteTo(probePkt, &net.UDPAddr{IP: ip, Port: int(port)})
				}
			}
		case <-nom.nomCh:
			nom.resend()
		case ev := <-pool.events:
			if ev.from.Addr() != remote.Addr {
				continue
			}
			if winner, winAddr, winUA, rtt, ok := nom.handle(ev, deadline, 650*time.Millisecond); ok {
				remoteType := "birthday"
				if slices.Contains(ports[:seqCount], winAddr.Port()) {
					remoteType = "predicted"
				}
				return punchResult{
					conn:       &directUDPConn{conn: winner, remote: winAddr, remoteUA: winUA},
					rttMS:      rtt,
					localType:  "srflx",
					remoteType: remoteType,
				}, true
			}
		}
	}
}
