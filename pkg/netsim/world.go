package netsim

import (
	"bytes"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// WorldStats records ground-truth network events across the simulated Internet.
type WorldStats struct {
	DroppedByReceiver int64 `json:"dropped_by_receiver"`
	Sent              int64 `json:"sent"`
	Delivered         int64 `json:"delivered"`
	DroppedByNAT      int64 `json:"dropped_by_nat"`
	DroppedByLoss     int64 `json:"dropped_by_loss"`
	DroppedByBurst    int64 `json:"dropped_by_burst"`
	DroppedByCongest  int64 `json:"dropped_by_congest"`
	DroppedByUDPBlock int64 `json:"dropped_by_udp_block"`
	DroppedByLinkDown int64 `json:"dropped_by_link_down"`
}

// World is a simulated Internet routing packets between NAT gateways and STUN servers.
// Supports Dual-Stack (IPv4 + IPv6) and Dual-Transport (UDP + TCP).
// It has ZERO relay servers; STUN servers only reflect addresses.
type World struct {
	mu          sync.RWMutex
	routersByIP map[string]*natRouter
	links       map[string]*linkState // "srcIP->dstIP"
	defaultLink LinkProfile
	seedCounter int64
	closed      atomic.Bool

	droppedReceiver atomic.Int64
	sent            atomic.Int64
	delivered       atomic.Int64
	droppedNAT      atomic.Int64
	droppedLoss     atomic.Int64
	droppedBurst    atomic.Int64
	droppedCongest  atomic.Int64
	droppedUDPBlock atomic.Int64
	droppedLinkDown atomic.Int64
}

func NewWorld(defaultProfile LinkProfile) *World {
	if defaultProfile.BaseDelay <= 0 {
		defaultProfile.BaseDelay = 12 * time.Millisecond
	}
	return &World{
		routersByIP: make(map[string]*natRouter),
		links:       make(map[string]*linkState),
		defaultLink: defaultProfile,
		seedCounter: 1001,
	}
}

func (w *World) Close() {
	w.closed.Store(true)
	w.mu.RLock()
	defer w.mu.RUnlock()
	for _, r := range w.routersByIP {
		if r.conn != nil {
			_ = r.conn.Close()
		}
	}
}

func (w *World) Stats() WorldStats {
	return WorldStats{
		DroppedByReceiver: w.droppedReceiver.Load(),
		Sent:              w.sent.Load(),
		Delivered:         w.delivered.Load(),
		DroppedByNAT:      w.droppedNAT.Load(),
		DroppedByLoss:     w.droppedLoss.Load(),
		DroppedByBurst:    w.droppedBurst.Load(),
		DroppedByCongest:  w.droppedCongest.Load(),
		DroppedByUDPBlock: w.droppedUDPBlock.Load(),
		DroppedByLinkDown: w.droppedLinkDown.Load(),
	}
}

// AddNode creates a simulated host behind the configured NAT and returns its net.PacketConn.
func (w *World) AddNode(cfg NATConfig) *VirtualConn {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.seedCounter++
	r := newNATRouter(cfg, w.seedCounter)
	local := &net.UDPAddr{IP: net.ParseIP(cfg.LocalIP), Port: cfg.LocalPort}
	vc := newVirtualConn(w, r, local)
	r.conn = vc
	// A UDP mapping or firewall opening never authorizes TCP or vice versa.
	if cfg.EnableTCP {
		vc.tcp = newNATRouter(cfg, w.seedCounter+1000000)
		vc.tcp.conn = vc
	}
	if w.closed.Load() {
		_ = vc.Close()
		return vc
	}
	w.routersByIP[cfg.PublicIP] = r
	for _, poolIP := range r.pubPool {
		w.routersByIP[poolIP.String()] = r
	}
	if cfg.IPv6Addr != "" {
		w.routersByIP[net.ParseIP(cfg.IPv6Addr).String()] = r
	}
	return vc
}

// SetLink configures a directed link profile (srcPublicIP -> dstPublicIP).
func (w *World) SetLink(srcPublicIP, dstPublicIP string, profile LinkProfile) {
	key := srcPublicIP + "->" + dstPublicIP
	w.mu.Lock()
	defer w.mu.Unlock()
	if ls, ok := w.links[key]; ok {
		ls.setProfile(profile)
		return
	}
	w.seedCounter++
	w.links[key] = newLinkState(profile, w.seedCounter)
}

// SetBidirectionalLink configures both directions A->B and B->A with the same profile.
func (w *World) SetBidirectionalLink(ipA, ipB string, profile LinkProfile) {
	w.SetLink(ipA, ipB, profile)
	w.SetLink(ipB, ipA, profile)
}

// SetNodeDown simulates a peer losing Internet access completely (or coming back online).
func (w *World) SetNodeDown(publicIP string, down bool) {
	w.mu.RLock()
	r := w.routersByIP[publicIP]
	w.mu.RUnlock()
	if r != nil {
		r.setDown(down)
		if r.conn.tcp != nil {
			r.conn.tcp.setDown(down)
		}
	}
}

// ForceNATRebind simulates a peer's NAT changing ports / clearing mappings mid-session.
func (w *World) ForceNATRebind(publicIP string) {
	w.mu.RLock()
	r := w.routersByIP[publicIP]
	w.mu.RUnlock()
	if r != nil {
		r.ForceRebind()
		if r.conn.tcp != nil {
			r.conn.tcp.ForceRebind()
		}
	}
}

func (w *World) getLink(srcIP, dstIP string) *linkState {
	key := srcIP + "->" + dstIP
	w.mu.RLock()
	ls, ok := w.links[key]
	w.mu.RUnlock()
	if ok {
		return ls
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if ls, ok = w.links[key]; ok {
		return ls
	}
	w.seedCounter++
	ls = newLinkState(w.defaultLink, w.seedCounter)
	w.links[key] = ls
	return ls
}

func (w *World) sendFromRouter(src *natRouter, payload []byte, addr net.Addr) {
	if w.closed.Load() {
		return
	}
	w.sent.Add(1)

	dst, udp := destination(addr)
	if !udp {
		src = src.conn.tcp
	}
	if dst == nil || src == nil {
		w.droppedLinkDown.Add(1)
		return
	}
	from := src.outbound(dst, udp)
	if from == nil {
		w.droppedLinkDown.Add(1)
		return
	}
	w.mu.RLock()
	to := w.routersByIP[dst.IP.String()]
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

	// ReadFrom copies into the caller's buffer, so duplicate events can
	// share an immutable packet. Inbound NAT policy runs at delivery time.
	packet := virtualPacket{data: bytes.Clone(payload), from: from}
	deliver := func() { w.deliver(to, dst, packet) }
	time.AfterFunc(outcome.delay, deliver)
	if outcome.duplicate {
		time.AfterFunc(outcome.delay+outcome.dupExtraDelay, deliver)
	}
}

// Both NAT tables use UDPAddr as an IP/port key, including simulated TCP.
// Copy the endpoint so the caller may reuse its address after WriteTo.
func destination(addr net.Addr) (*net.UDPAddr, bool) {
	switch a := addr.(type) {
	case *net.UDPAddr:
		return &net.UDPAddr{IP: bytes.Clone(a.IP), Port: a.Port}, true
	case *net.TCPAddr:
		return &net.UDPAddr{IP: bytes.Clone(a.IP), Port: a.Port}, false
	default:
		endpoint, _ := net.ResolveUDPAddr("udp", addr.String())
		return endpoint, true
	}
}

func (r *natRouter) outbound(dst *net.UDPAddr, udp bool) net.Addr {
	if dst.IP.To4() == nil {
		src, _ := r.translateOutboundIPv6(dst.IP, dst.Port, udp)
		return src
	}
	src, ok := r.translateOutbound(dst)
	if !ok {
		return nil
	}
	if !udp {
		return &net.TCPAddr{IP: src.IP, Port: src.Port}
	}
	return src
}

func (w *World) deliver(to *natRouter, dst *net.UDPAddr, packet virtualPacket) {
	if w.closed.Load() {
		return
	}
	src, udp := packet.from.(*net.UDPAddr)
	if !udp {
		tcp := packet.from.(*net.TCPAddr)
		src = &net.UDPAddr{IP: tcp.IP, Port: tcp.Port}
	}
	var allowed bool
	if dst.IP.To4() == nil {
		allowed = to.filterInboundIPv6(src, dst.Port)
	} else {
		allowed = to.filterInboundIP(src, dst.IP, dst.Port)
	}
	switch {
	case !allowed:
		w.droppedNAT.Add(1)
	case to.conn.enqueue(packet):
		w.delivered.Add(1)
	default:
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
