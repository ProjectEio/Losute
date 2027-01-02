package fec

import (
	"encoding/binary"
	"slices"

	"losute/pkg/fec/internal/gf256"
)

const (
	// MaxWindowSpan is the maximum number of consecutive source packets
	// combined into a single systematic sliding-window RLC repair frame.
	MaxWindowSpan = 32
	winRingSize   = 64
	winRingMask   = winRingSize - 1
	maxActiveEqs  = MaxWindowSpan
	MaxRepairID   = 255 - MaxWindowSpan
)

// WindowCoeff uses disjoint Cauchy row and column indices. The MDS
// property holds for distinct repairs covering the same lost symbols.
func WindowCoeff(repairID byte, seq uint64) byte {
	y := byte(seq & (MaxWindowSpan - 1))
	x := byte(MaxWindowSpan + (int(repairID-1) % MaxRepairID))
	return gf256.Inv(x ^ y)
}

// EncodeWindowRepairInto builds one systematic GF(2^8) linear-combination
// repair payload over up to MaxWindowSpan variable-length source packets,
// reusing dst when it has sufficient capacity. dst must not overlap the
// source packets. The first two encoded bytes protect the source lengths.
func EncodeWindowRepairInto(dst []byte, repairID byte, seqs []uint64, packets [][]byte) []byte {
	if len(seqs) == 0 || len(seqs) != len(packets) || len(seqs) > MaxWindowSpan {
		return nil
	}
	maxLen := 0
	for _, p := range packets {
		maxLen = max(maxLen, len(p))
	}
	out := slices.Grow(dst[:0], 2+maxLen)[:2+maxLen]
	clear(out)
	for i, p := range packets {
		addSource(out, p, WindowCoeff(repairID, seqs[i]))
	}
	return out
}

// EncodeWindowRepair builds one systematic GF(2^8) linear-combination repair
// payload over up to MaxWindowSpan variable-length source packets. Each source
// packet is prefixed with its 2-byte big-endian length inside the GF(2^8) sum
// so recovered packets preserve their exact original byte lengths.
func EncodeWindowRepair(repairID byte, seqs []uint64, packets [][]byte) []byte {
	return EncodeWindowRepairInto(nil, repairID, seqs, packets)
}

func addSource(dst, src []byte, c byte) {
	dst[0] ^= gf256.Mul(byte(len(src)>>8), c)
	dst[1] ^= gf256.Mul(byte(len(src)), c)
	gf256.AddMul(dst[2:2+len(src)], src, c)
}

type winSource struct {
	seq  uint64
	data []byte
}

type winEq struct {
	lo, hi   uint64
	repairID byte
	body     []byte
}

// WindowDecoder recovers single and multi-packet burst erasures from
// systematic cross-packet GF(2^8) Cauchy sliding-window repair frames.
type WindowDecoder struct {
	known  [winRingSize]winSource
	maxSeq uint64
	eqs    [maxActiveEqs]winEq
	rows   [maxActiveEqs][]byte
	count  int
}

func (d *WindowDecoder) first() uint64 {
	return max(d.maxSeq, winRingSize) - winRingSize + 1
}

func (d *WindowDecoder) knownAt(seq uint64) bool {
	return d.known[seq&winRingMask].seq == seq
}

// A late packet outside the ring must not evict a newer source at the same index.
func (d *WindowDecoder) ObserveSource(seq uint64, payload []byte) {
	if seq < d.first() || d.knownAt(seq) {
		return
	}
	d.maxSeq = max(d.maxSeq, seq)
	slot := &d.known[seq&winRingMask]
	slot.seq = seq
	slot.data = append(slot.data[:0], payload...)
}

// ObserveRepair stores one independent equation. The callback borrows the
// recovered bytes until it returns.
func (d *WindowDecoder) ObserveRepair(id byte, lo, hi uint64, body []byte, emit func(uint64, []byte)) int {
	if id == 0 || id > MaxRepairID || lo < d.first() || hi < lo || hi-lo >= MaxWindowSpan || len(body) <= 2 {
		return 0
	}
	d.maxSeq = max(d.maxSeq, hi)
	for _, eq := range d.eqs[:d.count] {
		if eq.repairID == id && eq.lo == lo && eq.hi == hi {
			return 0
		}
	}
	if d.count == len(d.eqs) {
		old := d.eqs[0]
		d.count--
		copy(d.eqs[:], d.eqs[1:])
		d.eqs[d.count] = old
	}
	eq := &d.eqs[d.count]
	*eq = winEq{lo: lo, hi: hi, repairID: id, body: append(eq.body[:0], body...)}
	d.count++
	return d.Solve(emit)
}

func (d *WindowDecoder) pending(eq *winEq) bool {
	if eq.lo < d.first() {
		return false
	}
	missing := false
	for offset := range eq.hi - eq.lo + 1 {
		seq := eq.lo + offset
		if !d.knownAt(seq) {
			missing = true
		} else if len(d.known[seq&winRingMask].data)+2 > len(eq.body) {
			return false
		}
	}
	return missing
}

// Retain the backing buffers of retired equations for the next window.
func (d *WindowDecoder) compact() int {
	keep, width := 0, 0
	for i := range d.count {
		if d.pending(&d.eqs[i]) {
			width = max(width, len(d.eqs[i].body))
			d.eqs[keep], d.eqs[i] = d.eqs[i], d.eqs[keep]
			keep++
		}
	}
	d.count = keep
	return width
}

// Each possible missing sequence in the live ring has exactly one column.
// Shorter equations implicitly pad the protected payload with zero bytes.
func (d *WindowDecoder) buildRow(i, width int) {
	eq := &d.eqs[i]
	n := winRingSize + width
	row := slices.Grow(d.rows[i][:0], n)[:n]
	d.rows[i] = row
	clear(row)
	body := row[winRingSize:]
	copy(body, eq.body)
	for offset := range eq.hi - eq.lo + 1 {
		seq := eq.lo + offset
		c := WindowCoeff(eq.repairID, seq)
		if d.knownAt(seq) {
			addSource(body, d.known[seq&winRingMask].data, c)
		} else {
			row[seq-d.first()] = c
		}
	}
}

// Solve emits only uniquely determined symbols. In reduced row echelon
// form those are exactly the pivot rows with no remaining free variables.
func (d *WindowDecoder) Solve(emit func(uint64, []byte)) int {
	if d.count == 0 {
		return 0
	}
	width := d.compact()
	for i := range d.count {
		d.buildRow(i, width)
	}
	rank := gf256.Reduce(d.rows[:d.count], winRingSize)
	recovered := 0
	for _, row := range d.rows[:rank] {
		col := isolated(row[:winRingSize])
		n := int(binary.BigEndian.Uint16(row[winRingSize:]))
		if col < 0 || n == 0 || n > width-2 {
			continue
		}
		seq := d.first() + uint64(col)
		data := row[winRingSize+2 : winRingSize+2+n]
		d.ObserveSource(seq, data)
		if emit != nil {
			emit(seq, data)
		}
		recovered++
	}
	if recovered > 0 {
		d.compact()
	}
	return recovered
}

func isolated(row []byte) int {
	col := -1
	for i, v := range row {
		if v != 0 {
			if col >= 0 {
				return -1
			}
			col = i
		}
	}
	return col
}
