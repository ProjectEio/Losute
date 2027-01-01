package direct

import (
	"net"
	"net/netip"
	"time"

	"losute/internal/traversal"
)

// For an irregular mapping we have no reliable next port. Retain the
// original binding, and diversify local source sockets only. Every outbound
// request goes to the single endpoint in this generation's paired offer.
func (s *Session) retryEndpoint(p *peer, l *path, gen int, base net.PacketConn, remote traversal.Offer, tx, rx []byte, stable bool) (punchResult, bool) {
	const maxSockets = 48
	plan := s.plan.Load()
	if p.ctx.Err() != nil || plan.Context.Err() != nil || s.genSuperseded(l, gen) {
		return punchResult{}, false
	}
	pool := newPunchPool(p.pair, rx)
	pool.add(base)
	target := net.UDPAddrFromAddrPort(netip.AddrPortFrom(remote.Addr, remote.Port))
	probe := sealPunch(p.pair, tx, punchProbe, 0)
	nominate := s.id < p.ID
	nom := punchNominator{pool: pool, pair: p.pair, txAAD: tx}
	defer nom.stop()
	timer := time.NewTimer(2100 * time.Millisecond)
	defer timer.Stop()
	pace := time.NewTicker(32 * time.Millisecond)
	defer pace.Stop()
	_, _ = base.WriteTo(probe, target)
	// Give the mapped pair a head start. Keep a single socket when the
	// observations agree on a stable endpoint at both ends.
	tick := 0
	for {
		select {
		case <-p.ctx.Done():
			return pool.miss(false)
		case <-plan.Context.Done():
			return pool.miss(false)
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				return pool.miss(false)
			}
		case <-timer.C:
			return pool.miss(false)
		case <-pace.C:
			if nom.nominated {
				continue
			}
			tick++
			if tick%8 == 0 {
				_, _ = base.WriteTo(probe, target)
			}
			if stable || tick < 5 || len(pool.socks) >= maxSockets {
				continue
			}
			if sock, err := s.observationSocket(false); err == nil {
				pool.add(sock)
				_, _ = sock.WriteTo(probe, target)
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
