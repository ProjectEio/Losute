package direct

import (
	"encoding/binary"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

func (l *livePath) update(at time.Time, sample route.Sample) {
	l.path.ice.SentFrames, l.path.ice.ReceivedFrames = l.serial, l.received
	sample.Stalled = sample.Stalled || l.validating
	if !sample.Stalled {
		l.checkSeq = 0
	}
	l.path.updated = at
	if l.mtu.Enabled() {
		if sample.Stalled && !l.path.sample.Stalled {
			l.mtu.Reset(at)
			l.path.ice.PathMTU = 0
		}
		sample.ShardBytes = l.mtu.Limit()
	}
	l.path.sample = sample
	l.room.choose(l.peer)
}

func (l *livePath) feedback(data []byte) error {
	links := wire.PingAnnouncement(data)
	if len(links) == 0 {
		return nil
	}
	seq := binary.BigEndian.Uint64(data[1:])
	if seq <= l.lastReport {
		return nil
	}
	if l.lastReport != 0 && seq != l.lastReport+1 {
		l.controller.MissingFeedback()
	}
	l.lastReport = seq
	// Reply with Pong immediately before acquiring Session.mu / recomputing
	// routes so room lock contention never inflates the peer's RTT/jitter sample.
	var pong [9]byte
	pong[0] = wire.Pong
	copy(pong[1:], data[1:9])
	writeErr := l.write(pong[:])

	feedback := wire.DecodeReport(data[9:])
	now := time.Now()
	if l.path.busy.Swap(false) {
		l.controller.NoteBusy()
	}
	sample := l.controller.Feedback(now, l.beats.Sample, feedback, feedback.RelayCap)
	if calibrated := l.controller.CalibratedMinRTT(); calibrated > l.beats.Sample.MinRTT {
		l.beats.RefreshMinRTT(calibrated)
	}
	l.room.mu.Lock()
	l.room.backpressure.ObserveDownstreamCap(l.peer.slot, feedback.RelayCap, now)
	l.room.readLinks(l.peer, links, now)
	l.update(now, sample)
	l.room.scaleChannels(l.peer, l.path, now)
	l.room.mu.Unlock()
	return writeErr
}

func (l *livePath) pong(data []byte) {
	if len(data) != 9 {
		return
	}
	seq := binary.BigEndian.Uint64(data[1:])
	now := time.Now()
	wasUp, late := l.beats.Sample.Up, l.beats.Sample.Late
	if !l.beats.Pong(seq, now) {
		return
	}
	if udp, ok := l.conn.(*directUDPConn); ok {
		udp.retryBudget.Store(int64(l.beats.Timeout()))
	}
	recovered := !wasUp && l.beats.Sample.Up
	onTime := late && !l.beats.Sample.Late
	checked := seq == l.checkSeq
	if !recovered && !onTime && !checked {
		return
	}
	if checked {
		l.validating = false
		l.controller.CheckPassed()
		l.checkSeq = 0
	}
	l.room.mu.Lock()
	defer l.room.mu.Unlock()
	if recovered {
		// A fresh reply restores the existing writer immediately. A reordered
		// reply cannot raise Sample.Up. Keep payload failures separate.
		l.update(now, l.controller.Tick(now, l.beats.Sample))
		return
	}
	if onTime {
		l.path.sample.Late = false
	}
	if checked && l.path.sample.Up {
		l.path.sample.Stalled = false
	}
	l.room.choose(l.peer)
}
