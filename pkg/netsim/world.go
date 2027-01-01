package netsim

import (
	"bytes"
	"net"
	"net/netip"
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
	routersByIP map[netip.Addr]*natRouter
	links       map[[2]string]*linkState // directed pair of access links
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
		routersByIP: make(map[netip.Addr]*natRouter),
		links:       make(map[[2]string]*linkState),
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
	if r.pubIP != nil {
		w.routersByIP[endpoint(r.pubIP, 0).Addr()] = r
	}
	for _, poolIP := range r.pubPool {
		w.routersByIP[endpoint(poolIP, 0).Addr()] = r
	}
	if r.pubIPv6 != nil {
		w.routersByIP[endpoint(r.pubIPv6, 0).Addr()] = r
	}
	return vc
}

// SetLink configures a directed link profile (srcPublicIP -> dstPublicIP).
func (w *World) SetLink(srcPublicIP, dstPublicIP string, profile LinkProfile) {
	key := [2]string{srcPublicIP, dstPublicIP}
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
	ip, _ := netip.ParseAddr(publicIP)
	w.mu.RLock()
	r := w.routersByIP[ip.Unmap()]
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
	ip, _ := netip.ParseAddr(publicIP)
	w.mu.RLock()
	r := w.routersByIP[ip.Unmap()]
	w.mu.RUnlock()
	if r != nil {
		r.ForceRebind()
		if r.conn.tcp != nil {
			r.conn.tcp.ForceRebind()
		}
	}
}

func (w *World) getLink(srcIP, dstIP string) *linkState {
	key := [2]string{srcIP, dstIP}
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
