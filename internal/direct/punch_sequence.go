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

	ops := sequenceOps(remote, ascending, len(pool.socks))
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
			return pool.miss(false)
		case <-l.changed:
			if s.genSuperseded(l, gen) {
				return pool.miss(false)
			}
		case <-deadline.C:
			return pool.miss(false)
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
			if res, ok := nom.paired(ev, ascending, deadline, 600*time.Millisecond, "predicted"); ok {
				return res, true
			}
		}
	}
}

type sendOp struct {
	sock int
	port uint16
}

func sequenceOps(remote traversal.Offer, ascending bool, sockets int) []sendOp {
	var ops []sendOp
	if ascending {
		targets := seqDiagonalTargets(remote.Port, int(remote.Delta), true, punchSeqDiagA)
		ops = make([]sendOp, 0, len(targets)*sockets)
		for sockIdx := range sockets {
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
	return ops
}
