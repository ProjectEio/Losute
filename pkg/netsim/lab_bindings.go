package netsim

import (
	"net"
)

func bindIPv4(r *natRouter) *net.UDPAddr {
	srv := &net.UDPAddr{IP: net.IPv4(198, 51, 100, 1), Port: 3478}
	src, ok := r.translateOutbound(srv)
	if !ok || !r.filterInboundIP(srv, src.IP, src.Port) {
		return nil
	}
	return src
}

// Model loss of the old IPv4 binding and two simulated seconds of
// re-gathering. A new STUN mapping still needs bidirectional checks.
type bindingCycle struct {
	routers [4]*natRouter
	mapped  [4]*net.UDPAddr
}

func (b *bindingCycle) step(l *Lab) {
	phase := l.Seconds % 20
	if phase != 4 && phase != 6 && phase != 12 && phase != 14 {
		return
	}
	i := 0
	if phase >= 12 {
		i = 3
	}
	r := b.routers[i]
	if r.cfg.Type == NATOpen {
		return
	}
	if phase == 4 || phase == 12 {
		r.ForceRebind()
		b.mapped[i] = nil
	} else {
		b.mapped[i] = bindIPv4(r)
	}
	for j, other := range b.routers {
		if j != i {
			l.pairs[i][j].reachable[1] = b.mapped[i] != nil && b.mapped[j] != nil &&
				checkUDP(r, other, b.mapped[i], b.mapped[j])
		}
	}
}

// Simultaneous outbound checks open filters. A successful inbound check
// reveals the peer-reflexive endpoint, which can differ from its STUN mapping.
// When standard ICE fails, fall back to birthday-paradox and sequential port
// prediction matching internal/direct/punch.go.
func checkUDP(x, y *natRouter, a, b *net.UDPAddr) bool {
	fromX, _ := x.translateOutbound(b)
	fromY, _ := y.translateOutbound(a)
	if y.filterInboundIP(fromX, b.IP, b.Port) {
		reply, _ := y.translateOutbound(fromX)
		if x.filterInboundIP(reply, fromX.IP, fromX.Port) {
			return true
		}
	}
	if x.filterInboundIP(fromY, a.IP, a.Port) {
		reply, _ := x.translateOutbound(fromY)
		if y.filterInboundIP(reply, fromY.IP, fromY.Port) {
			return true
		}
	}
	return checkBirthdayPunch(x, y, a, b)
}
