package route

import (
	"encoding/binary"
	"errors"

	"losute/pkg/fec"
)

// A 1500-byte IPv4 packet replaces its 20-byte header with two tags.
// Large datagrams use the erasure-code window even without parity.
const MaxPayload = 1500 - 20 + 2
const (
	header = 13 // sequence, original size, K, M, shard index
	// Non-socket callers (e.g. simulations) only have an estimated
	// transport cost. Live writers supply the exact per-path budget.
	InitialMTU        = 1280 // IPv6 minimum link MTU
	defaultShardBytes = InitialMTU - FrameOverhead
	ShardHeader       = header
	maxShards         = 6 // Up to six data shards and six parity shards per packet.
	maxWirePayload    = MaxPayload + maxRelayOverhead
)

// An unset budget is conservative. A caller cannot advertise more space
// than the decoder accepts or less than a full block can encode.
func (v Sample) ShardLimit() int {
	if v.ShardBytes <= 0 {
		return defaultShardBytes
	}
	return min(MaxPayload, max((maxWirePayload+maxShards-1)/maxShards, v.ShardBytes))
}

var ErrFrame = errors.New("invalid datagram or no direct path")

// SplitControl uses the normal shard layout on one path without reserving
// user traffic slots. Only oversized routing and directory frames need it.
func SplitControl(seq uint64, data []byte, limit int) ([]Packet, error) {
	if seq == 0 || len(data) == 0 || len(data) > MaxPayload || limit <= 0 || limit >= len(data) {
		return nil, ErrFrame
	}
	p := Plan{K: (len(data) + limit - 1) / limit}
	if p.K > maxShards {
		return nil, ErrFrame
	}
	parts := make([]Packet, p.K)
	return parts, p.encode(seq, data, parts)
}

// The encoder and decoder share these read-only matrices.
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

// The encoder and decoder must agree on both the allowed dimensions and
// the length of every shard, including padding in the final data shard.
type shardLayout struct {
	size, k, m int
}

// PlainPayload exposes only a complete, unprotected datagram. Shards
// and window repairs must pass through the regular decoder.
func PlainPayload(frame []byte) []byte {
	if len(frame) <= header || len(frame) > header+maxWirePayload || binary.BigEndian.Uint64(frame) == 0 ||
		frame[10] != 1 || frame[11] != 0 || frame[12] != 0 ||
		int(binary.BigEndian.Uint16(frame[8:])) != len(frame)-header {
		return nil
	}
	return frame[header:]
}

func (layout shardLayout) valid() bool {
	return layout.size > 0 && layout.size <= maxWirePayload &&
		layout.k >= 1 && layout.k <= maxShards && layout.m >= 0 && layout.m <= maxShards
}

func (layout shardLayout) width() int {
	return (layout.size + layout.k - 1) / layout.k
}

func (p Plan) valid(seq uint64, data []byte) bool {
	return p.Primary != "" && seq != 0 && (shardLayout{len(data), p.K, p.M}).valid()
}

func (p Plan) shardSize(n int) int {
	return (shardLayout{n, p.K, p.M}).width()
}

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
