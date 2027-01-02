package direct

import (
	"net"
	"net/netip"
	"time"

	"losute/internal/traversal"
)

// Use only the original binding and the peer's exchanged endpoint.
func (s *Session) punchEndpoint(p *peer, l *path, gen int, base net.PacketConn, remote traversal.Offer, tx, rx []byte, budget time.Duration, keep bool) (punchResult, bool) {
	pool := newPunchPool(p.pair, rx)
	pool.add(base)
	target := net.UDPAddrFromAddrPort(netip.AddrPortFrom(remote.Addr, remote.Port))
	probe := sealPunch(p.pair, tx, punchProbe, 0)
	nominate := s.id < p.ID
	nom := punchNominator{pool: pool, pair: p.pair, txAAD: tx}
	defer nom.stop()
	timer := time.NewTimer(budget)
	defer timer.Stop()
	pace := time.NewTicker(256 * time.Millisecond)
	defer pace.Stop()
	_, _ = base.WriteTo(probe, target)
	for {
		select {
		case <-p.ctx.Done():
			return pool.miss(false)
		case <-l.plan.Context.Done():
			return pool.miss(false)
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				return pool.miss(false)
			}
		case <-timer.C:
			return pool.miss(keep)
		case <-pace.C:
			if !nom.nominated {
				_, _ = base.WriteTo(probe, target)
			}
		case <-nom.nomCh:
			nom.resend()
		case ev := <-pool.events:
			// Events have already passed the per-pair, per-generation AEAD check.
			if ev.from.Addr() != remote.Addr {
				continue
			}
			if res, ok := nom.paired(ev, nominate, timer, 650*time.Millisecond, "paired"); ok {
				return res, true
			}
		}
	}
}
