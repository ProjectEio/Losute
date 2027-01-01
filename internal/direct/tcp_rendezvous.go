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
	measurement := plan.v4.MeasureTCP(ctx, false, gen, publicTCP)
	b := measurement.Binding
	if b == nil && ctx.Err() != nil {
		return none, "restart"
	}
	if b == nil {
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
	l.tcpObserved, l.tcpMapping = time.Now(), measurement.View.Mode
	localPunch := traversal.FromObservation(measurement.Latest, measurement.View, s.networkView.TCP4)
	s.mu.Unlock()
	remotePunch, state := s.exchangeTCP4(p, l, gen, localPunch)
	if state != "" {
		return none, state
	}

	verify, take := s.tcpVerifier(p, "tcp4", gen, localUser, remoteUser)
	peerEP := netip.AddrPortFrom(remotePunch.Addr, remotePunch.Port)

	runDirect := func(budget time.Duration) (tcpOpenResult, error) {
		ctx, cancel := context.WithTimeout(ctx, budget)
		c, err := b.Dial(ctx, peerEP, verify)
		cancel()
		return take(c, "so", "so"), err
	}
	runScan := func(total int, budget time.Duration) (tcpOpenResult, error) {
		stride := 0
		if total >= tcpScanTargets {
			stride = tcpSpraySockets
		}
		ports, seqCount := predictPorts(remotePunch.Port, int(remotePunch.Delta), total, stride, randomUint64())
		ctx, cancel := context.WithTimeout(ctx, budget)
		c, err := b.Scan(ctx, remotePunch.Addr, ports, verify)
		cancel()
		remoteType := "birthday"
		if c != nil {
			if ra, ok := c.RemoteAddr().(*net.TCPAddr); ok && slices.Contains(ports[:seqCount], uint16(ra.Port)) {
				remoteType = "predicted"
			}
		}
		return take(c, "so", remoteType), err
	}
	runSpray := func(sockets int, budget time.Duration) (tcpOpenResult, error) {
		ctx, cancel := context.WithTimeout(ctx, budget)
		c, err := tcpopen.Spray(ctx, peerEP, sockets, verify)
		cancel()
		localType := "birthday"
		if localPunch.Delta != 0 {
			localType = "predicted"
		}
		return take(c, localType, "so"), err
	}

	var res tcpOpenResult
	var err error
	switch strategy := traversal.ChooseTCP(localPunch, remotePunch, s.id < p.ID); strategy {
	case traversal.TCPDirect:
		res, err = runDirect(6 * time.Second)
	case traversal.TCPRetryEndpoint:
		res, err = runDirect(3200 * time.Millisecond)
		if res.stream == nil && ctx.Err() == nil && !errors.Is(err, errTCPProof) {
			s.markRetry(l, gen)
			fallback, stop := context.WithTimeout(ctx, 3500*time.Millisecond)
			c, retryErr := tcpopen.RetryEndpoint(fallback, peerEP, verify)
			stop()
			res = take(c, "paired", "paired")
			if err == nil || !errors.Is(retryErr, context.DeadlineExceeded) {
				err = retryErr
			}
		}
	case traversal.TCPScan:
		res, err = runScan(tcpScanTargets, 6*time.Second)
	case traversal.TCPSpray:
		res, err = runSpray(tcpSpraySockets, 6*time.Second)
	case traversal.TCPSeqDiagAsc, traversal.TCPSeqDiagDesc:
		ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
		c, derr := tcpopen.DialSeq(ctx, buildTCPSeqTargets(remotePunch, strategy == traversal.TCPSeqDiagAsc), verify)
		cancel()
		res, err = take(c, "predicted", "predicted"), derr
	case traversal.TCPDirectThenScan:
		if res, err = runDirect(1600 * time.Millisecond); res.stream == nil && ctx.Err() == nil {
			res, err = runScan(tcpScanTargets, 4500*time.Millisecond)
		}
	case traversal.TCPDirectThenSpray:
		if res, err = runDirect(1600 * time.Millisecond); res.stream == nil && ctx.Err() == nil {
			res, err = runSpray(tcpSpraySockets, 4500*time.Millisecond)
		}
	case traversal.TCPFallbackBoth:
		if res, err = runDirect(1800 * time.Millisecond); res.stream == nil && ctx.Err() == nil {
			scanFirst := s.id < p.ID
			for pass := range 2 {
				if (pass == 0) == scanFirst {
					res, err = runScan(tcpHalfTargets, 2600*time.Millisecond)
				} else {
					res, err = runSpray(tcpHalfSpray, 2600*time.Millisecond)
				}
				if res.stream != nil || ctx.Err() != nil {
					break
				}
			}
		}
	}
	if res.stream != nil {
		return res, ""
	}
	return none, tcpFailure(err)
}
