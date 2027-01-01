package netsim

import (
	"math/rand"
	"net"
	"net/netip"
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
	PublicIPPool []string // for NATRainbow: carrier CGNAT exit IP pool (auto-generated /29 if empty)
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

func newNATRouter(cfg NATConfig, seed int64) *natRouter {
	if cfg.MappingTTL <= 0 {
		cfg.MappingTTL = 60 * time.Second
	}
	if cfg.PortBase <= 0 || cfg.PortBase > 65535 {
		cfg.PortBase = 30000
	}
	if cfg.PortDelta == 0 && cfg.Type == NATSymmetricSeq {
		cfg.PortDelta = 1
	}
	pub4 := net.ParseIP(cfg.PublicIP).To4()
	var pool []net.IP
	if cfg.Type == NATRainbow {
		if len(cfg.PublicIPPool) > 0 {
			for _, s := range cfg.PublicIPPool {
				if ip := net.ParseIP(s).To4(); ip != nil {
					pool = append(pool, ip)
				}
			}
		} else if pub4 != nil {
			// Auto-create a 4-IP CGNAT exit pool around PublicIP (e.g., .20, .21, .22, .23)
			for i := 0; i < 4; i++ {
				ip := make(net.IP, 4)
				copy(ip, pub4)
				ip[3] = byte((int(pub4[3]) + i) % 250)
				if ip[3] == 0 {
					ip[3] = 1
				}
				pool = append(pool, ip)
			}
		}
	}
	var ip6 net.IP
	if cfg.IPv6Addr != "" {
		ip6 = net.ParseIP(cfg.IPv6Addr)
	}
	return &natRouter{
		cfg:         cfg,
		pubIP:       pub4,
		pubPool:     pool,
		pubIPv6:     ip6,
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
