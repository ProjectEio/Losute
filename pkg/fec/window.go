package fec

import "encoding/binary"

const (
	// MaxWindowSpan is the maximum number of consecutive source packets
	// combined into a single systematic sliding-window RLC repair frame.
	MaxWindowSpan = 32
	winRingSize   = 64
	winRingMask   = winRingSize - 1
	maxActiveEqs  = 32
)

// WindowCoeff returns the deterministic, guaranteed non-zero GF(2^8) Cauchy
// coefficient for (repairID, seq). For any sliding window of span <= 32
// consecutive sequences and distinct repairIDs in [1..223], every square
// submatrix is invertible (MDS), guaranteeing recovery of any r lost packets
// (including consecutive Gilbert-Elliott bursts) from any r repair frames.
func WindowCoeff(repairID byte, seq uint64) byte {
	y := byte(seq & (MaxWindowSpan - 1))
	x := byte(MaxWindowSpan + (int(repairID-1) % (255 - MaxWindowSpan)))
	return gfInv(x ^ y)
}

// EncodeWindowRepair builds one systematic GF(2^8) linear-combination repair
// payload over up to MaxWindowSpan variable-length source packets. Each source
// packet is prefixed with its 2-byte big-endian length inside the GF(2^8) sum
// so recovered packets preserve their exact original byte lengths.
func EncodeWindowRepair(repairID byte, seqs []uint64, packets [][]byte) []byte {
	if len(seqs) == 0 || len(seqs) != len(packets) || len(seqs) > MaxWindowSpan {
		return nil
	}
	maxLen := 0
	for _, p := range packets {
		if len(p) > maxLen {
			maxLen = len(p)
		}
	}
	out := make([]byte, 2+maxLen)
	var lenBuf [2]byte
	for i, p := range packets {
		c := WindowCoeff(repairID, seqs[i])
		binary.BigEndian.PutUint16(lenBuf[:], uint16(len(p)))
		out[0] ^= gfMul(lenBuf[0], c)
		out[1] ^= gfMul(lenBuf[1], c)
		if len(p) > 0 {
			gfAddMulSlice(out[2:2+len(p)], p, c)
		}
	}
	return out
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
	known   [winRingSize]winSource
	maxSeq  uint64
	eqs     []winEq
	Scratch []byte
}

func (d *WindowDecoder) getKnown(seq uint64) ([]byte, bool) {
	s := &d.known[seq&winRingMask]
	if s.seq != seq || seq == 0 {
		return nil, false
	}
	return s.data, true
}

// ObserveSource records an intact or recovered source packet into the sliding
// ring, reusing slot backing buffers to keep steady-state allocations near zero.
func (d *WindowDecoder) ObserveSource(seq uint64, payload []byte) {
	if seq == 0 {
		return
	}
	if seq > d.maxSeq {
		d.maxSeq = seq
	}
	slot := &d.known[seq&winRingMask]
	slot.seq = seq
	if cap(slot.data) < len(payload) {
		slot.data = make([]byte, len(payload))
	} else {
		slot.data = slot.data[:len(payload)]
	}
	copy(slot.data, payload)
}

// ObserveRepair ingests a GF(2^8) repair frame covering [lo..hi] and invokes
// emit for every newly recovered missing source packet (including multi-packet
// burst recoveries via Gaussian elimination and cascading peeling).
func (d *WindowDecoder) ObserveRepair(repairID byte, lo, hi uint64, body []byte, emit func(seq uint64, payload []byte)) int {
	if lo == 0 || hi < lo || hi-lo+1 > MaxWindowSpan || len(body) < 2 {
		return 0
	}
	if hi > d.maxSeq {
		d.maxSeq = hi
	}
	cp := make([]byte, len(body))
	copy(cp, body)
	d.eqs = append(d.eqs, winEq{lo: lo, hi: hi, repairID: repairID, body: cp})
	if len(d.eqs) > maxActiveEqs {
		d.eqs = d.eqs[len(d.eqs)-maxActiveEqs:]
	}
	return d.Solve(emit)
}

// Solve attempts to resolve pending repair equations against newly arrived or
// recovered source packets.
func (d *WindowDecoder) Solve(emit func(seq uint64, payload []byte)) int {
	if len(d.eqs) == 0 {
		return 0
	}
	recovered := 0
	for {
		progress := false
		keep := d.eqs[:0]
		for _, eq := range d.eqs {
			if d.maxSeq > winRingSize-8 && eq.lo < d.maxSeq-(winRingSize-8) {
				continue
			}
			var miss [MaxWindowSpan]uint64
			nMiss := 0
			for seq := eq.lo; seq <= eq.hi; seq++ {
				if _, ok := d.getKnown(seq); !ok {
					miss[nMiss] = seq
					nMiss++
				}
			}
			if nMiss == 0 {
				continue
			}
			if nMiss == 1 {
				if payload, ok := d.recoverSingle(eq, miss[0]); ok {
					d.ObserveSource(miss[0], payload)
					if emit != nil {
						emit(miss[0], payload)
					}
					recovered++
					progress = true
					continue
				}
				continue
			}
			keep = append(keep, eq)
		}
		d.eqs = keep
		if progress {
			continue
		}
		// Multi-packet burst recovery: Cauchy GF(2^8) Gauss-Jordan elimination.
		if n := d.solveBurst(emit); n > 0 {
			recovered += n
			continue
		}
		break
	}
	return recovered
}

