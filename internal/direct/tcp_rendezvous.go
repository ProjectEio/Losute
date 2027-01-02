package direct

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"losute/internal/tcpopen"
	"losute/internal/traversal"
)

// Hold at most two STUN allocations at a time. Drop both the slot and the
// discovery connection before handing the peer socket to the long-lived path.
func (s *Session) openTCP4(p *peer, l *path, gen int, localUser, remoteUser string) (tcpOpenResult, string) {
	var none tcpOpenResult
	release, ok := s.acquireSlot(p, l, gen, s.tcpSlots)
	if !ok {
		if p.ctx.Err() != nil {
			return none, "closed"
		}
		return none, "restart"
	}
	defer release()
	s.mu.Lock()
	if l.remote.Generation != gen || s.obsolete(l, gen) {
		s.mu.Unlock()
		return none, "restart"
	}
	l.ice.State = "tcp-discovery"
	s.fastUntil = time.Now().Add(7 * time.Second)
	s.wake.send()
	s.mu.Unlock()

	plan, ctx, cancel := s.startSetup(p, l, gen)
	defer cancel()
	measurement := plan.IPv4.MeasureTCP(ctx, false, gen, publicTCP)
	b := measurement.Binding
	if b == nil && ctx.Err() != nil {
		return none, "restart"
	}
	if b == nil {
		s.setPunchError(l, gen, "stun-error")
		return none, "tcp-no-map"
	}
	defer func() { _ = b.Close() }()
	if ctx.Err() != nil {
		return none, "restart"
	}
	s.mu.Lock()
	if s.plan.Load() != plan || l.remote.Generation != gen || s.obsolete(l, gen) {
		s.mu.Unlock()
		return none, "restart"
	}
	localPunch := traversal.FromObservation(measurement.Latest, measurement.View, s.networkView.TCP4)
	l.ice.observeLocal(localPunch, measurement.View.Pattern)
	s.mu.Unlock()
	remotePunch, state := s.exchangeTCP4(p, l, gen, localPunch)
	if state != "" {
		return none, state
	}

	verify, take := s.tcpVerifier(p, l.ice.Network, gen, localUser, remoteUser)
	attempt := tcp4Attempt{
		binding: b, localPunch: localPunch, remotePunch: remotePunch,
		peerEP: netip.AddrPortFrom(remotePunch.Addr, remotePunch.Port),
		verify: verify, take: take,
	}
	steps := traversal.Plan(localPunch, remotePunch, s.id < p.ID)
	for i, step := range steps {
		if ctx.Err() != nil || !s.startPunchPhase(l, gen, remotePunch, step) {
			return none, "restart"
		}
		res, err := attempt.run(ctx, gen, step, len(steps) > 1)
		if res.stream != nil {
			return res, ""
		}
		if errors.Is(err, errTCPProof) || i+1 == len(steps) {
			return none, tcpFailure(err)
		}
	}
	return none, "tcp-no-peer"
}

// An attempt owns one immutable pair of offers. Its verifier and result
// lookup share the same generation and are discarded together.
type tcp4Attempt struct {
	binding                 *tcpopen.Binding
	localPunch, remotePunch traversal.Offer
	peerEP                  netip.AddrPort
	verify                  tcpopen.Verify
	take                    func(*net.TCPConn, string, string) tcpOpenResult
}

func (a *tcp4Attempt) run(ctx context.Context, gen int, step traversal.Strategy, singleSample bool) (tcpOpenResult, error) {
	budget, targets, sockets := 6*time.Second, tcpScanTargets, tcpSpraySockets
	if singleSample {
		budget, targets, sockets = 2600*time.Millisecond, tcpHalfTargets, tcpHalfSpray
		if step == traversal.Endpoint {
			budget = 1800 * time.Millisecond
		}
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()

	switch step {
	case traversal.Endpoint:
		c, err := a.binding.Dial(ctx, a.peerEP, a.verify)
		return a.take(c, "so", "so"), err
	case traversal.Scan:
		return a.runScan(ctx, targets, gen)
	case traversal.Spray:
		c, err := tcpopen.Spray(ctx, a.peerEP, sockets, a.verify)
		localType := "birthday"
		if a.localPunch.Delta != 0 {
			localType = "predicted"
		}
		return a.take(c, localType, "so"), err
	case traversal.SeqAsc, traversal.SeqDesc:
		c, err := tcpopen.DialSeq(ctx, buildTCPSeqTargets(a.remotePunch, step == traversal.SeqAsc), a.verify)
		return a.take(c, "predicted", "predicted"), err
	}
	return tcpOpenResult{}, errors.New("invalid TCP strategy")
}

func (a *tcp4Attempt) runScan(ctx context.Context, total, gen int) (tcpOpenResult, error) {
	stride := 0
	if total == tcpScanTargets {
		stride = tcpSpraySockets
	}
	ports, seqCount := predictPorts(a.remotePunch.Port, int(a.remotePunch.Delta), total, stride, gen)
	c, err := a.binding.Scan(ctx, a.remotePunch.Addr, ports, a.verify)
	remoteType := "birthday"
	if c != nil {
		if ra, ok := c.RemoteAddr().(*net.TCPAddr); ok && slices.Contains(ports[:seqCount], uint16(ra.Port)) {
			remoteType = "predicted"
		}
	}
	return a.take(c, "so", remoteType), err
}
