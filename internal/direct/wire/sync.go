package wire

import (
	"encoding/binary"
	"math/bits"
)

// An acknowledgement repeats the transfer sequence and fragment index.
// A data frame additionally includes the total number of fragments.
const (
	syncIndex   = 1 + 8
	SyncAckSize = syncIndex + 2
	SyncHeader  = SyncAckSize + 2
)

func PutSyncHeader(frame []byte, seq uint64, index, count int) {
	frame[0] = Sync
	binary.BigEndian.PutUint64(frame[1:], seq)
	binary.BigEndian.PutUint16(frame[syncIndex:], uint16(index))
	binary.BigEndian.PutUint16(frame[SyncAckSize:], uint16(count))
}

// SyncPosition reads the common prefix after the caller checks its frame size.
func SyncPosition(frame []byte) (uint64, int) {
	return binary.BigEndian.Uint64(frame[1:]), int(binary.BigEndian.Uint16(frame[syncIndex:]))
}

func SyncCount(frame []byte) int { return int(binary.BigEndian.Uint16(frame[SyncAckSize:])) }

// AckSync reuses the received header. The reassembly buffer may still hold
// the payload, so do not retain writable capacity beyond the acknowledgement.
func AckSync(frame []byte) []byte {
	frame[0] = Ack
	return frame[:SyncAckSize:SyncAckSize]
}

// Slots is a fixed-size member selection indexed by the assigned address byte.
type Slots [32]byte

func (t *Slots) Add(slot byte)      { t[slot/8] |= 1 << (slot % 8) }
func (t *Slots) Has(slot byte) bool { return t[slot/8]&(1<<(slot%8)) != 0 }

func (t *Slots) All(yield func(byte) bool) {
	for i, word := range t {
		for word != 0 {
			if !yield(byte(8*i + bits.TrailingZeros8(word))) {
				return
			}
			word &= word - 1
		}
	}
}

func (t *Slots) Intersects(other Slots) bool {
	for i, word := range t {
		if word&other[i] != 0 {
			return true
		}
	}
	return false
}
