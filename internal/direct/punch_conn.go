package direct

import (
	"crypto/cipher"
	"crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"sync/atomic"
	"time"

	"losute/internal/direct/wire"
)

// directUDPConn adapts a hole-punched net.PacketConn + verified remote peer
// endpoint to the io.ReadWriteCloser interface used by livePath.
type directUDPConn struct {
	conn          net.PacketConn
	remote        netip.AddrPort
	remoteUA      atomic.Pointer[net.UDPAddr]
	retryBudget   atomic.Int64
	rebind        portValidation
	pair          cipher.AEAD
	rxAAD         []byte
	confirmCookie uint64
	confirmPacket []byte
	confirmUntil  time.Time
	closed        atomic.Bool
}

func newDirectUDPConn(conn net.PacketConn, remote netip.AddrPort) *directUDPConn {
	tuneSocketBuffers(conn)
	c := &directUDPConn{conn: conn, remote: remote}
	c.remoteUA.Store(net.UDPAddrFromAddrPort(remote))
	return c
}

// Owned by the socket reader. Snapshot the writer's most recent heartbeat
// timeout once per challenge so later jitter cannot extend a pending proof.
type portValidation struct {
	tx, rx      []byte
	candidate   netip.AddrPort
	proof       [wire.PathProofSize]byte
	until, next time.Time
	retry       time.Duration
	migrated    func()
}

// A replayed heartbeat can at most elicit a small, rate-limited challenge.
// Changing the destination requires a fresh response from that exact port
// under this connection's peer key, direction and generation.
func (c *directUDPConn) validatePort(from netip.AddrPort, packet []byte, now time.Time) {
	v := &c.rebind
	if len(v.rx) == 0 || from.Addr() != c.remote.Addr() || from.Port() < 1024 {
		return
	}
	pending := now.Before(v.until)
	if pending && from != v.candidate {
		return
	}
	plain, err := c.pair.Open(nil, nil, packet, v.rx)
	if err != nil || len(plain) == 0 {
		return
	}
	if pending && len(plain) == wire.PathProofSize && plain[0] == wire.PathResponse {
		plain[0] = wire.PathChallenge
		if [wire.PathProofSize]byte(plain) == v.proof {
			c.remoteUA.Store(net.UDPAddrFromAddrPort(from))
			v.until = time.Time{}
			v.migrated()
		}
		return
	}
	if plain[0] != wire.Ping || len(plain) < 9+wire.ReportSize || now.Before(v.next) {
		return
	}
	if !pending {
		v.retry = max(2*interval, time.Duration(c.retryBudget.Load()))
		v.candidate, v.until = from, now.Add(max(retryBase, 2*v.retry))
		v.proof[0] = wire.PathChallenge
		rand.Read(v.proof[1:])
	}
	v.next = now.Add(v.retry)
	_, _ = c.conn.WriteTo(c.pair.Seal(nil, nil, v.proof[:], v.tx), net.UDPAddrFromAddrPort(from))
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
		current := c.remoteUA.Load()
		if ap != current.AddrPort() {
			c.validatePort(ap, b[:n], time.Now())
			continue
		}
		if len(c.confirmPacket) > 0 && time.Now().Before(c.confirmUntil) &&
			n == 9+c.pair.NonceSize()+c.pair.Overhead() {
			if dec, err := c.pair.Open(plain[:0], nil, b[:n], c.rxAAD); err == nil &&
				len(dec) == 9 && dec[0] == punchNominate && binary.BigEndian.Uint64(dec[1:9]) == c.confirmCookie {
				_, _ = c.conn.WriteTo(c.confirmPacket, current)
				continue
			}
		}
		return n, nil
	}
}

func (c *directUDPConn) Write(b []byte) (int, error) {
	return c.conn.WriteTo(b, c.remoteUA.Load())
}

func (c *directUDPConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		return c.conn.Close()
	}
	return nil
}
