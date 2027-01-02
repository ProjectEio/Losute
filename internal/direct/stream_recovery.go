package direct

import (
	"encoding/binary"
	"errors"
	"time"

	"losute/internal/direct/wire"
	"losute/internal/vnet"
	"losute/pkg/route"
)

// One writer owns this history for one authenticated UDP path generation.
// Keep only the immutable route frame, never the reusable ciphertext.
const (
	// Retain two writer bursts across a round trip, including one
	// slow-start doubling. Bound storage even if feedback stops.
	historySlots = 4 * writerSlots
	// Allow one report each way. A gap cannot outlive the sender's history.
	recoveryHorizon = 2 * interval
)

type sentStreamFrame struct {
	serial uint64
	until  time.Time
	frame  []byte
}
type streamHistory struct {
	ring    [historySlots]sentStreamFrame
	expires time.Time
	credit  int
	ports   uint32
}

// At most one batch can be repaired immediately. Refill from actual
// stream bytes in the same proportion as our writer headroom.
const repairCredit = writerMargin * (route.MaxPayload + route.FrameOverhead)

func (l *livePath) rememberStream(frame []byte, now time.Time) {
	if l.history == nil {
		l.history = &streamHistory{credit: repairCredit}
	}
	h := l.history
	h.credit = min(repairCredit, h.credit+(len(frame)+route.Overhead)*writerMargin/writerSlots)
	h.expires = now.Add(recoveryHorizon)
	h.ring[l.serial%historySlots] = sentStreamFrame{l.serial, h.expires, frame}
}

func (l *livePath) datagram() bool {
	return l.network == "udp4" || l.network == "udp6"
}

// A request names a short run immediately before an already sent packet.
// Consume each entry at most once, even if the request is duplicated.
func (l *livePath) answerGap(data []byte, now time.Time) error {
	h := l.history
	if h == nil || len(data) != wire.GapSize {
		return nil
	}
	first := binary.BigEndian.Uint64(data[1:])
	n := uint64(data[9])
	if first == 0 || first >= l.serial || n == 0 || n > pathBatch || n > l.serial-first {
		return nil
	}
	next := &h.ring[(first+n)%historySlots]
	if next.serial != first+n || !now.Before(next.until) {
		return nil
	}
	ports := readSpan(next.frame).ports
	for i := range n {
		seq := first + i
		e := &h.ring[seq%historySlots]
		if e.serial != seq || !now.Before(e.until) || readSpan(e.frame).ports != ports {
			continue
		}
		entry := *e
		*e = sentStreamFrame{}
		if err := l.sendRepair(entry, now); err != nil {
			return err
		}
	}
	return nil
}

func (l *livePath) sendRepair(e sentStreamFrame, now time.Time) error {
	cost := len(e.frame) + route.Overhead
	if l.history.credit < cost || (l.mtu.Enabled() && len(e.frame) > l.mtu.Limit()+route.ShardHeader) {
		return nil
	}
	l.packet = binary.BigEndian.AppendUint64(append(l.packet[:0], wire.StreamRepair), e.serial)
	l.packet = append(l.packet, e.frame...)
	if err := l.write(l.packet); err != nil {
		if errors.Is(err, errDatagramSize) {
			return nil
		}
		return err
	}
	l.history.credit -= cost
	l.controller.Sent(now, len(e.frame))
	return nil
}

// The inner port pair and TCP byte sequence disambiguate link sequence
// gaps caused by unrelated packets. ACKs and fragmented packets bypass repair.
type streamSpan struct{ ports, start, end uint32 }

func readSpan(frame []byte) streamSpan {
	data := route.PlainPayload(frame)
	if len(data) == 0 || data[0] != appSegment {
		return streamSpan{}
	}
	seg := vnet.Segment(data[1:])
	start, length := seg.TCPPayload()
	if length == 0 {
		return streamSpan{}
	}
	return streamSpan{binary.BigEndian.Uint32(seg[1:]), start, start + uint32(length)}
}

