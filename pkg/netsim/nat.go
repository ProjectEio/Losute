package netsim

import (
	"math/rand"
	"net"
	"net/netip"
	"slices"
	"sync"
	"time"
)

// NATType models real-world IPv4 NAT behaviors.
type NATType string

const (
	NATOpen               NATType = "Open(Public)"
	NATFullCone           NATType = "FullCone(NAT1)"
	NATRestrictedCone     NATType = "RestrictedCone(NAT2)"
	NATPortRestrictedCone NATType = "PortRestricted(NAT3)"
	NATSymmetricSeq       NATType = "Symmetric-Seq(NAT4+Delta)"
	NATSymmetricRandom    NATType = "Symmetric-Random(NAT4-Rand)"
	NATRainbow            NATType = "Rainbow-NAT(Multi-IP CGNAT)"
)

// NATConfig configures a simulated peer's NAT gateway (IPv4 NAT + optional IPv6 & ICE-TCP).
type NATConfig struct {
	Type         NATType
	PublicIP     string
	PublicIPPool []string // for NATRainbow: carrier CGNAT exit IP pool (four generated exits if empty)
	LocalIP      string
	LocalPort    int
	IPv6Addr     string        // optional global IPv6 address (no NAT44, optional stateful firewall)
	IPv6Firewall bool          // if true, IPv6 requires outbound packet (stateful punch) before inbound
	EnableTCP    bool          // if true, supports ICE-TCP candidate (RFC 6544)
	PortBase     int           // starting public port for NAT allocation
	PortDelta    int           // step for NATSymmetricSeq (e.g. +1, +2)
	MappingTTL   time.Duration // idle mapping timeout (0 = 60s default)
}

type natMapping struct {
	public, remote netip.AddrPort
	lastActive     time.Time
}

// natRouter simulates a stateful NAT device sitting between a peer and the virtual Internet.
type natRouter struct {
	mu          sync.Mutex
	cfg         NATConfig
	pubIP       net.IP
	pubPool     []net.IP // for NATRainbow multi-IP egress pool
	poolCursor  int
	pubIPv6     net.IP
	ipv6Allowed map[netip.AddrPort]bool
	nextPort    int
	rng         *rand.Rand
	coneMapping *natMapping
	allowed     map[netip.AddrPort]bool // IP-only restrictions use port zero
	symByDst    map[netip.AddrPort]*natMapping
	symByPubEP  map[netip.AddrPort]*natMapping
	conn        *VirtualConn
	down        bool
}

func (cfg NATConfig) withDefaults() NATConfig {
	if cfg.MappingTTL <= 0 {
		cfg.MappingTTL = 60 * time.Second
	}
	if cfg.PortBase <= 0 || cfg.PortBase > 65535 {
		cfg.PortBase = 30000
	}
	if cfg.PortDelta == 0 && cfg.Type == NATSymmetricSeq {
		cfg.PortDelta = 1
	}
	return cfg
}

func (cfg NATConfig) exitPool(public net.IP) []net.IP {
	if cfg.Type != NATRainbow {
		return nil
	}
	if len(cfg.PublicIPPool) != 0 {
		var pool []net.IP
		for _, address := range cfg.PublicIPPool {
			if ip := net.ParseIP(address).To4(); ip != nil {
				pool = append(pool, ip)
			}
		}
		return pool
	}
	if public == nil {
		return nil
	}
	pool := make([]net.IP, 4)
	for i := range pool {
		ip := slices.Clone(public)
		ip[3] = byte(max(1, (int(public[3])+i)%250))
		pool[i] = ip
	}
	return pool
}

func newNATRouter(cfg NATConfig, seed int64) *natRouter {
	cfg = cfg.withDefaults()
	pub4 := net.ParseIP(cfg.PublicIP).To4()
	return &natRouter{
		cfg:         cfg,
		pubIP:       pub4,
		pubPool:     cfg.exitPool(pub4),
		pubIPv6:     net.ParseIP(cfg.IPv6Addr),
		ipv6Allowed: make(map[netip.AddrPort]bool),
		nextPort:    cfg.PortBase,
		rng:         rand.New(rand.NewSource(seed)),
		symByDst:    make(map[netip.AddrPort]*natMapping),
		symByPubEP:  make(map[netip.AddrPort]*natMapping),
	}
}

func (r *natRouter) setDown(down bool) {
	r.mu.Lock()
	r.down = down
	r.mu.Unlock()
}

// ForceRebind simulates a router reboot / CGNAT port & IP churn: clears all mappings and shifts ports/pool.
func (r *natRouter) ForceRebind() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.coneMapping = nil
	clear(r.ipv6Allowed)
	clear(r.allowed)
	clear(r.symByDst)
	clear(r.symByPubEP)
	r.poolCursor++
	r.nextPort += 200 + r.rng.Intn(300)
	if r.nextPort > 60000 {
		r.nextPort = 20000
	}
}
