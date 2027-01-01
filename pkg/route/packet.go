package route

import (
	"encoding/binary"
	"errors"
	"math/bits"

	"losute/pkg/fec"
)

// A 1500-byte IPv4 packet replaces its 20-byte header with two tags.
// Large datagrams use the existing erasure-code reassembly window even
// without parity. The outer packet size stays below IPv6's minimum MTU.
const MaxPayload = 1500 - 20 + 2
const maxShardBytes = 1153
const maxWirePayload = MaxPayload + maxRelayOverhead
const header = 13 // sequence, original size, K, M, shard index
var ErrFrame = errors.New("invalid datagram or no direct path")

// Matrices are read-only after construction. The wire format bounds the
// entire table to 42 entries and does not accept arbitrary dimensions.
const maxShards = 6

var coders = func() [maxShards + 1][maxShards + 1]*fec.RSCoder {
	var table [maxShards + 1][maxShards + 1]*fec.RSCoder
	for k := 1; k <= maxShards; k++ {
		for m := 1; m <= maxShards; m++ {
			if k == 1 && m == 1 {
				continue
			}
			table[k][m], _ = fec.NewRSCoder(k, m)
		}
	}
	return table
}()

func (p Plan) valid(seq uint64, data []byte) bool {
	return p.Primary != "" && seq != 0 && len(data) > 0 && len(data) <= maxWirePayload &&
		p.K >= 1 && p.K <= maxShards && p.M >= 0 && p.M <= maxShards
}

func (p Plan) shardSize(n int) int { return (n + p.K - 1) / p.K }

// Encode the reserved prefix of K data and up to M parity frames. Keep
// the original M on the wire even when some repairs were not admitted.
func (p Plan) encode(seq uint64, data []byte, packets []Packet) error {
	size := p.shardSize(len(data))
	stride := size + header
	buf := make([]byte, len(packets)*stride)
	var parts [2 * maxShards][]byte
	for i := range packets {
		f := buf[i*stride : (i+1)*stride : (i+1)*stride]
		packets[i].Frame = f
		binary.BigEndian.PutUint64(f, seq)
		binary.BigEndian.PutUint16(f[8:], uint16(len(data)))
		f[10], f[11], f[12] = byte(p.K), byte(p.M), byte(i)
		parts[i] = f[header:]
		if i < p.K {
			copy(parts[i], data[min(i*size, len(data)):])
		}
	}
	parity := len(packets) - p.K
	if parity == 0 {
		return nil
	}
	if p.K == 1 && parity == 1 {
		copy(parts[1], data)
		return nil
	}
	// A Cauchy row depends on K and its index, not on later parity rows.
	return coders[p.K][parity].EncodeParityInto(parts[:p.K], parts[p.K:len(packets)])
}

type block struct {
	seq        uint64
	size, k, m int
	buf        []byte
	have       uint16
	done       bool
}

// Decoder holds a fixed reorder/replay window. Caller serializes Push per sender.
type Decoder struct {
	latest uint64
	window [256]block
}

// Push consumes a frame and returns a complete datagram at most once.
// Single-shard packets transfer the input's backing store to the caller.
// Multi-shard packets own a separate reconstruction buffer.
func (d *Decoder) Push(f []byte) ([]byte, int) {
	if len(f) <= header || len(f) > header+maxShardBytes {
		return nil, 0
	}
	seq := binary.BigEndian.Uint64(f)
	n := int(binary.BigEndian.Uint16(f[8:]))
	k, m, i := int(f[10]), int(f[11]), int(f[12])
	if seq == 0 || n == 0 || n > maxWirePayload || k < 1 || k > maxShards || m > maxShards || i >= m+k || len(f)-header != (n+k-1)/k {
		return nil, 0
	}
	if seq < d.latest && d.latest-seq >= uint64(len(d.window)) {
		return nil, 0
	}
	d.latest = max(seq, d.latest)
	b := &d.window[seq%uint64(len(d.window))]
	if k == 1 && m <= 1 {
		if b.seq == seq {
			return nil, 0
		}
		*b = block{seq: seq, done: true}
		return f[header:len(f):len(f)], i
	}
	if b.seq != seq {
		// One buffer holds the data and parity of an in-flight datagram.
		// Ownership of the data region moves to the caller on completion.
		// Reuse an incomplete slot's buffer when it is already large enough.
		need := (k + m) * (len(f) - header)
		var buf []byte
		if !b.done && cap(b.buf) >= need {
			buf = b.buf[:need]
		} else {
			buf = make([]byte, need)
		}
		*b = block{seq: seq, size: n, k: k, m: m, buf: buf}
	}
	if b.done || b.size != n || b.k != k || b.m != m || b.have&(1<<i) != 0 {
		return nil, 0
	}
	width := len(f) - header
	copy(b.buf[i*width:], f[header:])
	b.have |= 1 << i
	if bits.OnesCount16(b.have) < k {
		return nil, 0
	}
	buf := b.buf
	b.done, b.buf = true, nil
	recovered := k - bits.OnesCount16(b.have&((1<<k)-1))
	if recovered != 0 {
		var parts [2 * maxShards][]byte
		var out [maxShards][]byte
		for j := range k + m {
			shard := buf[j*width : (j+1)*width : (j+1)*width]
			if b.have&(1<<j) != 0 {
				parts[j] = shard
			}
			if j < k {
				out[j] = shard
			}
		}
		if err := coders[k][m].ReconstructInto(parts[:k+m], out[:k]); err != nil {
			return nil, 0
		}
	}
	return buf[:n:n], recovered
}
