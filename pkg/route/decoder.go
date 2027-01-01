package route

import (
	"encoding/binary"
	"math/bits"
)

// Decoder holds a fixed reorder/replay window. Caller serializes Push per sender.
type Decoder struct {
	latest uint64
	window [256]block
}

type block struct {
	seq uint64
	shardLayout
	buf  []byte
	have uint16
	done bool
}

// Push consumes a frame and returns a complete datagram at most once.
// A single shard or duplicate can borrow the input frame. Reassembled
// packets own their data and remain valid when their window slot is reused.
func (d *Decoder) Push(frame []byte) ([]byte, int) {
	// Validate the entire frame before advancing the replay window.
	if len(frame) <= header || len(frame) > header+maxShardBytes {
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
	if seq < d.latest && d.latest-seq >= uint64(len(d.window)) {
		return nil, 0
	}
	d.latest = max(seq, d.latest)
	b := &d.window[seq%uint64(len(d.window))]
	if b.seq == seq {
		if b.done || b.shardLayout != layout || b.have&(1<<index) != 0 {
			return nil, 0
		}
	} else if layout.k == 1 && layout.m <= 1 {
		// A single data shard and its optional copy are already complete.
		*b = block{seq: seq, done: true}
		return shard, index
	} else {
		b.start(seq, layout, len(shard))
	}
	return b.add(index, shard)
}

func (b *block) start(seq uint64, layout shardLayout, width int) {
	// Only incomplete blocks retain a buffer. Completed blocks transfer
	// ownership to the caller before this slot can be reused.
	need := (layout.k + layout.m) * width
	buf := b.buf
	if cap(buf) < need {
		buf = make([]byte, need)
	}
	*b = block{seq: seq, shardLayout: layout, buf: buf[:need]}
}

func (b *block) add(index int, shard []byte) ([]byte, int) {
	width := len(shard)
	copy(b.buf[index*width:], shard)
	b.have |= 1 << index
	if bits.OnesCount16(b.have) < b.k {
		return nil, 0
	}
	buf := b.buf
	b.done, b.buf = true, nil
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
