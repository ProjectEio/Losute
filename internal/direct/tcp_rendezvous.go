package direct

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"slices"
	"time"

	"losute/internal/direct/wire"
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
		s.setPunchDiag(l, gen, PunchView{Local: localNATMode(measurement.View, traversal.Offer{}), Strategy: "stun-error"})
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
	s.mu.Unlock()
	localMode := localNATMode(measurement.View, localPunch)
	s.setPunchDiag(l, gen, PunchView{Local: localMode})
	remotePunch, state, reason := s.exchangeTCP4(p, l, gen, localPunch)
	if state != "" {
		if reason != "" {
			diag := PunchView{Local: localMode, Strategy: reason}
			if remotePunch.Valid() {
				diag.Remote = offerNATMode(remotePunch)
			}
			s.setPunchDiag(l, gen, diag)
		}
		return none, state
	}

	verify, take := s.tcpVerifier(p, l.ice.Network, gen, localUser, remoteUser)
	attempt := tcp4Attempt{
		binding: b, localPunch: localPunch, remotePunch: remotePunch,
		peerEP: netip.AddrPortFrom(remotePunch.Addr, remotePunch.Port),
		first:  s.id < p.ID, verify: verify, take: take,
	}
	strategy := traversal.ChooseTCP(localPunch, remotePunch, attempt.first)
	s.setPunchDiag(l, gen, PunchView{Local: localMode, Remote: offerNATMode(remotePunch), Strategy: strategy.String()})
	res, err := attempt.run(ctx, strategy, func() { s.markRetry(l, gen) })
	if res.stream != nil {
		return res, ""
	}
	return none, tcpFailure(err)
}

// An attempt owns one immutable pair of offers. Its verifier and result
// lookup share the same generation and are discarded together.
type tcp4Attempt struct {
	binding                 *tcpopen.Binding
	localPunch, remotePunch traversal.Offer
	peerEP                  netip.AddrPort
	first                   bool
	verify                  tcpopen.Verify
	take                    func(*net.TCPConn, string, string) tcpOpenResult
}

func (a *tcp4Attempt) run(ctx context.Context, strategy traversal.TCPStrategy, markRetry func()) (tcpOpenResult, error) {
	var res tcpOpenResult
	var err error
	switch strategy {
	case traversal.TCPDirect:
		res, err = a.runDirect(ctx, 6*time.Second)
	case traversal.TCPRetryEndpoint:
		res, err = a.runDirect(ctx, 3200*time.Millisecond)
		if res.stream == nil && ctx.Err() == nil && !errors.Is(err, errTCPProof) {
			markRetry()
			fallback, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
			c, retryErr := tcpopen.RetryEndpoint(fallback, a.peerEP, a.verify)
			stop()
			res = a.take(c, "paired", "paired")
			if err == nil || !errors.Is(retryErr, context.DeadlineExceeded) {
				err = retryErr
			}
		}
	case traversal.TCPScan:
		res, err = a.runScan(ctx, tcpScanTargets, 6*time.Second)
	case traversal.TCPSpray:
		res, err = a.runSpray(ctx, tcpSpraySockets, 6*time.Second)
	case traversal.TCPSeqDiagAsc, traversal.TCPSeqDiagDesc:
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		c, derr := tcpopen.DialSeq(ctx, buildTCPSeqTargets(a.remotePunch, strategy == traversal.TCPSeqDiagAsc), a.verify)
		cancel()
		res, err = a.take(c, "predicted", "predicted"), derr
	case traversal.TCPDirectThenScan:
		if res, err = a.runDirect(ctx, 1600*time.Millisecond); res.stream == nil && ctx.Err() == nil {
			res, err = a.runScan(ctx, tcpScanTargets, 4500*time.Millisecond)
		}
	case traversal.TCPDirectThenSpray:
		if res, err = a.runDirect(ctx, 1600*time.Millisecond); res.stream == nil && ctx.Err() == nil {
			res, err = a.runSpray(ctx, tcpSpraySockets, 4500*time.Millisecond)
		}
	case traversal.TCPFallbackBoth:
		if res, err = a.runDirect(ctx, 1800*time.Millisecond); res.stream == nil && ctx.Err() == nil {
			scanFirst := a.first
			for pass := range 2 {
				if (pass == 0) == scanFirst {
					res, err = a.runScan(ctx, tcpHalfTargets, 2600*time.Millisecond)
				} else {
					res, err = a.runSpray(ctx, tcpHalfSpray, 2600*time.Millisecond)
				}
				if res.stream != nil || ctx.Err() != nil {
					break
				}
			}
		}
	}
	return res, err
}

func (a *tcp4Attempt) runDirect(ctx context.Context, budget time.Duration) (tcpOpenResult, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	c, err := a.binding.Dial(ctx, a.peerEP, a.verify)
	cancel()
	return a.take(c, "so", "so"), err
}

func (a *tcp4Attempt) runScan(ctx context.Context, total int, budget time.Duration) (tcpOpenResult, error) {
	stride := 0
	if total >= tcpScanTargets {
		stride = tcpSpraySockets
	}
	ports, seqCount := predictPorts(a.remotePunch.Port, int(a.remotePunch.Delta), total, stride, wire.RandomID())
	ctx, cancel := context.WithTimeout(ctx, budget)
	c, err := a.binding.Scan(ctx, a.remotePunch.Addr, ports, a.verify)
	cancel()
	remoteType := "birthday"
	if c != nil {
		if ra, ok := c.RemoteAddr().(*net.TCPAddr); ok && slices.Contains(ports[:seqCount], uint16(ra.Port)) {
			remoteType = "predicted"
		}
	}
	return a.take(c, "so", remoteType), err
}

func (a *tcp4Attempt) runSpray(ctx context.Context, sockets int, budget time.Duration) (tcpOpenResult, error) {
	ctx, cancel := context.WithTimeout(ctx, budget)
	c, err := tcpopen.Spray(ctx, a.peerEP, sockets, a.verify)
	cancel()
	localType := "birthday"
	if a.localPunch.Delta != 0 {
		localType = "predicted"
	}
	return a.take(c, localType, "so"), err
}
