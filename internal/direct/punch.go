package direct

import (
	"encoding/binary"
	"fmt"
	"net"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/network/stunpool"
	"losute/internal/traversal"
	"losute/pkg/stun"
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
	punchHalfWindow   = 1350 * time.Millisecond
	punchSeqDiagA     = 95
	punchSeqDiagB     = 160
	punchConcurrency  = 2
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
		s.setPunchDiag(l, gen, "", "", "sock-error")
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
		partial := traversal.FromObservation(measurement.Latest, measurement.View, stun.MappingView{})
		s.setPunchDiag(l, gen, formatLocalMode(measurement.View, partial), "", "stun-error")
		return "exhausted"
	}

	localPunch, state := s.publishUDPObservation(p, l, gen, measurement)
	if state != "" {
		if state == "exhausted" {
			s.setPunchDiag(l, gen, formatLocalMode(measurement.View, localPunch), "", "local-invalid")
		}
		return state
	}
	localMode := formatLocalMode(measurement.View, localPunch)
	s.setPunchDiag(l, gen, localMode, "", "")
	remotePunch, state := s.waitForUDPObservation(p, l, gen)
	if state != "" {
		if state == "exhausted" {
			s.setPunchDiag(l, gen, localMode, "", "wait-peer-timeout")
		}
		return state
	}

	strategy := traversal.ChooseUDP(localPunch, remotePunch, s.id < p.ID)
	s.setPunchDiag(l, gen, localMode, formatOfferMode(remotePunch), strategy.String())
	if strategy == traversal.UDPSkip {
		return "exhausted"
	}

	res, hit := s.runPunchStrategy(p, l, gen, baseSock, localPunch, remotePunch, strategy)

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

func (s *Session) runPunchStrategy(p *peer, l *path, gen int, baseSock net.PacketConn, localPunch, remotePunch traversal.Offer, strategy traversal.UDPStrategy) (punchResult, bool) {
	epoch := binary.BigEndian.AppendUint64(nil, uint64(gen))
	txAAD := append([]byte("punch:"+s.id+p.ID+l.ice.Network), epoch...)
	rxAAD := append([]byte("punch:"+p.ID+s.id+l.ice.Network), epoch...)

	var res punchResult
	var hit bool
	switch strategy {
	case traversal.UDPEndpoint:
		s.markRetry(l, gen)
		stable := localPunch.Mode == traversal.Stable && remotePunch.Mode == traversal.Stable
		res, hit = s.retryEndpoint(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, stable)
	case traversal.UDPBirthdayScan:
		res, hit = s.runPunchScan(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchScanTargets, punchScanWindow, false)
	case traversal.UDPBirthdaySpray:
		res, hit = s.runPunchSpray(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchScanWindow, false)
	case traversal.UDPSeqDiagAsc, traversal.UDPSeqDiagDesc:
		res, hit = s.runPunchSeqDiag(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, strategy == traversal.UDPSeqDiagAsc)
	case traversal.UDPFallbackBoth:
		// Single-STUN fallback: try one role orientation first (keeping baseSock alive),
		// then swap roles on the same generation if the first half-round misses.
		scanFirst := s.id < p.ID
		if scanFirst {
			res, hit = s.runPunchScan(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchHalfTargets, punchHalfWindow, true)
		} else {
			res, hit = s.runPunchSpray(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchHalfWindow, true)
		}
		if !hit && p.ctx.Err() == nil && !s.genSuperseded(l, gen) {
			if scanFirst {
				res, hit = s.runPunchSpray(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchHalfWindow, false)
			} else {
				res, hit = s.runPunchScan(p, l, gen, baseSock, remotePunch, txAAD, rxAAD, punchHalfTargets, punchHalfWindow, false)
			}
		}
	}
	return res, hit
}

func (s *Session) genSuperseded(l *path, gen int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.obsolete(l, gen)
}

func (s *Session) setPunchDiag(l *path, gen int, localMode, remoteMode, strategy string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.obsolete(l, gen) {
		return
	}
	if localMode != "" {
		l.ice.LocalMode = localMode
	}
	if remoteMode != "" {
		l.ice.RemoteMode = remoteMode
	}
	if strategy != "" {
		l.ice.Strategy = strategy
	}
}

func formatOfferMode(o traversal.Offer) string {
	mode := o.Mode.String()
	if o.Mode == traversal.Variable && o.Delta != 0 {
		return fmt.Sprintf("%s(%+d)", mode, o.Delta)
	}
	return mode
}

func formatLocalMode(view stun.MappingView, o traversal.Offer) string {
	if o.Mode == traversal.Unknown && (view.Pattern == "single" || view.Pattern == "unobserved" || view.Pattern == "incomplete") {
		return "unknown(" + view.Pattern + ")"
	}
	return formatOfferMode(o)
}

func (s *Session) publishUDPObservation(p *peer, l *path, gen int, measurement stunpool.Observation) (traversal.Offer, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.obsolete(l, gen) {
		return traversal.Offer{}, "restart"
	}
	localPunch := traversal.FromObservation(measurement.Latest, measurement.View, s.networkView.UDP4)
	if !localPunch.Valid() {
		return localPunch, "exhausted"
	}
	l.local.Complete = true
	l.local.Punch = localPunch
	l.ice.State = "punching"
	p.dirty++
	s.fastUntil = time.Now().Add(3 * time.Second)
	s.wake.send()
	return localPunch, ""
}

// A notification can belong to a different generation. Recheck under the lock.
func (s *Session) waitForUDPObservation(p *peer, l *path, gen int) (traversal.Offer, string) {
	waitTimer := time.NewTimer(4 * time.Second)
	defer waitTimer.Stop()
	for {
		s.mu.Lock()
		if s.obsolete(l, gen) {
			s.mu.Unlock()
			return traversal.Offer{}, "restart"
		}
		if l.remote.Generation == gen && l.remote.Punch.Valid() {
			remotePunch := l.remote.Punch
			s.mu.Unlock()
			return remotePunch, ""
		}
		s.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return traversal.Offer{}, "closed"
		case <-waitTimer.C:
			return traversal.Offer{}, "exhausted"
		case <-l.changed:
		}
	}
}