func (d *WindowDecoder) recoverSingle(eq winEq, missingSeq uint64) ([]byte, bool) {
	buf := make([]byte, len(eq.body))
	copy(buf, eq.body)
	var lenBuf [2]byte
	for seq := eq.lo; seq <= eq.hi; seq++ {
		if seq == missingSeq {
			continue
		}
		src, ok := d.getKnown(seq)
		if !ok {
			return nil, false
		}
		c := WindowCoeff(eq.repairID, seq)
		binary.BigEndian.PutUint16(lenBuf[:], uint16(len(src)))
		buf[0] ^= gfMul(lenBuf[0], c)
		buf[1] ^= gfMul(lenBuf[1], c)
		if len(src) > 0 && 2+len(src) <= len(buf) {
			gfAddMulSlice(buf[2:2+len(src)], src, c)
		}
	}
	inv := gfInv(WindowCoeff(eq.repairID, missingSeq))
	if inv != 1 {
		tbl := &gfMulTable[inv]
		for i := range buf {
			buf[i] = tbl[buf[i]]
		}
	}
	origLen := int(binary.BigEndian.Uint16(buf[:2]))
	if origLen > len(buf)-2 {
		return nil, false
	}
	return buf[2 : 2+origLen], true
}

func (d *WindowDecoder) solveBurst(emit func(seq uint64, payload []byte)) int {
	if len(d.eqs) < 2 {
		return 0
	}
	// Collect up to 8 distinct unknown sequences across active equations.
	const maxUnknowns = 8
	var unknowns [maxUnknowns]uint64
	uCount := 0
	addUnknown := func(seq uint64) int {
		for i := range uCount {
			if unknowns[i] == seq {
				return i
			}
		}
		if uCount >= maxUnknowns {
			return -1
		}
		unknowns[uCount] = seq
		uCount++
		return uCount - 1
	}

	// Select equations whose unknowns fit inside the bounded system.
	var selEqs []winEq
	maxBody := 0
	for _, eq := range d.eqs {
		fits := true
		prevCount := uCount
		for seq := eq.lo; seq <= eq.hi; seq++ {
			if _, ok := d.getKnown(seq); !ok {
				if addUnknown(seq) < 0 {
					fits = false
					break
				}
			}
		}
		if !fits {
			uCount = prevCount
			continue
		}
		selEqs = append(selEqs, eq)
		if len(eq.body) > maxBody {
			maxBody = len(eq.body)
		}
	}
	if len(selEqs) < 2 || uCount < 2 {
		return 0
	}

	rows := len(selEqs)
	mat := make([][]byte, rows)
	rhs := make([][]byte, rows)
	var lenBuf [2]byte
	for r, eq := range selEqs {
		row := make([]byte, uCount)
		vec := make([]byte, maxBody)
		copy(vec, eq.body)
		for seq := eq.lo; seq <= eq.hi; seq++ {
			c := WindowCoeff(eq.repairID, seq)
			if src, ok := d.getKnown(seq); ok {
				binary.BigEndian.PutUint16(lenBuf[:], uint16(len(src)))
				vec[0] ^= gfMul(lenBuf[0], c)
				vec[1] ^= gfMul(lenBuf[1], c)
				if len(src) > 0 && 2+len(src) <= len(vec) {
					gfAddMulSlice(vec[2:2+len(src)], src, c)
				}
			} else {
				for col := range uCount {
					if unknowns[col] == seq {
						row[col] = c
						break
					}
				}
			}
		}
		mat[r], rhs[r] = row, vec
	}

	// Reduced Row Echelon Form (Gauss-Jordan) over GF(2^8).
	pivRow := 0
	for col := 0; col < uCount && pivRow < rows; col++ {
		found := -1
		for r := pivRow; r < rows; r++ {
			if mat[r][col] != 0 {
				found = r
				break
			}
		}
		if found < 0 {
			continue
		}
		if found != pivRow {
			mat[pivRow], mat[found] = mat[found], mat[pivRow]
			rhs[pivRow], rhs[found] = rhs[found], rhs[pivRow]
		}
		if p := mat[pivRow][col]; p != 1 {
			inv := gfInv(p)
			tbl := &gfMulTable[inv]
			for c := col; c < uCount; c++ {
				mat[pivRow][c] = tbl[mat[pivRow][c]]
			}
			for i := range rhs[pivRow] {
				rhs[pivRow][i] = tbl[rhs[pivRow][i]]
			}
		}
		for r := range rows {
			if r == pivRow || mat[r][col] == 0 {
				continue
			}
			f := mat[r][col]
			for c := col; c < uCount; c++ {
				mat[r][c] ^= gfMul(f, mat[pivRow][c])
			}
			gfAddMulSlice(rhs[r], rhs[pivRow], f)
		}
		pivRow++
	}

	// Extract every isolated unknown (row with exactly one non-zero entry == 1).
	recovered := 0
	for r := range rows {
		col := -1
		single := true
		for c := range uCount {
			if mat[r][c] != 0 {
				if col >= 0 {
					single = false
					break
				}
				col = c
			}
		}
		if !single || col < 0 || mat[r][col] != 1 {
			continue
		}
		seq := unknowns[col]
		if _, already := d.getKnown(seq); already {
			continue
		}
		origLen := int(binary.BigEndian.Uint16(rhs[r][:2]))
		if origLen > len(rhs[r])-2 {
			continue
		}
		payload := make([]byte, origLen)
		copy(payload, rhs[r][2:2+origLen])
		d.ObserveSource(seq, payload)
		if emit != nil {
			emit(seq, payload)
		}
		recovered++
	}
	return recovered
}
