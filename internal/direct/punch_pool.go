package direct

import (
	"crypto/cipher"
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"sync"
	"time"
)

type punchEvent struct {
	sock   int
	from   netip.AddrPort
	kind   byte
	cookie uint64
}

type punchPool struct {
	socks  []net.PacketConn
	pair   cipher.AEAD
	rxAAD  []byte
	events chan punchEvent
	stop   chan struct{}
	wg     sync.WaitGroup
}

func newPunchPool(pair cipher.AEAD, rxAAD []byte) *punchPool {
	return &punchPool{
		pair:   pair,
		rxAAD:  rxAAD,
		events: make(chan punchEvent, 256),
		stop:   make(chan struct{}),
	}
}

func (pl *punchPool) add(conn net.PacketConn) {
	idx := len(pl.socks)
	pl.socks = append(pl.socks, conn)
	pl.wg.Add(1)
	go pl.readLoop(idx, conn)
}

func (pl *punchPool) readLoop(idx int, conn net.PacketConn) {
	defer pl.wg.Done()
	var buf [256]byte
	var plain [64]byte
	for {
		n, addr, err := conn.ReadFrom(buf[:])
		if err != nil {
			select {
			case <-pl.stop:
				return
			default:
			}
			var ne net.Error
			if errors.As(err, &ne) && ne.Timeout() {
				continue
			}
			return
		}
		udp, ok := addr.(*net.UDPAddr)
		if !ok {
			continue
		}
		data, err := pl.pair.Open(plain[:0], nil, buf[:n], pl.rxAAD)
		if err != nil || len(data) != 9 {
			continue
		}
		ap := netip.AddrPortFrom(udp.AddrPort().Addr().Unmap(), uint16(udp.Port))
		if !ap.Addr().Is4() || ap.Port() == 0 {
			continue
		}
		ev := punchEvent{
			sock:   idx,
			from:   ap,
			kind:   data[0],
			cookie: binary.BigEndian.Uint64(data[1:9]),
		}
		select {
		case pl.events <- ev:
		case <-pl.stop:
			return
		default:
		}
	}
}

// miss releases all readers before another attempt can reuse the base socket.
func (pl *punchPool) miss(keepBase bool) (punchResult, bool) {
	pl.detach(-1, keepBase)
	return punchResult{}, false
}

// detach stops all reader goroutines, closes non-kept sockets, and restores
// blocking reads on any kept socket (winIdx >= 0 or socket 0 if keepBase).
func (pl *punchPool) detach(winIdx int, keepBase bool) net.PacketConn {
	close(pl.stop)
	past := time.Now().Add(-time.Second)
	for i, c := range pl.socks {
		if i == winIdx || (keepBase && i == 0) {
			_ = c.SetReadDeadline(past)
		} else {
			_ = c.Close()
		}
	}
	pl.wg.Wait()
	var winner net.PacketConn
	if winIdx >= 0 && winIdx < len(pl.socks) {
		winner = pl.socks[winIdx]
		_ = winner.SetReadDeadline(time.Time{})
	}
	if keepBase && winIdx != 0 && len(pl.socks) > 0 {
		_ = pl.socks[0].SetReadDeadline(time.Time{})
	}
	return winner
}
