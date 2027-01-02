package direct

import (
	"net"
	"slices"
	"time"

	"losute/internal/traversal"
)

const (
	punchBatchSize     = 12
	punchBatchInterval = 10 * time.Millisecond
)

// Both passes use the same room peer, socket, generation and candidate list.
// Keep the first pass fast, then replay it once in the second half of the
// original budget. Never catch up a delayed batch with a burst.
func (s *Session) runPunchScan(
	p *peer, l *path, gen int,
	baseSock net.PacketConn, remote traversal.Offer,
	txAAD, rxAAD []byte, totalTargets int, budget time.Duration, keepBaseOnMiss bool,
) (punchResult, bool) {
	ports, seqCount := predictPorts(remote.Port, int(remote.Delta), totalTargets, punchSpraySockets/2, gen)

	pool := newPunchPool(p.pair, rxAAD)
	pool.add(baseSock)

	probePkt := sealPunch(p.pair, txAAD, punchProbe, 0)
	ip := net.IP(remote.Addr.AsSlice())
	pending := ports
	start := time.Now()
	retryAt := start.Add(budget / 2)
	end := start.Add(budget)
	deadline := time.NewTimer(budget)
	defer deadline.Stop()
	pace := time.NewTimer(0)
	defer pace.Stop()

	nom := punchNominator{pool: pool, pair: p.pair, txAAD: txAAD, fixedWindow: totalTargets == punchHalfTargets}
	defer nom.stop()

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
		case <-pace.C:
			if p.ctx.Err() != nil || s.genSuperseded(l, gen) || !time.Now().Before(end) {
				return pool.miss(keepBaseOnMiss)
			}
			n := min(punchBatchSize, len(pending))
			for _, port := range pending[:n] {
				_, _ = baseSock.WriteTo(probePkt, &net.UDPAddr{IP: ip, Port: int(port)})
			}
			pending = pending[n:]
			if len(pending) > 0 {
				pace.Reset(punchBatchInterval)
			} else if !retryAt.IsZero() {
				pending = ports
				pace.Reset(max(punchBatchInterval, time.Until(retryAt)))
				retryAt = time.Time{}
			}
		case <-nom.nomCh:
			nom.resend()
		case ev := <-pool.events:
			if ev.from.Addr() != remote.Addr {
				continue
			}
			result, ok := nom.handle(ev, deadline, 650*time.Millisecond)
			if nom.nominated {
				pace.Stop()
			}
			if !ok {
				continue
			}
			result.localType, result.remoteType = "srflx", "birthday"
			if slices.Contains(ports[:seqCount], result.conn.remote.Port()) {
				result.remoteType = "predicted"
			}
			return result, true
		}
	}
}