// Only a gap allocates a holding window. Every hole has a fixed deadline.
// An empty slot with no deadline already passed on another flow.
type streamOrder struct {
	high         uint64
	last, recent streamSpan
	next         uint64
	unsent       uint64
	frontier     uint32 // next TCP byte needed, independent of path serials
	pending      *[historySlots]streamSlot
	timer        *time.Timer
	timeout      <-chan time.Time
}

type streamSlot struct {
	frame *rxFrame
	until time.Time
}

func (o *streamOrder) request(first, n uint64, budget time.Duration) {
	if o.unsent == 0 {
		o.unsent = first
	}
	wait := min(recoveryHorizon, route.MaxQueue+budget)
	until := time.Now().Add(wait)
	if o.next == 0 {
		o.next = first
		if o.pending == nil {
			o.pending = new([historySlots]streamSlot)
		}
		o.arm(wait)
	}
	for i := range n {
		o.pending[(first+i)%historySlots].until = until
	}
}

func (o *streamOrder) arm(wait time.Duration) {
	if o.timer == nil {
		o.timer = time.NewTimer(wait)
	} else {
		o.timer.Reset(wait)
	}
	o.timeout = o.timer.C
}

func (l *livePath) orderStream(seq uint64, owned **rxFrame) bool {
	if !l.datagram() || *owned == nil || seq == 0 {
		return false
	}
	o := &l.order
	f := *owned
	var span streamSpan
	if f.buf[0] == wire.StreamData || o.next != 0 {
		span = readSpan(f.buf[wire.DataHeader:f.n])
	}
	if seq <= o.high {
		return l.receiveLate(seq, span, owned)
	}
	prev := o.high
	gap := seq - prev - 1
	same := span.ports != 0 && span.ports == o.last.ports
	request := f.buf[0] == wire.StreamData && same && gap > 0 && gap <= pathBatch && int32(span.start-o.last.end) > 0
	if o.next != 0 {
		if seq-o.next >= historySlots || (gap != 0 && !request) {
			l.drainGap(true)
		} else if same && gap == 0 && span.covers(o.frontier) {
			// TCP can retransmit before the repair arrives. Its new path
			// serial belongs at the tail, but its bytes unblock the head.
			o.high, o.frontier = seq, span.end
			l.room.receiveOwned(l.peer, f.buf[wire.DataHeader:f.n], owned)
			l.drainGap(false)
			return true
		} else if !same {
			// A pure ACK or another connection can pass without releasing
			// this stream's out-of-order data to the TCP stack.
			o.high = seq
			if span.ports != 0 {
				o.recent = span
			}
			return false
		}
	}
	if request && o.next == 0 {
		o.frontier = o.last.end
	}
	o.high = seq
	if span.ports != 0 {
		o.last, o.recent = span, span
	}
	if request {
		o.request(prev+1, gap, l.beats.Sample.ResponseBudget())
	}
	if o.next == 0 {
		return false
	}
	l.fillGap(seq, owned)
	return true
}

// Process already queued originals before requesting repairs. No timer or
// extra read: this runs at the end of the current bounded receive batch.
func (l *livePath) flushGaps() error {
	o := &l.order
	first := o.unsent
	o.unsent = 0
	if first == 0 || o.next == 0 {
		return nil
	}
	for i := max(first, o.next); i < o.high; {
		if !o.missing(i) {
			i++
			continue
		}
		start := i
		for i < o.high && i-start < pathBatch && o.missing(i) {
			i++
		}
		var msg [wire.GapSize]byte
		msg[0], msg[9] = wire.StreamGap, byte(i-start)
		binary.BigEndian.PutUint64(msg[1:], start)
		if err := l.write(msg[:]); err != nil {
			return err
		}
	}
	return nil
}

func (o *streamOrder) missing(seq uint64) bool {
	slot := &o.pending[seq%historySlots]
	return slot.frame == nil && !slot.until.IsZero()
}

