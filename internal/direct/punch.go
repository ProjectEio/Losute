package direct

import (
	"encoding/binary"
	"net"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/network/stunpool"
	"losute/internal/traversal"
)

const (
	punchProbe    byte = 1
	punchAck      byte = 2
	punchNominate byte = 3
	punchConfirm  byte = 4
)

const (
	punchSpraySockets = 256
	punchScanTargets  = 1024
	punchHalfTargets  = 512
	punchScanWindow   = 2200 * time.Millisecond
	// Keep the single-sample plan within its original 2700 ms budget.
	punchEndpointWindow = 500 * time.Millisecond
	punchHalfWindow     = punchScanWindow / 2
	punchSeqDiagA       = 95
	punchSeqDiagB       = 160
	punchConcurrency    = 2
)

type punchResult struct {
	conn       *directUDPConn
	rttMS      float64
	localType  string
	remoteType string
}

// birthdayPunch coordinates a synchronized birthday-paradox or sequential
// port-prediction UDP4 hole punch after standard ICE exhausts.
func (s *Session) birthdayPunch(p *peer, l *path, gen int, start time.Time) string {
	release, ok := s.acquireSlot(p, l, gen, s.punchSem)
	if !ok {
		if p.ctx.Err() != nil {
			return "closed"
		}
		return "restart"
	}
	defer release()

	baseSock, err := s.observationSocket(false)
	if err != nil {
		s.setPunchError(l, gen, "sock-error")
		return "exhausted"
	}
	keepBase := false
	defer func() {
		if !keepBase {
			_ = baseSock.Close()
		}
	}()

	plan, ctx, cancel := s.startSetup(p, l, gen)
	measurement, err := plan.IPv4.MeasureUDP(ctx, s.opts.iceNet, false, baseSock, stunpool.Observation{})
	cancel()
	if p.ctx.Err() != nil || plan.Context.Err() != nil {
		return "restart"
	}
	if err != nil || !measurement.Latest.IsValid() {
		s.failedObservation(l, gen, measurement.View)
		return "exhausted"
	}

	localPunch, remotePunch, state := s.exchangePunch(p, l, gen, ice.NetworkTypeUDP4, measurement.Latest, measurement.View)
	if state != "" {
		return state
	}

	steps := traversal.Plan(localPunch, remotePunch, s.id < p.ID)
	res, hit := s.runPunchPlan(p, l, gen, baseSock, remotePunch, steps)
	if !hit {
		if p.ctx.Err() != nil {
			return "closed"
		}
		if s.genSuperseded(l, gen) {
			return "restart"
		}
		return "exhausted"
	}

	keepBase = true
	release()
	defer func() { _ = res.conn.Close() }()
	return s.activatePath(p, l, ice.NetworkTypeUDP4, gen, start, res.conn, res.rttMS, res.localType, res.remoteType)
}

func (s *Session) runPunchPlan(p *peer, l *path, gen int, base net.PacketConn, remote traversal.Offer, steps []traversal.Strategy) (punchResult, bool) {
	endpointBudget, budget, targets := 2100*time.Millisecond, punchScanWindow, punchScanTargets
	if len(steps) > 1 {
		endpointBudget, budget, targets = punchEndpointWindow, punchHalfWindow, punchHalfTargets
	}

	for i, step := range steps {
		if p.ctx.Err() != nil || !s.startPunchPhase(l, gen, remote, step) {
			break
		}
		// The socket survives a phase change. Bind each handshake to its
		// phase so a late probe cannot nominate the previous role's socket.
		var epoch [9]byte
		binary.BigEndian.PutUint64(epoch[:], uint64(gen))
		epoch[8] = byte(i)
		tx := append([]byte("punch:"+s.id+p.ID+l.ice.Network), epoch[:]...)
		rx := append([]byte("punch:"+p.ID+s.id+l.ice.Network), epoch[:]...)
		keep := i+1 < len(steps)
		var res punchResult
		var hit bool
		switch step {
		case traversal.Endpoint:
			res, hit = s.punchEndpoint(p, l, gen, base, remote, tx, rx, endpointBudget, keep)
		case traversal.Scan:
			res, hit = s.runPunchScan(p, l, gen, base, remote, tx, rx, targets, budget, keep)
		case traversal.Spray:
			res, hit = s.runPunchSpray(p, l, gen, base, remote, tx, rx, budget, keep)
		case traversal.SeqAsc, traversal.SeqDesc:
			res, hit = s.runPunchSeqDiag(p, l, gen, base, remote, tx, rx, step == traversal.SeqAsc)
		}
		if hit {
			return res, true
		}
	}
	return punchResult{}, false
}

func (s *Session) genSuperseded(l *path, gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.obsolete(l, gen)
}

func (s *Session) setPunchError(l *path, gen int, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.obsolete(l, gen) {
		l.ice.PunchError = reason
	}
}

func (s *Session) startPunchPhase(l *path, gen int, remote traversal.Offer, step traversal.Strategy) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.obsolete(l, gen) || l.remote.Generation != gen {
		return false
	}
	l.ice.RemoteMode, l.ice.RemoteDelta = remote.Mode.String(), remote.Delta
	l.ice.Strategy = step
	return true
}
