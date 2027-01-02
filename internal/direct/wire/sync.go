package wire

import "encoding/binary"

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
