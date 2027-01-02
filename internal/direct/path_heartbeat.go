package direct

import (
	"encoding/binary"
	"errors"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func (l *livePath) heartbeat(tick *time.Ticker) error {
	s, p := l.room, l.peer
	now := time.Now()
	if l.history != nil && !now.Before(l.history.expires) {
		l.history = nil
	}
	l.syncMTU()
	frameBytes := l.controller.CheckSize(now)
	if l.validating && !now.Before(l.validateAfter) {
		frameBytes = l.beats.Sample.ShardLimit() + route.ShardHeader
		l.validateAfter = now.Add(l.beats.Timeout())
	}
	wasUp := l.beats.Sample.Up
	seq := l.beats.Ping(now, frameBytes > 0)
	if wasUp && !l.beats.Sample.Up {
		l.path.mtuEpoch.Add(1)
		l.syncMTU()
		switch l.network {
		case "udp4":
			s.recheck.send()
		case "udp6":
			s.recheck6.send()
		}
	}

	b := binary.BigEndian.AppendUint64(append(l.packet[:0], wire.Ping), seq)
	report := l.receiver.Snapshot(now)
	s.mu.Lock()
	peerCount := len(s.peers)
	// Count connected writers, including a sibling temporarily withheld
	// from scheduling during recovery. The selector can change each tick.
	alternate := p.hasTransportExcept(l.path)
	if next := l.beats.FeedbackInterval(now, report, peerCount, alternate); next != l.period {
		tick.Reset(next)
		l.period = next
	}
	s.refreshPressure(now)
	report.RelayCap = s.backpressure.CapFor(p.slot, now)
	b = wire.AppendReport(b, report)
	b = s.appendLinks(b, p, now)
	book := s.book
	active := p.Plan.Primary == l.path.sample.Name
	busy := l.path.queued() > 0 || now.Sub(p.lastSend) < idleAfter || l.path.sample.Queue > 8
	s.mu.Unlock()

	// Keep feedback ahead of bulk profile updates on the writer.
	if err := l.writePing(b, seq, frameBytes, now); err != nil {
		return err
	}
	if err := l.probeMTU(now); err != nil {
		return err
	}
	if err := l.maybeProbeStream(now); err != nil {
		return err
	}
	if book == nil || !active {
		return nil
	}
	for _, f := range p.mesh.Send(book, p.ID, now, busy) {
		if err := l.writeControl(f); err != nil {
			return err
		}
	}
	return nil
}

// An ordinary pong must never clear a payload stall. Only arm checkSeq
// after the full check was accepted by the socket.
func (l *livePath) writePing(b []byte, seq uint64, frameBytes int, now time.Time) error {
	l.packet = b
	if frameBytes == 0 {
		return l.writeControl(b)
	}
	if l.mtu.Enabled() {
		frameBytes = min(frameBytes, l.mtu.Limit()+route.ShardHeader)
	}
	if !l.mtu.Enabled() || len(b) <= l.mtu.PlainLimit() {
		l.packet = wire.PadPing(b, frameBytes)
		err := l.write(l.packet)
		if err == nil {
			l.checkSeq = seq
			return nil
		}
		if !errors.Is(err, errDatagramSize) {
			return err
		}
		l.reduceMTU(len(l.packet), now)
	}
	l.beats.Unpad()
	l.checkSeq = 0
	return l.writeControl(b)
}

// Allow short outages to heal. Never discard the last authenticated
// socket solely on a timeout after leaving the invitation service.
func (l *livePath) expired(now time.Time) bool {
	s, p, m := l.room, l.peer, &l.beats
	s.mu.Lock()
	defer s.mu.Unlock()
	if now.Sub(l.path.updated) > max(interval, l.period)*3/2 || m.Sample.Up != l.path.sample.Up {
		l.update(now, l.controller.Tick(now, m.Sample))
	}
	if m.Sample.Late != l.path.sample.Late {
		l.path.sample.Late = m.Sample.Late
		s.choose(p)
	}
	if m.Sample.Up {
		return false
	}
	alternate := p.ViaID != "" || p.Plan.Primary != "" && p.Plan.Primary != l.path.sample.Name
	if s.book != nil && !alternate {
		return false
	}
	grace := min(7*time.Second, max(2400*time.Millisecond, 4*m.Timeout()))
	if _, punched := l.conn.(*directUDPConn); punched && alternate && l.path.plan == s.plan.Load() {
		// Already excluded from routing. Keep the expensive mapping alive
		// across a brief cellular outage while a healthy path carries traffic.
		// A slow negotiation is more expensive to replace than a fast one.
		// Bound retention by the longest ordinary restart delay.
		setup := time.Duration(l.path.ice.SetupMS) * time.Millisecond
		grace = min(maxRetryDelay, 2*grace+setup)
	} else if l.network == "udp4" && s.mappingChanged.After(m.Last) {
		grace = max(900*time.Millisecond, 2*m.Timeout())
	}
	return now.Sub(m.Last) > grace
}
