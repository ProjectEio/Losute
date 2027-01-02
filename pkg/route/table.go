package route

import (
	"encoding/binary"
	"math"
	"math/bits"
	"strconv"
	"strings"
)

// A four-byte row also carries the primary ICE protocol on this edge.
// Keep sub-millisecond precision on a LAN without truncating long WAN RTTs.
type Transport uint8

var names = [...]string{"udp4", "udp6", "tcp4", "tcp6"}

// The channel suffix is local to one hop. Routing announcements only
// need the transport and address family, so a socket swap is not a new route.
func NetworkOf(channel string) string {
	network, _, _ := strings.Cut(channel, "#")
	return network
}

func ChannelName(network string, index int) string {
	if index == 1 {
		return network
	}
	return network + "#" + strconv.Itoa(index)
}

// A transport has exactly one canonical spelling per channel. Reject aliases
// before the name is used as an authentication context or a map key.
func ParseChannel(name string) (network string, index int) {
	network, suffix, numbered := strings.Cut(name, "#")
	if !numbered {
		return network, 1
	}
	index, err := strconv.Atoi(suffix)
	if err != nil || index < 2 || index > MaxChannels || suffix[0] < '1' {
		return "", 0
	}
	return network, index
}

func (n Transport) String() string { return names[n] }

func encodeRTT(ms float64) uint32 {
	switch {
	case ms <= 0:
		return 0
	case ms < 8:
		return uint32(max(1, math.Round(ms*16)))
	case ms < 136:
		return 128 + uint32(math.Round((ms-8)*2))
	case ms < 520:
		return 384 + uint32(math.Round(ms-136))
	default:
		return 768 + uint32(min(255, math.Round((ms-520)/16)))
	}
}

func decodeRTT(code uint32) float64 {
	switch {
	case code < 128:
		return float64(code) / 16
	case code < 384:
		return 8 + float64(code-128)/2
	case code < 768:
		return 136 + float64(code-384)
	default:
		return 520 + float64(code-768)*16
	}
}

func (b Branch) packed() uint32 {
	if b.Cost <= 0 {
		return 0
	}
	cost := uint32(max(1, min(4095, math.Round(b.Cost))))
	return uint32(b.Parent)<<24 | cost<<12 | uint32(b.Network)<<10 | encodeRTT(b.RTT)
}

func (b *Branch) unpack(slot byte, value uint32) bool {
	parent := byte(value >> 24)
	cost := (value >> 12) & 4095
	if parent > LastSlot || parent == slot || cost == 0 {
		return false
	}
	*b = Branch{
		Parent:  parent,
		Network: Transport(value >> 10 & 3),
		Leg:     Leg{Cost: float64(cost), RTT: decodeRTT(value & 1023)},
	}
	return true
}

const slotMask = 32

var zeroMask [slotMask]byte

// A count, occupied-slot bitmap, then one four-byte row per destination.
// 8 predecessor bits, 12 cost bits, 2 transport bits and 10 RTT bits.
// A full advertisement fits in a single IPv6-safe heartbeat.
func (t *Tree) AppendTo(buf []byte) []byte {
	start := len(buf)
	buf = append(buf, 0)
	for slot := 1; slot <= LastSlot; slot++ {
		b := &t[slot]
		if b.Cost <= 0 {
			continue
		}
		if buf[start] == 0 {
			buf = append(buf, zeroMask[:]...)
		}
		buf[start]++
		buf[start+1+slot/8] |= 1 << (slot % 8)
		buf = binary.BigEndian.AppendUint32(buf, b.packed())
	}
	return buf
}

func TableSize(count byte) int {
	if count == 0 {
		return 1
	}
	return 1 + slotMask + 4*int(count)
}

// Decode into a temporary tree. A partial or malformed update cannot
// replace the last confirmed routing table.
func (t *Tree) Decode(raw []byte) bool {
	if len(raw) == 0 || raw[0] >= LastSlot || len(raw) != TableSize(raw[0]) {
		return false
	}
	*t = Tree{}
	if raw[0] == 0 {
		return true
	}
	mask, rows := raw[1:1+slotMask], raw[1+slotMask:]
	if mask[0]&1 != 0 || mask[slotMask-1]&0x80 != 0 {
		return false
	}
	for i, word := range mask {
		for word != 0 {
			if len(rows) == 0 {
				return false
			}
			slot := byte(8*i + bits.TrailingZeros8(word))
			word &= word - 1
			if !t[slot].unpack(slot, binary.BigEndian.Uint32(rows)) {
				return false
			}
			rows = rows[4:]
		}
	}
	return len(rows) == 0
}

// Changes use explicit slots so a one-row update costs six bytes.
// An all-zero row withdraws a destination. Compare the on-wire values
// to avoid spending bandwidth on sub-quantization jitter.
func (t *Tree) AppendDelta(buf []byte, base *Tree) []byte {
	start := len(buf)
	buf = append(buf, 0)
	for i := 1; i <= LastSlot; i++ {
		if t[i] == base[i] {
			continue
		}
		next := t[i].packed()
		if next == base[i].packed() {
			continue
		}
		buf[start]++
		buf = binary.BigEndian.AppendUint32(append(buf, byte(i)), next)
	}
	return buf
}

func DeltaSize(count byte) int { return 1 + 5*int(count) }

// Validate into a copy. No prefix of a malformed update may change the
// table against which the next valid delta will be applied.
func (t *Tree) ApplyDelta(raw []byte) bool {
	if len(raw) == 0 || raw[0] == 0 || raw[0] >= LastSlot || len(raw) != DeltaSize(raw[0]) {
		return false
	}
	next := *t
	var prev byte
	for data := raw[1:]; len(data) > 0; data = data[5:] {
		slot := data[0]
		if slot <= prev || slot > LastSlot {
			return false
		}
		prev = slot
		value := binary.BigEndian.Uint32(data[1:])
		if value == 0 {
			next[slot] = Branch{}
			continue
		}
		if !next[slot].unpack(slot, value) {
			return false
		}
	}
	// At least the advertising member's own slot has to remain empty.
	for i := 1; i <= LastSlot; i++ {
		if next[i].Cost == 0 {
			*t = next
			return true
		}
	}
	return false
}
