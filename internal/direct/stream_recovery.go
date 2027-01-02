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
const historySlots = 2 * writerSlots

type sentStreamFrame struct {
	serial uint64
	until  time.Time
	frame  []byte
}
type streamHistory struct {
	ring    [historySlots]sentStreamFrame
	expires time.Time
	credit  int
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
	h.expires = now.Add(interval)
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
		frame := e.frame
		*e = sentStreamFrame{}
		cost := len(frame) + route.Overhead
		if h.credit < cost || (l.mtu.Enabled() && len(frame) > l.mtu.Limit()+route.ShardHeader) {
			continue
		}
		l.packet = binary.BigEndian.AppendUint64(append(l.packet[:0], wire.StreamRepair), seq)
		l.packet = append(l.packet, frame...)
		if err := l.write(l.packet); err != nil {
			if errors.Is(err, errDatagramSize) {
				continue
			}
			return err
		}
		h.credit -= cost
		l.controller.Sent(now, len(frame))
	}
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

// Only a gap allocates a holding window. Its first deadline never slides.
// Empty slots in [next, high] are missing frames, all others own their rxFrame.
type streamOrder struct {
	high    uint64
	last    streamSpan
	next    uint64
	pending *[writerSlots]*rxFrame
	timer   *time.Timer
	timeout <-chan time.Time
}

func (l *livePath) orderStream(seq uint64, owned **rxFrame) (bool, error) {
	if !l.datagram() || *owned == nil || seq == 0 {
		return false, nil
	}
	o := &l.order
	f := *owned
	var span streamSpan
	if f.buf[0] == wire.StreamData {
		span = readSpan(f.buf[wire.DataHeader:f.n])
	}
	if seq <= o.high {
		if o.next != 0 && seq >= o.next && span.ports == o.last.ports {
			l.fillGap(seq, owned)
			return true, nil
		}
		return false, nil
	}
	prev := o.high
	gap := seq - prev - 1
	same := span.ports != 0 && span.ports == o.last.ports
	request := same && gap > 0 && gap <= pathBatch && int32(span.start-o.last.end) > 0
	if o.next != 0 && (!same || seq-o.next >= writerSlots || (gap != 0 && !request)) {
		l.drainGap(true)
	}
	o.high, o.last = seq, span
	if request {
		if o.next == 0 {
			o.next = prev + 1
			if o.pending == nil {
				o.pending = new([writerSlots]*rxFrame)
			}
			wait := min(interval, route.MaxQueue+l.beats.Sample.ResponseBudget())
			if o.timer == nil {
				o.timer = time.NewTimer(wait)
			} else {
				o.timer.Reset(wait)
			}
			o.timeout = o.timer.C
		}
		var msg [wire.GapSize]byte
		msg[0] = wire.StreamGap
		binary.BigEndian.PutUint64(msg[1:], prev+1)
		msg[9] = byte(gap)
		if err := l.write(msg[:]); err != nil {
			return false, err
		}
	}
	if o.next == 0 {
		return false, nil
	}
	l.fillGap(seq, owned)
	return true, nil
}

func (l *livePath) receiveRepair(data []byte, owned **rxFrame) {
	o := &l.order
	if o.next == 0 || *owned == nil || len(data) <= wire.RepairHeader {
		return
	}
	seq := binary.BigEndian.Uint64(data[1:])
	if seq < o.next || seq > o.high || readSpan(data[wire.RepairHeader:]).ports != o.last.ports {
		return
	}
	l.fillGap(seq, owned)
}

func (l *livePath) fillGap(seq uint64, owned **rxFrame) {
	o := &l.order
	ptr := &o.pending[seq%writerSlots]
	if *ptr != nil {
		return
	}
	*ptr, *owned = *owned, nil
	if seq == o.next {
		l.drainGap(false)
	}
}

func (l *livePath) drainGap(force bool) {
	o := &l.order
	if o.next == 0 {
		return
	}
	for {
		i := o.next % writerSlots
		pkt := o.pending[i]
		if pkt == nil && !force {
			return
		}
		if pkt != nil {
			o.pending[i] = nil
			off := wire.DataHeader
			if pkt.buf[0] == wire.StreamRepair {
				off = wire.RepairHeader
			}
			l.room.receiveOwned(l.peer, pkt.buf[off:pkt.n], &pkt)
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
}

func (o *streamOrder) close() {
	if o.next != 0 {
		o.timer.Stop()
		for _, pkt := range o.pending {
			releaseRxFrame(pkt)
		}
	}
}
