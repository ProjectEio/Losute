package direct

import (
	"net"
	"time"

	"losute/internal/traversal"
)

// runPunchSeqDiag runs the two-pass opposite-slope diagonal punch for
// Symmetric-Seq <-> Symmetric-Seq peers. Side A (ascending, nominator) uses
// two sockets of odd length W=95 to cover both parities; Side B (descending)
// uses one socket of length 160.
func (s *Session) runPunchSeqDiag(
	p *peer, l *path, gen int,
	baseSock net.PacketConn, remote traversal.Offer,
	txAAD, rxAAD []byte, ascending bool,
) (punchResult, bool) {
	pool := newPunchPool(p.pair, rxAAD)
	pool.add(baseSock)
	if ascending {
		if sock2, err := s.observationSocket(false); err == nil {
			pool.add(sock2)
		}
	}

	type sendOp struct {
		sock int
		port uint16
	}
	var ops []sendOp
	if ascending {
		targets := seqDiagonalTargets(remote.Port, int(remote.Delta), true, punchSeqDiagA)
		ops = make([]sendOp, 0, len(targets)*len(pool.socks))
		for sockIdx := range pool.socks {
			for _, port := range targets {
				ops = append(ops, sendOp{sock: sockIdx, port: port})
			}
		}
	} else {
		targets := seqDiagonalTargets(remote.Port, int(remote.Delta), false, punchSeqDiagB)
		ops = make([]sendOp, 0, len(targets))
		for _, port := range targets {
			ops = append(ops, sendOp{sock: 0, port: port})
		}
	}

	probePkt := sealPunch(p.pair, txAAD, punchProbe, 0)
	ip := net.IP(remote.Addr.AsSlice())
	cursor := 0
	sendBatch := func(n int) {
		for range n {
			if cursor >= len(ops) {
				return
			}
			op := ops[cursor]
			cursor++
			_, _ = pool.socks[op.sock].WriteTo(probePkt, &net.UDPAddr{IP: ip, Port: int(op.port)})
		}
	}

	deadline := time.NewTimer(900 * time.Millisecond)
	defer deadline.Stop()
	pace := time.NewTicker(8 * time.Millisecond)
	defer pace.Stop()
	resend := time.NewTimer(320 * time.Millisecond)
	defer resend.Stop()

	nom := punchNominator{pool: pool, pair: p.pair, txAAD: txAAD}
	defer nom.stop()

	sendBatch(20)

	for {
		select {
		case <-p.ctx.Done():
			pool.detach(-1, false)
			return punchResult{}, false
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				pool.detach(-1, false)
				return punchResult{}, false
			}
		case <-deadline.C:
			pool.detach(-1, false)
			return punchResult{}, false
		case <-resend.C:
			if !nom.nominated {
				cursor = 0
			}
		case <-pace.C:
			if !nom.nominated {
				sendBatch(20)
			}
		case <-nom.nomCh:
			nom.resend()
		case ev := <-pool.events:
			if ev.from.Addr() != remote.Addr {
				continue
			}
			if ascending {
				if winner, winAddr, winUA, rtt, ok := nom.handle(ev, deadline, 600*time.Millisecond); ok {
					return punchResult{
						conn:       &directUDPConn{conn: winner, remote: winAddr, remoteUA: winUA},
						rttMS:      rtt,
						localType:  "predicted",
						remoteType: "predicted",
					}, true
				}
			} else if res, ok := punchRespond(pool, p.pair, txAAD, rxAAD, ev, "predicted", "predicted"); ok {
				return res, true
			}
		}
	}
}