func (l *livePath) receiveRepair(data []byte, owned **rxFrame) {
	o := &l.order
	if *owned == nil || len(data) <= wire.RepairHeader {
		return
	}
	seq := binary.BigEndian.Uint64(data[1:])
	frame := data[wire.RepairHeader:]
	span := readSpan(frame)
	if span.ports == 0 || span.ports != o.last.ports {
		return
	}
	if o.next == 0 {
		// An early repair may beat the first evidence of a hole. Require
		// continuity in both number spaces; never jump over an unseen byte.
		if seq == o.high+1 && span.start == o.last.end {
			o.high, o.last, o.recent = seq, span, span
			l.room.receiveOwned(l.peer, frame, owned)
		}
		return
	}
	if seq < o.next || seq > o.high || !o.missing(seq) {
		return
	}
	l.fillGap(seq, owned)
}

func (l *livePath) fillGap(seq uint64, owned **rxFrame) {
	o := &l.order
	slot := &o.pending[seq%historySlots]
	if slot.frame != nil {
		return
	}
	slot.frame, *owned = *owned, nil
	if seq == o.next || !slot.until.IsZero() {
		l.drainGap(false)
	}
}

func (l *livePath) receiveLate(seq uint64, span streamSpan, owned **rxFrame) bool {
	o := &l.order
	if o.next == 0 || seq < o.next {
		return false
	}
	if span.ports == o.last.ports {
		l.fillGap(seq, owned)
		return true
	}
	// Another flow or a pure ACK can resolve a missing serial without
	// advancing this stream's byte frontier.
	slot := &o.pending[seq%historySlots]
	if slot.frame != nil || slot.until.IsZero() {
		return false
	}
	slot.until = time.Time{}
	l.room.receiveOwned(l.peer, streamPayload(*owned), owned)
	if seq == o.next {
		l.drainGap(false)
	}
	return true
}

func streamPayload(pkt *rxFrame) []byte {
	if pkt.buf[0] == wire.StreamRepair {
		return pkt.buf[wire.RepairHeader:pkt.n]
	}
	return pkt.buf[wire.DataHeader:pkt.n]
}

// TCP retransmissions can be resegmented. Serial arithmetic is valid across
// wrap because a pending window contains far less than half the byte space.
func (s streamSpan) covers(next uint32) bool {
	return next-s.start < s.end-s.start
}

// The path numbers every flow. A missing serial may name a different
// connection or an ACK that was never retained in the repair history.
// Only skip a hole when the first queued segment proves byte continuity.
func (o *streamOrder) contiguous() bool {
	for i := range min(o.high-o.next, pathBatch) {
		if pkt := o.pending[(o.next+i+1)%historySlots].frame; pkt != nil {
			return readSpan(streamPayload(pkt)).covers(o.frontier)
		}
	}
	return false
}

func (l *livePath) drainGap(force bool) {
	o := &l.order
	if o.next == 0 {
		return
	}
	for {
		slot := &o.pending[o.next%historySlots]
		pkt := slot.frame
		if pkt == nil && !force && !slot.until.IsZero() && !o.contiguous() {
			if remaining := time.Until(slot.until); remaining > 0 {
				o.arm(remaining)
				return
			}
		}
		*slot = streamSlot{}
		if pkt != nil {
			frame := streamPayload(pkt)
			if end := readSpan(frame).end; int32(end-o.frontier) > 0 {
				o.frontier = end
			}
			l.room.receiveOwned(l.peer, frame, &pkt)
			releaseRxFrame(pkt)
		}
		if o.next == o.high {
			break
		}
		o.next++
	}
	o.timer.Stop()
	o.timeout = nil
	o.next = 0
	o.last = o.recent
}

func (o *streamOrder) close() {
	if o.next != 0 {
		o.timer.Stop()
		for _, slot := range o.pending {
			releaseRxFrame(slot.frame)
		}
	}
}
