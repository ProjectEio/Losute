package direct

import (
	"encoding/binary"
	"sync"
	"time"

	"losute/internal/vnet"
	"losute/pkg/route"
)

// ACKs often return on a sibling path. Share only cumulative progress
// within this peer. A collision evicts a hint, never aliases a flow.
type streamProgress struct {
	mu    sync.Mutex
	slots [pathBatch]streamAck
}

type streamAck struct {
	ports, next uint32
	at          time.Time
}

func (p *streamProgress) slot(ports uint32) *streamAck {
	return &p.slots[(ports^ports>>16)%pathBatch]
}

func (p *streamProgress) observe(data []byte, now time.Time) {
	if len(data) == 0 || data[0] != appSegment {
		return
	}
	seg := vnet.Segment(data[1:])
	if !seg.TCP() || seg[14]&0x17 != 0x10 || int(seg[13]>>4)*4 != len(seg)-1 {
		return
	}
	ports := binary.BigEndian.Uint32(seg[1:])
	ports = ports<<16 | ports>>16
	next := binary.BigEndian.Uint32(seg[9:])
	p.mu.Lock()
	defer p.mu.Unlock()
	a := p.slot(ports)
	if ports != a.ports || int32(next-a.next) > 0 {
		*a = streamAck{ports, next, now}
	}
}

func (p *streamProgress) claim(ports uint32, now time.Time, wait time.Duration) (uint32, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	a := p.slot(ports)
	if a.ports != ports || a.at.IsZero() || now.Sub(a.at) < wait {
		return 0, false
	}
	a.at = time.Time{}
	return a.next, true
}

// A radio outage can hide the first out-of-order segment for several RTTs.
// While the sender is still producing data, cover just the unacknowledged
// head of the original write burst, once per ACK advance. No new timer,
// path switch or reservation. Keep half the repair budget for actual gaps.
func (l *livePath) probeStream(frame []byte, now time.Time) error {
	h := l.history
	if h.credit <= repairCredit/2 {
		return nil
	}
	v := l.beats.Sample
	wait := max(v.ResponseBudget(), 2*time.Duration(v.RTT*float64(time.Millisecond)), route.MinReportInterval)
	ports := readSpan(frame).ports
	next, ok := l.peer.acks.claim(ports, now, wait)
	if !ok {
		return nil
	}
	first := h.unacked(l.serial, ports, next, now, wait)
	if first.serial == 0 {
		return nil
	}
	for i := range uint64(pathBatch) {
		seq := first.serial + i
		e := h.ring[seq%historySlots]
		if e.serial != seq || e.until.Sub(first.until) > pacingCoalesce || h.credit-len(e.frame)-route.Overhead < repairCredit/2 {
			break
		}
		span := readSpan(e.frame)
		if span.ports != ports || span.start != next {
			break
		}
		if err := l.sendRepair(e, now); err != nil {
			return err
		}
		next = span.end
	}
	return nil
}

func (h *streamHistory) unacked(serial uint64, ports, next uint32, now time.Time, wait time.Duration) sentStreamFrame {
	for i := uint64(1); i < min(serial, historySlots); i++ {
		e := h.ring[(serial-i)%historySlots]
		if e.serial != serial-i || !now.Before(e.until) {
			continue
		}
		span := readSpan(e.frame)
		if span.ports == ports && span.start == next {
			if e.until.Sub(now) > recoveryHorizon-wait {
				break
			}
			return e
		}
	}
	return sentStreamFrame{}
}
