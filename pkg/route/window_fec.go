package route

import (
	"encoding/binary"
	"time"

	"losute/pkg/fec"
)

const (
	winEncoderRing = fec.MaxWindowSpan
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

func (w *windowEncoder) nextRepair(stride, copies, limit int) (frame []byte, extra []byte) {
	if w.sinceRep < stride || w.count == 0 {
		return nil, nil
	}
	span := min(w.count, winRepairSpan)
	var seqs [winRepairSpan]uint64
	var pkts [winRepairSpan][]byte
	maxLen := 0
	n := 0
	lo := w.lastSeq - uint64(span) + 1
	for i := range span {
		seq := lo + uint64(i)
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
	maxLen := 0
	for _, p := range pkts {
		if len(p) > maxLen {
			maxLen = len(p)
		}
	}
	if maxLen == 0 {
		return nil
	}
	w.repairID = w.repairID%fec.MaxRepairID + 1
	frame := make([]byte, header+2+maxLen)
	body := fec.EncodeWindowRepairInto(frame[header:], w.repairID, seqs, pkts)
	if len(body) < 2 {
		return nil
	}
	hi := seqs[len(seqs)-1]
	binary.BigEndian.PutUint64(frame[0:8], hi)
	binary.BigEndian.PutUint16(frame[8:10], uint16(len(body)-2))
	frame[10] = 0 // Cross-packet sliding-window RLC repair marker
	frame[11] = byte(len(seqs))
	frame[12] = w.repairID
	return frame
}

// Reserve each optional repair through the same path MTU, writer slots,
// deadline and aggregate rate ceiling as data. The data reservation has
// already committed, including the first writer slot.
func (s *Pacer) windowRepairs(packets []Packet, p Plan, now, admission time.Time, slots, pathSlots [maxPaths]int, seq uint64, data []byte, spare float64) []Packet {
	if s.winFEC == nil {
		s.winFEC = new(windowEncoder)
	}
	s.winFEC.record(seq, data)
	primary := p.Paths[0]
	stride, copies := windowRepairCadence(primary.Loss, primary.Burst)
	if s.winFEC.sinceRep < stride || s.admitted*(1+1/float64(stride)) > spare*.85 {
		return packets
	}

	source := 0
	for i, v := range p.Paths {
		if v.Name == packets[0].Path {
			source = i
			slots[i]--
			break
		}
	}
	disjoint := false
	for i, v := range p.Paths {
		if isTCP(v.Name) || v.Late || v.Queue >= 8 || (i != source && p.SameBottleneck(source, i)) {
			slots[i] = 0
		}
		if i != source && slots[i] > 0 && v.Queue < 6 {
			disjoint = true
		}
	}
	if !disjoint && (s.admitted == 0 || s.admitted >= spare*.45) {
		copies = 1
	}
	first, second := s.winFEC.nextRepair(stride, copies, primary.ShardLimit())
	d := draft{
		pending: *s, plan: p, slots: slots, pathSlots: pathSlots, packets: packets,
		now: now, admission: admission, deadline: now.Add(MaxQueue),
		jitterLimit: max(18, 1.5*primary.Jitter),
	}
	for _, frame := range [...][]byte{first, second} {
		if len(frame) == 0 {
			break
		}
		d.size = float64(len(frame) + Overhead)
		if !d.reserve(frame, "", "", true) {
			break
		}
		d.pending.accepted += int(d.size)
	}
	*s = d.pending
	return d.packets
}
