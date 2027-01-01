package netsim

import (
	"errors"
	"fmt"
	"math/rand"
	"net"
	"slices"
	"time"

	"losute/pkg/route"
)

func pathIdx(name string) int {
	switch name {
	case "udp6":
		return 0
	case "udp4":
		return 1
	case "tcp6":
		return 2
	default:
		return 3
	}
}

var Scenarios = []string{"clean", "mixed", "burst", "congested", "volatile", "switch", "blocked", "symmetric", "offline", "partition", "shared", "handover", "blackhole", "roaming", "feedback", "chaos", "rebind", "chain"}
var NATs = []NATType{NATOpen, NATFullCone, NATRestrictedCone, NATPortRestrictedCone, NATSymmetricSeq, NATSymmetricRandom, NATRainbow}

type Config struct {
	Scenario              string
	NAT                   [4]NATType
	IPv6                  [4]bool
	Multi, FEC, Relay     bool
	Helpers               [4]bool
	Loss, Jitter          int // additional random loss (%) and jitter (ms)
	Seed                  int64
	UplinkKbps, RelayKbps int // per node, zero means no user cap
	Bandwidth, Load       int // per-path kbps, offered datagrams/s
}

func DefaultConfig() Config {
	return Config{
		Scenario: "mixed", NAT: [4]NATType{NATFullCone, NATRestrictedCone, NATPortRestrictedCone, NATSymmetricRandom},
		IPv6: [4]bool{true, true, true, true}, Helpers: [4]bool{true, true, true, true},
		Multi: true, FEC: true, Relay: true, Seed: 42, Load: 24,
	}
}

type Point struct {
	Timely, WireBytes         int
	P95, P99, Goodput         float64
	Dropped                   int
	Sent, Received, Recovered int
}

// TimelyDelay is an observation threshold. It does not affect packet delivery.
const TimelyDelay = 80 * time.Millisecond
const PayloadBytes = 320

type Edge struct {
	Via                                 string
	Relayed                             int
	lastSource                          [4]int
	checkReply                          [4]time.Time
	linkSeq                             uint64
	relayHops                           int
	delays                              [2][]float64
	Timely                              int
	WireBytes                           int64
	ID                                  string
	A, B                                int
	Samples                             []route.Sample
	Plan                                route.Plan
	History                             []Point
	Sent, Received, Recovered, Switches int
	picker                              route.Selector
	pacer                               route.Pacer
	controls                            [4]route.Controller
	rx                                  [4]route.Receiver
	tx                                  [4]uint64
	pending                             []arrival
	rawPlan                             route.Plan // before sender-specific uplink control
	latency                             [251]int
	probes                              [4]route.Sample
	hol                                 [4]time.Time
	decoder                             route.Decoder
	paths                               [4]*linkState
	reachable                           [4]bool
	last                                string
}

type Lab struct {
	batch             route.Batch
	dynamic           *bindingCycle
	Nodes             [4]NodeStats
	Stress            StressStats
	uplinks           [4]sharedUplink
	guards            [4]route.UplinkGuard
	probeRNG          *rand.Rand
	previousRelayKbps int
	pairs             [4][4]*Edge
	forward           []forward
	buckets           [4]route.RelayBudget
	Config            Config
	Edges             []*Edge
	Seconds           int
	Paused            bool
}

func NewLab(c Config) (*Lab, error) {
	if !slices.Contains(Scenarios, c.Scenario) {
		return nil, errors.New("未知场景")
	}
	if c.Load == 0 {
		c.Load = 24
	}
	if c.Bandwidth < 0 || c.UplinkKbps < 0 || c.RelayKbps < 0 || c.Load < 1 || c.Loss < 0 || c.Loss > 100 || c.Jitter < 0 || c.Jitter > 500 {
		return nil, errors.New("网络参数超出范围")
	}
	l := &Lab{Config: c, probeRNG: rand.New(rand.NewSource(c.Seed))}
	var routers [4]*natRouter
	var reflexive [4]*net.UDPAddr
	for i, n := range c.NAT {
		if !slices.Contains(NATs, n) {
			return nil, errors.New("未知 NAT 类型")
		}
		cfg := NATConfig{Type: n, LocalPort: 4000 + i, LocalIP: fmt.Sprintf("10.0.0.%d", i+1), PublicIP: fmt.Sprintf("192.0.2.%d", i*8+1), IPv6Firewall: true}
		if c.IPv6[i] {
			cfg.IPv6Addr = fmt.Sprintf("2001:db8::%d", i+1)
		}
		r := newNATRouter(cfg, c.Seed+int64(i))
		routers[i] = r
		reflexive[i] = bindIPv4(r)
		if reflexive[i] == nil {
			return nil, errors.New("STUN 映射失败")
		}
	}
	if c.Scenario == "rebind" {
		l.dynamic = &bindingCycle{routers: routers, mapped: reflexive}
	}
	for a := 0; a < 4; a++ {
		for b := a + 1; b < 4; b++ {
			x, y := routers[a], routers[b]
			e := &Edge{A: a, B: b, ID: fmt.Sprintf("%c%c", 'A'+a, 'A'+b)}
			l.pairs[a][b], l.pairs[b][a] = e, e
			v4 := checkUDP(x, y, reflexive[a], reflexive[b])
			fromX, okX := x.translateOutboundIPv6(y.pubIPv6, y.cfg.LocalPort, true)
			fromY, okY := y.translateOutboundIPv6(x.pubIPv6, x.cfg.LocalPort, true)
			v6 := okX && okY && x.filterInboundIPv6(fromY.(*net.UDPAddr), x.cfg.LocalPort) && y.filterInboundIPv6(fromX.(*net.UDPAddr), y.cfg.LocalPort)
			// TCP model requires a reachable passive endpoint, never reuses a UDP mapping.
			e.reachable = [4]bool{v6, v4, v6, c.NAT[a] == NATOpen || c.NAT[b] == NATOpen}
			for j, name := range [4]string{"udp6", "udp4", "tcp6", "tcp4"} {
				e.paths[j] = newLinkState(LinkProfile{}, c.Seed+int64(len(l.Edges)*4+j))
				e.paths[j].startTime = time.Unix(0, 0)
				e.probes[j] = route.Sample{Name: name}
				e.Samples = append(e.Samples, e.probes[j])
			}
			l.Edges = append(l.Edges, e)
		}
	}
	return l, nil
}
