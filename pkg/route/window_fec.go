package route

import (
	"encoding/binary"
	"time"

	"losute/pkg/fec"
)

const (
	winEncoderRing = 32
	winEncoderMask = winEncoderRing - 1
	winRepairSpan  = 12
)

type winEntry struct {
	seq  uint64
	data []byte
}

// windowEncoder maintains a small sliding ring of recent intact source
// datagrams and emits systematic GF(2^8) Cauchy cross-packet repair frames
// (wire marker k=0) without splitting individual packets into tiny shards.
type windowEncoder struct {
	ring     [winEncoderRing]winEntry
	lastSeq  uint64
	count    int
	sinceRep int
	repairID byte
}

func (w *windowEncoder) record(seq uint64, data []byte) {
	if seq == 0 {
		return
	}
	if w.lastSeq != 0 && seq != w.lastSeq+1 {
		// Sequence discontinuity resets contiguous span tracking.
		w.count = 0
		w.sinceRep = 0
	}
	slot := &w.ring[seq&winEncoderMask]
	slot.seq = seq
	if cap(slot.data) < len(data) {
		slot.data = make([]byte, len(data))
	} else {
		slot.data = slot.data[:len(data)]
	}
	copy(slot.data, data)
	w.lastSeq = seq
	if w.count < winEncoderRing {
		w.count++
	}
	w.sinceRep++
}

func windowRepairCadence(loss float64, burst int) (stride, copies int) {
	switch {
	case loss >= 0.20 || burst >= 4:
		return 2, 2
	case loss >= 0.12 || burst >= 3:
		return 3, 2
	case loss >= 0.06 || burst >= 2:
		return 5, 1
	case loss >= 0.02:
		return 8, 1
	default:
		return 10, 1
	}
}

func (w *windowEncoder) nextRepair(loss float64, burst int, limit int) (frame []byte, extra []byte) {
	stride, copies := windowRepairCadence(loss, burst)
	if w.sinceRep < stride || w.count == 0 {
		return nil, nil
	}
	span := min(w.count, winRepairSpan)
	var seqs [winRepairSpan]uint64
	var pkts [winRepairSpan][]byte
	maxLen := 0
	n := 0
	lo := w.lastSeq - uint64(span) + 1
	for seq := lo; seq <= w.lastSeq; seq++ {
		e := &w.ring[seq&winEncoderMask]
		if e.seq != seq || len(e.data)+2 > limit {
			// Stop before any oversized or missing entry so the contiguous
			// range [actualLo..lastSeq] stays exact.
			n = 0
			maxLen = 0
			continue
		}
		seqs[n] = seq
		pkts[n] = e.data
		maxLen = max(maxLen, len(e.data))
		n++
	}
	if n == 0 || maxLen+2 > limit {
		return nil, nil
	}
	w.sinceRep = 0
	frame = w.encodeFrame(seqs[:n], pkts[:n])
	if copies >= 2 && n >= 2 {
		extra = w.encodeFrame(seqs[:n], pkts[:n])
	}
	return frame, extra
}

func (w *windowEncoder) encodeFrame(seqs []uint64, pkts [][]byte) []byte {
	w.repairID = byte(int(w.repairID)%223 + 1)
	body := fec.EncodeWindowRepair(w.repairID, seqs, pkts)
	if len(body) < 2 {
		return nil
	}
	frame := make([]byte, header+len(body))
	hi := seqs[len(seqs)-1]
	binary.BigEndian.PutUint64(frame[0:8], hi)
	binary.BigEndian.PutUint16(frame[8:10], uint16(len(body)-2))
	frame[10] = 0 // Cross-packet sliding-window RLC repair marker
	frame[11] = byte(len(seqs))
	frame[12] = w.repairID
	copy(frame[header:], body)
	return frame
}

// attachWindowRepairs paces up to two cross-packet RLC repair frames onto a
// disjoint UDP alternate (when available and uncongested) or onto the primary
// path strictly within MaxQueue, so FEC never inflates link queues.
func (s *Pacer) attachWindowRepairs(packets []Packet, p *Plan, now time.Time, freeSlots func(string) int, frames ...[]byte) []Packet {
	for _, f := range frames {
		if len(f) == 0 {
			continue
		}
		size := float64(len(f) + FrameOverhead)
		targetIdx := -1
		var targetStart time.Time

		// Prefer a disjoint UDP path that does not share the primary's bottleneck.
		for j := 1; j < len(p.Paths); j++ {
			v := p.Paths[j]
			if isTCP(v.Name) || v.Late || v.Queue >= 8 || p.SameBottleneck(0, j) {
				continue
			}
			slot := s.slot(v.Name, now)
			if slot < 0 {
				continue
			}
			if freeSlots != nil && freeSlots(v.Name) <= 1 {
				continue
			}
			st := maxTime(now, s.paths[slot].next)
			if st.Sub(now) <= MaxQueue/2 {
				targetIdx = j
				targetStart = st
				break
			}
		}
		if targetIdx < 0 {
			// Fall back to primary path only if it has clean queue headroom.
			v := p.Paths[0]
			slot := s.slot(v.Name, now)
			if slot >= 0 && v.Queue < 8 && (freeSlots == nil || freeSlots(v.Name) > 1) {
				st := maxTime(now, s.paths[slot].next)
				if st.Sub(now) <= MaxQueue*3/4 {
					targetIdx = 0
					targetStart = st
				}
			}
		}
		if targetIdx < 0 {
			continue
		}
		v := p.Paths[targetIdx]
		slot := s.slot(v.Name, now)
		rate := v.rate()
		tx := time.Duration(size / rate * float64(time.Second))
		s.paths[slot] = reservation{name: v.Name, next: targetStart.Add(tx)}
		packets = append(packets, Packet{
			Path:     v.Name,
			Frame:    f,
			At:       targetStart,
			Deadline: now.Add(MaxQueue),
		})
	}
	return packets
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
