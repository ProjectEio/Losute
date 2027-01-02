package route

import (
	"encoding/binary"
	"math/bits"
)

const seenBits = 2048

// Completed packets cost one bit. Only groups awaiting additional shards
// retain a block, and all layouts share one sequence lifetime.
type Decoder struct {
	latest uint64
	seen   [seenBits / 64]uint64
	window [seenBits]*block
}

type block struct {
	shardLayout
	buf  []byte
	have uint16
}

func (d *Decoder) isSeen(seq uint64) bool {
	if seq > d.latest {
		return false
	}
	if d.latest-seq >= seenBits {
		return true
	}
	idx := seq % seenBits
	return d.seen[idx>>6]&(1<<(idx&63)) != 0
}

func (d *Decoder) advance(seq uint64) {
	if seq <= d.latest {
		return
	}
	gap := seq - d.latest
	if gap >= seenBits {
		clear(d.seen[:])
		clear(d.window[:])
	} else {
		for s := d.latest; s < seq; {
			s++
			idx := s % seenBits
			d.window[idx] = nil
			d.seen[idx>>6] &^= 1 << (idx & 63)
		}
	}
	d.latest = seq
}

func (d *Decoder) markSeen(seq uint64) {
	idx := seq % seenBits
	d.seen[idx>>6] |= 1 << (idx & 63)
}

// Push consumes a frame and returns a complete datagram at most once.
// A single shard or duplicate can borrow the input frame. Reassembled
// packets own their data and remain valid when their window slot is reused.
func (d *Decoder) Push(frame []byte) ([]byte, int) {
	// Validate the entire frame before advancing the replay window.
	if len(frame) <= header || len(frame) > header+MaxPayload {
		return nil, 0
	}
	seq := binary.BigEndian.Uint64(frame)
	layout := shardLayout{
		size: int(binary.BigEndian.Uint16(frame[8:])),
		k:    int(frame[10]),
		m:    int(frame[11]),
	}
	index := int(frame[12])
	shard := frame[header:len(frame):len(frame)]
	if seq == 0 || !layout.valid() || index >= layout.k+layout.m || len(shard) != layout.width() {
		return nil, 0
	}
	if d.isSeen(seq) {
		return nil, 0
	}
	d.advance(seq)
	slot := &d.window[seq%seenBits]
	b := *slot
	if layout.k == 1 && layout.m <= 1 {
		if b != nil {
			return nil, 0
		}
		d.markSeen(seq)
		return shard, index
	}
	if b == nil {
		b = &block{shardLayout: layout, buf: make([]byte, (layout.k+layout.m)*len(shard))}
		*slot = b
	} else if b.shardLayout != layout || b.have&(1<<index) != 0 {
		return nil, 0
	}
	out, missing := b.add(index, shard)
	if out != nil {
		d.markSeen(seq)
		*slot = nil
	}
	return out, missing
}

func (b *block) add(index int, shard []byte) ([]byte, int) {
	width := len(shard)
	copy(b.buf[index*width:], shard)
	b.have |= 1 << index
	if bits.OnesCount16(b.have) < b.k {
		return nil, 0
	}
	buf := b.buf

	missing := b.k - bits.OnesCount16(b.have&((1<<b.k)-1))
	if missing != 0 && b.reconstruct(buf, width) != nil {
		return nil, 0
	}
	return buf[:b.size:b.size], missing
}

func (b *block) reconstruct(buf []byte, width int) error {
	var parts [2 * maxShards][]byte
	var out [maxShards][]byte
	for i := range b.k + b.m {
		shard := buf[i*width : (i+1)*width : (i+1)*width]
		if b.have&(1<<i) != 0 {
			parts[i] = shard
		}
		if i < b.k {
			out[i] = shard
		}
	}
	return coders[b.k][b.m].ReconstructInto(parts[:b.k+b.m], out[:b.k])
}
