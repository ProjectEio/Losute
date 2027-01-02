package direct

import (
	"crypto/cipher"
	"encoding/binary"
	"net"
	"net/netip"
	"time"

	"losute/internal/direct/wire"
)

func sealPunch(pair cipher.AEAD, aad []byte, kind byte, cookie uint64) []byte {
	var msg [9]byte
	msg[0] = kind
	binary.BigEndian.PutUint64(msg[1:9], cookie)
	return pair.Seal(nil, nil, msg[:], aad)
}

// punchNominator owns the shared Probe/Ack -> Nominate -> Confirm handshake.
type punchNominator struct {
	pool        *punchPool
	pair        cipher.AEAD
	txAAD       []byte
	fixedWindow bool
	nominated   bool
	winSock     int
	winAddr     netip.AddrPort
	winUA       *net.UDPAddr
	cookie      uint64
	nomPkt      []byte
	nomSentAt   time.Time
	nomTick     *time.Ticker
	nomCh       <-chan time.Time
}

func (n *punchNominator) stop() {
	if n.nomTick != nil {
		n.nomTick.Stop()
	}
}

func (n *punchNominator) resend() {
	if n.nominated {
		_, _ = n.pool.socks[n.winSock].WriteTo(n.nomPkt, n.winUA)
	}
}

func (n *punchNominator) handle(ev punchEvent, deadline *time.Timer, nomTimeout time.Duration) (punchResult, bool) {
	if !n.nominated {
		if ev.kind != punchProbe && ev.kind != punchAck {
			return punchResult{}, false
		}
		n.nominated = true
		n.winSock = ev.sock
		n.winAddr = ev.from
		n.winUA = net.UDPAddrFromAddrPort(ev.from)
		n.cookie = wire.RandomID()
		n.nomPkt = sealPunch(n.pair, n.txAAD, punchNominate, n.cookie)
		n.nomSentAt = time.Now()
		_, _ = n.pool.socks[n.winSock].WriteTo(n.nomPkt, n.winUA)
		n.nomTick = time.NewTicker(45 * time.Millisecond)
		n.nomCh = n.nomTick.C
		// A partial handshake must not desynchronize scheduled role changes.
		if !n.fixedWindow {
			deadline.Reset(nomTimeout)
		}
		return punchResult{}, false
	}
	if ev.kind == punchConfirm && ev.sock == n.winSock && ev.from == n.winAddr && ev.cookie == n.cookie {
		rtt := float64(max(time.Millisecond, time.Since(n.nomSentAt))) / float64(time.Millisecond)
		winner := n.pool.detach(n.winSock, false)
		return punchResult{
			conn:  newDirectUDPConn(winner, n.winAddr),
			rttMS: rtt,
		}, true
	}
	return punchResult{}, false
}

// Paired attempts report the same transport type at both ends.
func (n *punchNominator) paired(ev punchEvent, nominate bool, deadline *time.Timer, timeout time.Duration, label string) (punchResult, bool) {
	if !nominate {
		return n.pool.respond(n.txAAD, ev, label, label)
	}
	result, ok := n.handle(ev, deadline, timeout)
	if ok {
		result.localType, result.remoteType = label, label
	}
	return result, ok
}

func (pl *punchPool) respond(txAAD []byte, ev punchEvent, localType, remoteType string) (punchResult, bool) {
	sock := pl.socks[ev.sock]
	fromUA := net.UDPAddrFromAddrPort(ev.from)
	switch ev.kind {
	case punchProbe:
		_, _ = sock.WriteTo(sealPunch(pl.pair, txAAD, punchAck, 0), fromUA)
	case punchNominate:
		confirmPkt := sealPunch(pl.pair, txAAD, punchConfirm, ev.cookie)
		_, _ = sock.WriteTo(confirmPkt, fromUA)
		winner := pl.detach(ev.sock, false)
		c := newDirectUDPConn(winner, ev.from)
		c.pair, c.rxAAD = pl.pair, pl.rxAAD
		c.confirmCookie, c.confirmPacket = ev.cookie, confirmPkt
		c.confirmUntil = time.Now().Add(2 * time.Second)
		return punchResult{
			conn:       c,
			rttMS:      20,
			localType:  localType,
			remoteType: remoteType,
		}, true
	}
	return punchResult{}, false
}
