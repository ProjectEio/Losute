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
	udp           *net.UDPConn
	remote        netip.AddrPort
	remoteUA      atomic.Pointer[net.UDPAddr]
	remoteAP      atomic.Pointer[netip.AddrPort]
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
	udp, _ := conn.(*net.UDPConn)
	remote = netip.AddrPortFrom(remote.Addr().Unmap(), remote.Port())
	c := &directUDPConn{conn: conn, udp: udp, remote: remote}
	c.setRemote(remote)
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
			c.setRemote(from)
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
	_, _ = c.writeTo(c.pair.Seal(nil, nil, v.proof[:], v.tx), from)
}

func (c *directUDPConn) setRemote(remote netip.AddrPort) {
	c.remoteUA.Store(net.UDPAddrFromAddrPort(remote))
	c.remoteAP.Store(&remote)
}

// readDatagram uses the zero-allocation netip fast path on real UDP sockets and
// falls back to net.PacketConn for wrapped sockets.
func (c *directUDPConn) readDatagram(b []byte) (int, netip.AddrPort, bool, error) {
	if c.udp != nil {
		n, ap, err := c.udp.ReadFromUDPAddrPort(b)
		if err != nil {
			return 0, netip.AddrPort{}, false, err
		}
		return n, netip.AddrPortFrom(ap.Addr().Unmap(), ap.Port()), true, nil
	}
	n, addr, err := c.conn.ReadFrom(b)
	if err != nil {
		return 0, netip.AddrPort{}, false, err
	}
	udp, ok := addr.(*net.UDPAddr)
	if !ok {
		return 0, netip.AddrPort{}, false, nil
	}
	return n, netip.AddrPortFrom(udp.AddrPort().Addr().Unmap(), uint16(udp.Port)), true, nil
}

func (c *directUDPConn) writeTo(b []byte, dst netip.AddrPort) (int, error) {
	if c.udp != nil {
		return c.udp.WriteToUDPAddrPort(b, dst)
	}
	return c.conn.WriteTo(b, net.UDPAddrFromAddrPort(dst))
}

func (c *directUDPConn) Read(b []byte) (int, error) {
	for {
		n, ap, ok, err := c.readDatagram(b)
		if err != nil {
			return 0, err
		}
		if !ok {
			continue
		}
		if ap != *c.remoteAP.Load() {
			c.validatePort(ap, b[:n], time.Now())
			continue
		}
		if len(c.confirmPacket) > 0 && n == 9+c.pair.NonceSize()+c.pair.Overhead() {
			if time.Now().Before(c.confirmUntil) {
				// Kept out of the data path: the AEAD interface call makes the
				// scratch buffer escape, so only pay for it while confirming.
				var plain [64]byte
				if dec, err := c.pair.Open(plain[:0], nil, b[:n], c.rxAAD); err == nil &&
					len(dec) == 9 && dec[0] == punchNominate && binary.BigEndian.Uint64(dec[1:9]) == c.confirmCookie {
					_, _ = c.writeTo(c.confirmPacket, ap)
					continue
				}
			} else {
				c.confirmPacket = nil
			}
		}
		return n, nil
	}
}

func (c *directUDPConn) Write(b []byte) (int, error) {
	if c.udp != nil {
		return c.udp.WriteToUDPAddrPort(b, *c.remoteAP.Load())
	}
	return c.conn.WriteTo(b, c.remoteUA.Load())
}

func (c *directUDPConn) Close() error {
	if c.closed.CompareAndSwap(false, true) {
		return c.conn.Close()
	}
	return nil
}
