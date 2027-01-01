package direct

import (
	"crypto/cipher"
	"encoding/binary"
	"net"
	"net/netip"
	"sync/atomic"
	"time"
)

// directUDPConn adapts a hole-punched net.PacketConn + verified remote peer
// endpoint to the io.ReadWriteCloser interface used by livePath.
type directUDPConn struct {
	conn          net.PacketConn
	remote        netip.AddrPort
	remoteUA      *net.UDPAddr
	pair          cipher.AEAD
	rxAAD         []byte
	confirmCookie uint64
	confirmPacket []byte
	confirmUntil  time.Time
	closed        atomic.Bool
}

func (c *directUDPConn) Read(b []byte) (int, error) {
	var plain [64]byte
	for {
		n, addr, err := c.conn.ReadFrom(b)
		if err != nil {
			return 0, err
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		ap := netip.AddrPortFrom(udp.AddrPort().Addr().Unmap(), uint16(udp.Port))
		if ap != c.remote {
			continue
		}
		if len(c.confirmPacket) > 0 && time.Now().Before(c.confirmUntil) &&
			n == 9+c.pair.NonceSize()+c.pair.Overhead() {
			if dec, err := c.pair.Open(plain[:0], nil, b[:n], c.rxAAD); err == nil &&
				len(dec) == 9 && dec[0] == punchNominate && binary.BigEndian.Uint64(dec[1:9]) == c.confirmCookie {
				_, _ = c.conn.WriteTo(c.confirmPacket, c.remoteUA)
				continue
			}
		}
		return n, nil
	}
}

func (c *directUDPConn) Write(b []byte) (int, error) {
	return c.conn.WriteTo(b, c.remoteUA)
}

func (c *directUDPConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		return c.conn.Close()
	}
	return nil
}
