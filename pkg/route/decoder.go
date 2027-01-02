package route

import (
	"encoding/binary"
	"math/bits"
	"slices"
	"sync"

	"losute/pkg/fec"
)

const seenBits = 2048

type recoveredDatagram struct {
	seq  uint64
	data []byte
}

// Completed packets cost one bit. Only groups awaiting additional shards
// retain a block, and all layouts share one sequence lifetime.
type Decoder struct {
	latest    uint64
	seen      [seenBits / 64]uint64
	window    [seenBits]*block
	winFEC    *fec.WindowDecoder
	recovered []recoveredDatagram
}

type block struct {
	shardLayout
	buf  []byte
	have uint16
}

// Reassembly storage lives until the final consumer releases it. A block
// cannot be recycled by advancing the decoder after it leaves the window.
var blocks = sync.Pool{New: func() any { return new(block) }}

type Datagram struct {
	Data      []byte
	Seq       uint64 // source packet sequence number (set on intact & window-recovered packets)
	Recovered int
	owner     *block
}

// DrainRecovered returns any additional datagrams simultaneously recovered by
// a cross-packet sliding-window FEC burst solve.
func (d *Decoder) DrainRecovered() (Datagram, bool) {
	if len(d.recovered) == 0 {
		return Datagram{}, false
	}
	item := d.recovered[0]
	copy(d.recovered, d.recovered[1:])
	d.recovered[len(d.recovered)-1] = recoveredDatagram{}
	d.recovered = d.recovered[:len(d.recovered)-1]
	return Datagram{Data: item.data, Seq: item.seq, Recovered: 1}, true
}

func (d *Decoder) recordRecovered(seq uint64, payload []byte) {
	if seq == 0 || d.isSeen(seq) {
		return
	}
	d.advance(seq)
	d.markSeen(seq)
	d.recovered = append(d.recovered, recoveredDatagram{seq: seq, data: slices.Clone(payload)})
}

// Release ends the caller's ownership. The data must not be used after this.
func (p *Datagram) Release() {
	if p.owner != nil {
		blocks.Put(p.owner)
	}
	*p = Datagram{}
}

func (d *Decoder) retire(i uint64) {
	if b := d.window[i]; b != nil {
		d.window[i] = nil
		blocks.Put(b)
	}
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
		for i := range d.window {
			d.retire(uint64(i))
		}
	} else {
		for s := d.latest; s < seq; {
			s++
			idx := s % seenBits
			d.retire(idx)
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
	packet := d.Take(frame)
	data, n := packet.Data, packet.Recovered
	if packet.owner != nil {
		data = slices.Clone(data)
		packet.Release()
	}
	return data, n
}

// Take returns a datagram for immediate use or ownership transfer to a
// writer. Call Release once after consumption. Plain packets borrow frame.
func (d *Decoder) Take(frame []byte) Datagram {
	// Validate the entire frame before advancing the replay window.
	if len(frame) <= header || len(frame) > header+MaxPayload+2 {
		return Datagram{}
	}
	seq := binary.BigEndian.Uint64(frame)
	// Cross-packet sliding-window GF(2^8) RLC repair frame (k == 0).
	if frame[10] == 0 {
		maxLen := int(binary.BigEndian.Uint16(frame[8:]))
		span := int(frame[11])
		repairID := frame[12]
		body := frame[header:]
		if seq == 0 || span < 1 || span > fec.MaxWindowSpan || uint64(span) > seq || repairID == 0 || len(body) != 2+maxLen {
			return Datagram{}
		}
		if d.winFEC == nil {
			d.winFEC = new(fec.WindowDecoder)
		}
		lo := seq - uint64(span) + 1
		d.winFEC.ObserveRepair(repairID, lo, seq, body, d.recordRecovered)
		if dgram, ok := d.DrainRecovered(); ok {
			return dgram
		}
		return Datagram{}
	}
	if len(frame) > header+MaxPayload {
		return Datagram{}
	}
	layout := shardLayout{
		size: int(binary.BigEndian.Uint16(frame[8:])),
		k:    int(frame[10]),
		m:    int(frame[11]),
	}
	index := int(frame[12])
	shard := frame[header:len(frame):len(frame)]
	if seq == 0 || !layout.valid() || index >= layout.k+layout.m || len(shard) != layout.width() {
		return Datagram{}
	}
	if d.isSeen(seq) {
		return Datagram{}
	}
	d.advance(seq)
	slot := &d.window[seq%seenBits]
	b := *slot
	if layout.k == 1 && layout.m <= 1 {
		if b != nil {
			return Datagram{}
		}
		d.markSeen(seq)
		if d.winFEC == nil {
			d.winFEC = new(fec.WindowDecoder)
		}
		d.winFEC.ObserveSource(seq, shard)
		d.winFEC.Solve(d.recordRecovered)
		return Datagram{Data: shard, Seq: seq, Recovered: index}
	}
	if b == nil {
		b = blocks.Get().(*block)
		size := (layout.k + layout.m) * len(shard)
		b.buf = slices.Grow(b.buf[:0], size)[:size]
		b.shardLayout, b.have = layout, 0
		*slot = b
	} else if b.shardLayout != layout || b.have&(1<<index) != 0 {
		return Datagram{}
	}
	out, missing := b.add(index, shard)
	if out == nil {
		return Datagram{}
	}
	d.markSeen(seq)
	*slot = nil
	return Datagram{Data: out, Recovered: missing, owner: b}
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
