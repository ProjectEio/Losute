package wire

import (
	"crypto/rand"
	"encoding/binary"
)

// RandomID returns a nonzero random identifier for a probe or handshake.
func RandomID() uint64 {
	var b [8]byte
	_, _ = rand.Read(b[:])
	v := binary.BigEndian.Uint64(b[:])
	if v == 0 {
		v = 1
	}
	return v
}
