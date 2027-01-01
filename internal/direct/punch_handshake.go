package direct

import (
	"crypto/cipher"
	crand "crypto/rand"
	"encoding/binary"
	"net"
	"net/netip"
	"time"
)

func randomUint64() uint64 {
	var b [8]byte
	_, _ = crand.Read(b[:])
	v := binary.BigEndian.Uint64(b[:])
	if v == 0 {
		v = 1
	}
	return v
}

func sealPunch(pair cipher.AEAD, aad []byte, kind byte, cookie uint64) []byte {
	var msg [9]byte
	msg[0] = kind
	binary.BigEndian.PutUint64(msg[1:9], cookie)
	return pair.Seal(nil, nil, msg[:], aad)
}

// punchNominator owns the shared Probe/Ack -> Nominate -> Confirm handshake
// used by both runPunchScan and ascending runPunchSeqDiag.
type punchNominator struct {
	pool      *punchPool
	pair      cipher.AEAD
	txAAD     []byte
	nominated bool
	winSock   int
	winAddr   netip.AddrPort
	winUA     *net.UDPAddr
	cookie    uint64
	nomPkt    []byte
	nomSentAt time.Time
	nomTick   *time.Ticker
	nomCh     <-chan time.Time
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

func (n *punchNominator) handle(ev punchEvent, deadline *time.Timer, nomTimeout time.Duration) (net.PacketConn, netip.AddrPort, *net.UDPAddr, float64, bool) {
	if !n.nominated {
		if ev.kind != punchProbe && ev.kind != punchAck {
			return nil, netip.AddrPort{}, nil, 0, false
		}
		n.nominated = true
		n.winSock = ev.sock
		n.winAddr = ev.from
		n.winUA = net.UDPAddrFromAddrPort(ev.from)
		n.cookie = randomUint64()
		n.nomPkt = sealPunch(n.pair, n.txAAD, punchNominate, n.cookie)
		n.nomSentAt = time.Now()
		_, _ = n.pool.socks[n.winSock].WriteTo(n.nomPkt, n.winUA)
		n.nomTick = time.NewTicker(45 * time.Millisecond)
		n.nomCh = n.nomTick.C
		deadline.Reset(nomTimeout)
		return nil, netip.AddrPort{}, nil, 0, false
	}
	if ev.kind == punchConfirm && ev.sock == n.winSock && ev.from == n.winAddr && ev.cookie == n.cookie {
		rtt := float64(max(time.Millisecond, time.Since(n.nomSentAt))) / float64(time.Millisecond)
		winner := n.pool.detach(n.winSock, false)
		return winner, n.winAddr, n.winUA, rtt, true
	}
	return nil, netip.AddrPort{}, nil, 0, false
}

// punchRespond handles the controlled/responder side shared verbatim by
// runPunchSpray and descending runPunchSeqDiag.
func punchRespond(pool *punchPool, pair cipher.AEAD, txAAD, rxAAD []byte, ev punchEvent, localType, remoteType string) (punchResult, bool) {
	sock := pool.socks[ev.sock]
	fromUA := net.UDPAddrFromAddrPort(ev.from)
	switch ev.kind {
	case punchProbe:
		_, _ = sock.WriteTo(sealPunch(pair, txAAD, punchAck, 0), fromUA)
	case punchNominate:
		confirmPkt := sealPunch(pair, txAAD, punchConfirm, ev.cookie)
		_, _ = sock.WriteTo(confirmPkt, fromUA)
		winner := pool.detach(ev.sock, false)
		return punchResult{
			conn: &directUDPConn{
				conn:          winner,
				remote:        ev.from,
				remoteUA:      fromUA,
				pair:          pair,
				rxAAD:         rxAAD,
				confirmCookie: ev.cookie,
				confirmPacket: confirmPkt,
				confirmUntil:  time.Now().Add(2 * time.Second),
			},
			rttMS:      20,
			localType:  localType,
			remoteType: remoteType,
		}, true
	}
	return punchResult{}, false
}
