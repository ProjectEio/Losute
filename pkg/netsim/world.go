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

func (w *World) sendFromRouter(srcRouter *natRouter, payload []byte, dstAddr net.Addr) {
	if w.closed.Load() {
		return
	}
	w.sent.Add(1)

	var dstIP net.IP
	var dstPort int
	var isUDP bool
	switch a := dstAddr.(type) {
	case *net.UDPAddr:
		dstIP, dstPort, isUDP = a.IP, a.Port, true
	case *net.TCPAddr:
		dstIP, dstPort, isUDP = a.IP, a.Port, false
	default:
		u, err := net.ResolveUDPAddr("udp", dstAddr.String())
		if err != nil {
			w.droppedLinkDown.Add(1)
			return
		}
		dstIP, dstPort, isUDP = u.IP, u.Port, true
	}

	if !isUDP {
		srcRouter = srcRouter.conn.tcp
		if srcRouter == nil {
			w.droppedLinkDown.Add(1)
			return
		}
	}
	isIPv6 := dstIP.To4() == nil
	var pubSrcAddr net.Addr
	if isIPv6 {
		var ok bool
		pubSrcAddr, ok = srcRouter.translateOutboundIPv6(dstIP, dstPort, isUDP)
		if !ok {
			w.droppedLinkDown.Add(1)
			return
		}
	} else {
		udpDst := &net.UDPAddr{IP: dstIP, Port: dstPort}
		pubUDP, ok := srcRouter.translateOutbound(udpDst)
		if !ok {
			w.droppedLinkDown.Add(1)
			return
		}
		if isUDP {
			pubSrcAddr = pubUDP
		} else {
			pubSrcAddr = &net.TCPAddr{IP: pubUDP.IP, Port: pubUDP.Port}
		}
	}

	dstKey := dstIP.String()
	w.mu.RLock()
	dstRouter := w.routersByIP[dstKey]
	w.mu.RUnlock()
	if !isUDP && dstRouter != nil {
		dstRouter = dstRouter.conn.tcp
	}
	if dstRouter == nil {
		w.droppedLinkDown.Add(1)
		return
	}

	// Look up link profile using canonical IPv4 PublicIP of both routers (so IPv4/IPv6 share the same modeled access link).
	ls := w.getLink(srcRouter.cfg.PublicIP, dstRouter.cfg.PublicIP)
	outcome := ls.evaluate(len(payload), isUDP)
	if outcome.dropped {
		switch outcome.dropReason {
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
		return
	}

	// ReadFrom copies into the caller's buffer. Duplicate events can
	// safely share one immutable copy of the original write.
	data := bytes.Clone(payload)
	deliver := func(delay time.Duration) {
		time.AfterFunc(delay, func() {
			if w.closed.Load() {
				return
			}
			// Both transport-specific tables use IP:port endpoint keys.
			src, udp := pubSrcAddr.(*net.UDPAddr)
			if !udp {
				tcp := pubSrcAddr.(*net.TCPAddr)
				src = &net.UDPAddr{IP: tcp.IP, Port: tcp.Port}
			}
			var allowed bool
			if isIPv6 {
				allowed = dstRouter.filterInboundIPv6(src, dstPort)
			} else {
				allowed = dstRouter.filterInboundIP(src, dstIP, dstPort)
			}
			if !allowed {
				w.droppedNAT.Add(1)
				return
			}
			if dstRouter.conn.enqueue(virtualPacket{data: data, from: pubSrcAddr}) {
				w.delivered.Add(1)
			} else {
				w.droppedReceiver.Add(1)
			}
		})
	}

	deliver(outcome.delay)
	if outcome.duplicate {
		deliver(outcome.delay + outcome.dupExtraDelay)
	}
}
