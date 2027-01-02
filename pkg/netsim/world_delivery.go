package netsim

import (
	"bytes"
	"net"
	"net/netip"
	"time"
)

func (w *World) sendFromRouter(src *natRouter, payload []byte, addr net.Addr) {
	if w.closed.Load() {
		return
	}
	w.sent.Add(1)

	dst, udp := destination(addr)
	if !udp {
		src = src.conn.tcp
	}
	if src == nil {
		w.droppedLinkDown.Add(1)
		return
	}
	from := src.outboundAt(dst, time.Now())
	if !from.IsValid() {
		w.droppedLinkDown.Add(1)
		return
	}
	w.mu.RLock()
	to := w.routersByIP[dst.Addr()]
	w.mu.RUnlock()
	if !udp && to != nil {
		to = to.conn.tcp
	}
	if to == nil {
		w.droppedLinkDown.Add(1)
		return
	}

	// Both address families share the same modeled access link.
	link := w.getLink(src.cfg.PublicIP, to.cfg.PublicIP)
	outcome := link.evaluate(len(payload), udp)
	if outcome.dropped {
		w.recordDrop(outcome.dropReason)
		return
	}

	// Duplicate deliveries share the immutable payload. Convert the source
	// to an independently owned net.Addr only when the packet is admitted.
	data := bytes.Clone(payload)
	deliver := func() { w.deliver(to, from, dst, udp, data) }
	time.AfterFunc(outcome.delay, deliver)
	if outcome.duplicate {
		time.AfterFunc(outcome.delay+outcome.dupExtraDelay, deliver)
	}
}

// Virtual destinations are numeric. Never invoke a host DNS resolver.
func destination(addr net.Addr) (netip.AddrPort, bool) {
	switch a := addr.(type) {
	case *net.UDPAddr:
		if validPort(a.Port) {
			return endpoint(a.IP, a.Port), true
		}
	case *net.TCPAddr:
		if validPort(a.Port) {
			return endpoint(a.IP, a.Port), false
		}
	default:
		dst, _ := netip.ParseAddrPort(addr.String())
		return netip.AddrPortFrom(dst.Addr().Unmap(), dst.Port()), true
	}
	return netip.AddrPort{}, true
}

func (w *World) deliver(to *natRouter, src, dst netip.AddrPort, udp bool, data []byte) {
	if w.closed.Load() {
		return
	}
	if !to.acceptAt(src, dst, time.Now()) {
		w.droppedNAT.Add(1)
		return
	}
	packet := virtualPacket{data: data}
	if udp {
		packet.from = net.UDPAddrFromAddrPort(src)
	} else {
		packet.from = net.TCPAddrFromAddrPort(src)
	}
	if to.conn.enqueue(packet) {
		w.delivered.Add(1)
	} else {
		w.droppedReceiver.Add(1)
	}
}

func (w *World) recordDrop(reason string) {
	switch reason {
	case "down", "outage":
		w.droppedLinkDown.Add(1)
	case "loss", "payload":
		w.droppedLoss.Add(1)
	case "burst":
		w.droppedBurst.Add(1)
	case "congestion":
		w.droppedCongest.Add(1)
	case "udp_blocked":
		w.droppedUDPBlock.Add(1)
	}
}
