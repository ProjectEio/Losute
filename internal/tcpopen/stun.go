package tcpopen

import (
	"encoding/binary"
	"io"
	"net/netip"

	"losute/pkg/stun"
)

// STUN over TCP carries one STUN message at a time. Its length excludes the
// 20-byte header. Refuse oversized replies before reading the body.
func exchange(c io.ReadWriter) (netip.AddrPort, error) {
	var none netip.AddrPort
	tx := stun.NewTxID()
	request := stun.BuildBindingRequest(tx)
	if n, err := c.Write(request); err != nil {
		return none, err
	} else if n != len(request) {
		return none, io.ErrShortWrite
	}
	var buf [2048]byte
	if _, err := io.ReadFull(c, buf[:stun.HeaderSize]); err != nil {
		return none, err
	}
	n := stun.HeaderSize + int(binary.BigEndian.Uint16(buf[2:4]))
	if n > len(buf) || n%4 != 0 || !stun.IsSTUNPacket(buf[:stun.HeaderSize]) {
		return none, stun.ErrNotSTUN
	}
	if _, err := io.ReadFull(c, buf[stun.HeaderSize:n]); err != nil {
		return none, err
	}
	got, m, err := stun.ParseBindingResponse(buf[:n])
	if err != nil {
		return none, err
	}
	if got != tx {
		return none, stun.ErrTxMismatch
	}
	ep := m.AddrPort()
	if !ep.Addr().IsValid() || ep.Port() == 0 {
		return none, stun.ErrNoMapped
	}
	return netip.AddrPortFrom(ep.Addr().Unmap(), ep.Port()), nil
}
