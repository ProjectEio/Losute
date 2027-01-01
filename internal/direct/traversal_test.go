package direct

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"losute/pkg/stun"
)

func TestPairChecksWaitForNomination(t *testing.T) {
	failed := ice.CandidatePairStats{State: ice.CandidatePairStateFailed}
	if allPairsFailed(nil) || !allPairsFailed([]ice.CandidatePairStats{failed}) {
		t.Fatal("an empty checklist must not count as a failure")
	}
	for _, state := range []ice.CandidatePairState{ice.CandidatePairStateWaiting, ice.CandidatePairStateInProgress, ice.CandidatePairStateSucceeded} {
		if allPairsFailed([]ice.CandidatePairStats{failed, {State: state}}) {
			t.Fatalf("stopped before nomination with a %v pair", state)
		}
	}
}

// These tests run the production agents and room protocol on an isolated
// IP network. Only the invitation service uses real loopback.
const virtualSTUN = "192.0.2.100"

func virtualRoom(t *testing.T, filter vnet.ChunkFilter, nats ...vnet.NATType) []Options {
	return virtualTopology(t, filter, false, nats...)
}

func virtualTopology(t *testing.T, filter vnet.ChunkFilter, nested bool, nats ...vnet.NATType) []Options {
	t.Helper()
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	logger := logging.NewDefaultLoggerFactory()
	wan, err := vnet.NewRouter(&vnet.RouterConfig{CIDR: "0.0.0.0/0", LoggerFactory: logger})
	check(err)
	wan.AddChunkFilter(func(c vnet.Chunk) bool {
		return !c.DestinationAddr().(*net.UDPAddr).IP.IsPrivate() && (filter == nil || filter(c))
	})
	server, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{virtualSTUN}})
	check(err)
	check(wan.AddNet(server))
	var opts []Options
	for i := range nats {
		public := fmt.Sprintf("198.51.100.%d", i+1)
		parent := wan
		if nested {
			outer, err := vnet.NewRouter(&vnet.RouterConfig{
				StaticIPs: []string{public}, CIDR: fmt.Sprintf("172.18.%d.0/24", i+1),
				NATType: &vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}, LoggerFactory: logger,
			})
			check(err)
			check(wan.AddRouter(outer))
			parent = outer
			public = fmt.Sprintf("172.18.%d.2", i+1)
		}
		if nats[i].Mode == vnet.NATModeNAT1To1 {
			public += fmt.Sprintf("/10.%d.0.2", i+1)
		}
		lan, err := vnet.NewRouter(&vnet.RouterConfig{
			StaticIPs: []string{public},
			CIDR:      fmt.Sprintf("10.%d.0.0/24", i+1), NATType: &nats[i], LoggerFactory: logger,
		})
		check(err)
		node, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{fmt.Sprintf("10.%d.0.2", i+1)}})
		check(err)
		check(lan.AddNet(node))
		check(parent.AddRouter(lan))
		opts = append(opts, Options{Name: fmt.Sprint(i + 1), iceNet: node,
			STUN: []string{"stun:" + virtualSTUN + ":3478"}, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}})
	}
	check(wan.Start())
	t.Cleanup(func() { _ = wan.Stop() })
	sock, err := server.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(virtualSTUN), Port: 3478})
	check(err)
	t.Cleanup(func() { _ = sock.Close() })
	go stun.ServeSTUN(sock, nil)
	return opts
}

func connectUDP(t *testing.T, opts []Options) (testNode, testNode, time.Duration) {
	t.Helper()
	a := startWithOptions(t, "", opts[0])
	start := time.Now()
	b := startWithOptions(t, a.Status().Code, opts[1])
	waitFor(t, func() bool {
		return a.remote(b).Plan.Primary == "udp4" && b.remote(a).Plan.Primary == "udp4"
	})
	elapsed := time.Since(start)
	t.Logf("join to bidirectional UDP: %v", elapsed)
	checkDatagram(t, a, b, []byte("A to B"))
	checkDatagram(t, b, a, []byte("B to A"))
	return a, b, elapsed
}

func TestICETraversal(t *testing.T) {
	port := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	symmetric := vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}
	for _, tc := range []struct {
		name string
		a, b vnet.NATType
	}{
		{"cone", vnet.NATType{}, vnet.NATType{}},
		{"restricted", vnet.NATType{FilteringBehavior: vnet.EndpointAddrDependent}, port},
		{"port-restricted", port, port},
		{"symmetric-cone", symmetric, vnet.NATType{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			connectUDP(t, virtualRoom(t, nil, tc.a, tc.b))
		})
	}
}

func TestICEOneSidedSTUN(t *testing.T) {
	opts := virtualRoom(t, nil, vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}, vnet.NATType{})
	opts[0].STUN = nil
	a, b, _ := connectUDP(t, opts)
	if b.remote(a).ICE[0].RemoteType != "prflx" {
		t.Fatal("missing peer-reflexive candidate", b.remote(a).ICE)
	}
}

func TestNestedPortRestrictedNAT(t *testing.T) {
	port := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	connectUDP(t, virtualTopology(t, nil, true, port, port))
}

func TestFailedChecklistRecovery(t *testing.T) {
	var restored atomic.Bool
	opts := virtualRoom(t, func(c vnet.Chunk) bool {
		return restored.Load() || c.SourceAddr().(*net.UDPAddr).Port == 3478 || c.DestinationAddr().(*net.UDPAddr).Port == 3478
	}, vnet.NATType{}, vnet.NATType{})
	a := startWithOptions(t, "", opts[0])
	b := startWithOptions(t, a.Status().Code, opts[1])
	waitFor(t, func() bool {
		for _, p := range []PeerView{a.remote(b), b.remote(a)} {
			if len(p.ICE) == 1 && p.ICE[0].State == "exhausted" {
				return true
			}
		}
		return false
	})
	if a.remote(b).Plan.Primary != "" || b.remote(a).Plan.Primary != "" {
		t.Fatal("false direct path")
	}
	restored.Store(true)
	waitFor(t, func() bool { return a.remote(b).Plan.Primary != "" && b.remote(a).Plan.Primary != "" })
	if a.remote(b).ICE[0].Generation < 2 || a.remote(b).ICE[0].Generation != b.remote(a).ICE[0].Generation {
		t.Fatal("no synchronized restart")
	}
	checkDatagram(t, a, b, []byte("recovered"))
}

func TestPortPreservingUDPMapping(t *testing.T) {
	var allowSTUN atomic.Bool
	allowSTUN.Store(true)
	opts := virtualRoom(t, func(c vnet.Chunk) bool {
		return allowSTUN.Load() || (c.SourceAddr().(*net.UDPAddr).Port != 3478 && c.DestinationAddr().(*net.UDPAddr).Port != 3478)
	}, vnet.NATType{Mode: vnet.NATModeNAT1To1}, vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent})
	a := startWithOptions(t, "", opts[0])
	// Wait for automatic STUN observation to observe the port-preserving mapping
	// without any manual NAT1To1 setting.
	waitFor(t, func() bool {
		local, pub := a.plan.Load().UDP.Current(time.Now())
		return local == netip.MustParseAddr("10.1.0.2") && pub == netip.MustParseAddr("198.51.100.1")
	})
	// Block STUN completely before peer B joins so the connection must rely
	// solely on the automatically discovered 1:1 NAT mapping.
	allowSTUN.Store(false)
	opts[1].STUN = nil
	b := startWithOptions(t, a.Status().Code, opts[1])
	waitFor(t, func() bool {
		return a.remote(b).Plan.Primary == "udp4" && b.remote(a).Plan.Primary == "udp4"
	})
	if a.remote(b).ICE[0].Local != 2 || b.remote(a).ICE[0].Remote != 2 {
		t.Fatal("missing auto-discovered 1:1 NAT candidate", a.remote(b).ICE, b.remote(a).ICE)
	}
	checkDatagram(t, a, b, []byte("auto 1:1"))
	checkDatagram(t, b, a, []byte("auto 1:1 reply"))
}

func TestICELoopback(t *testing.T) {
	opts := []Options{{Name: "A", LoopbackOnly: true}, {Name: "B", LoopbackOnly: true}}
	connectUDP(t, opts)
}

func TestICESilentSTUN(t *testing.T) {
	var dropped atomic.Int32
	opts := virtualRoom(t, func(c vnet.Chunk) bool {
		if c.DestinationAddr().(*net.UDPAddr).Port == 3479 {
			dropped.Add(1)
			return false
		}
		return true
	}, vnet.NATType{}, vnet.NATType{})
	for i := range opts {
		opts[i].STUN = append(opts[i].STUN, "stun:"+virtualSTUN+":3479")
	}
	a, b, elapsed := connectUDP(t, opts)
	if elapsed > 2100*time.Millisecond || !a.remote(b).ICE[0].Complete {
		t.Fatal("the silent server held up early nomination", elapsed)
	}
	if dropped.Load() < 2 {
		t.Fatal("silent STUN endpoint was not queried by both peers")
	}
}

func TestDelayedMappedCandidate(t *testing.T) {
	// Neither private address works. Hold both STUN replies until the
	// agents are already checking the first host-only snapshot.
	var hold atomic.Bool
	hold.Store(true)
	port := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	opts := virtualRoom(t, func(c vnet.Chunk) bool {
		return !hold.Load() || c.SourceAddr().(*net.UDPAddr).Port != 3478
	}, port, port)
	a := startWithOptions(t, "", opts[0])
	b := startWithOptions(t, a.Status().Code, opts[1])
	waitFor(t, func() bool {
		for _, p := range []PeerView{a.remote(b), b.remote(a)} {
			if len(p.ICE) != 1 || p.ICE[0].State != "checking" || p.ICE[0].Complete || p.ICE[0].Remote != 1 {
				return false
			}
		}
		return true
	})
	hold.Store(false)
	waitFor(t, func() bool { return a.remote(b).Plan.Primary != "" && b.remote(a).Plan.Primary != "" })
	for _, p := range []PeerView{a.remote(b), b.remote(a)} {
		if p.ICE[0].Generation != 1 || p.ICE[0].Remote != 2 {
			t.Fatal("missing incremental mapping", p.ICE)
		}
	}
	checkDatagram(t, a, b, []byte("late"))
}

func TestTrickleOrdering(t *testing.T) {
	base := offer{Generation: 3, User: "user", Password: strings.Repeat("a", 22), Candidates: []string{"a"}}
	next := base
	next.Candidates = []string{"a", "b", "c"}
	finished := next
	finished.Complete = true
	wrong := next
	wrong.User = "user2"
	reordered := next
	reordered.Candidates = []string{"b", "a"}
	restart := base
	restart.Generation++
	restart.User = "newuser"
	restart.Password = strings.Repeat("b", 22)
	if !next.advances(base) || !finished.advances(next) || !restart.advances(finished) ||
		base.advances(base) || base.advances(next) || wrong.advances(base) || reordered.advances(base) ||
		next.advances(finished) || finished.advances(restart) {
		t.Fatal("non-monotone candidate list or generation")
	}
	l := path{local: base}
	if !l.publishable() {
		t.Fatal("candidate was held until gathering ended")
	}
	l.local = offer{User: "user", Complete: true}
	if !l.publishable() {
		t.Fatal("empty final snapshot lost")
	}

	s := Session{}
	for _, network := range []ice.NetworkType{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4} {
		c, err := mappedCandidate(network, netip.MustParseAddrPort("203.0.113.3:40123"))
		if err != nil {
			t.Fatal(err)
		}
		var f remoteFeed
		count := 0
		add := func(c ice.Candidate) error { count++; return nil }
		o := offer{Candidates: []string{"bad", c.Marshal()}}
		f.apply(&s, network, o, add)
		o.Candidates = append(o.Candidates, c.Marshal())
		f.apply(&s, network, o, add)
		f.apply(&s, network, o, add)
		if count != 1 || f.read != 3 {
			t.Fatalf("%s, accepted %d candidates", network, count)
		}
	}
}

func TestStaleGatherAndUnsupportedTransport(t *testing.T) {
	a := startNode(t, "", "a", true, ice.NetworkTypeUDP4)
	b := startNode(t, a.Status().Code, "b", true, ice.NetworkTypeTCP4)
	waitFor(t, func() bool { return len(a.remote(b).ICE) == 1 })
	if a.remote(b).ICE[0].State != "unsupported" || b.remote(a).ICE[0].Generation != 0 {
		t.Fatal("unnecessary agent started")
	}
	l := &path{local: offer{User: "new"}}
	p := &peer{ctx: t.Context()}
	a.gather(p, l, "old", "stale")
	a.gather(p, l, "new", "candidate")
	a.gather(p, l, "new", "")
	a.gather(p, l, "new", "late")
	if len(l.local.Candidates) != 1 || l.local.Candidates[0] != "candidate" || !l.local.Complete {
		t.Fatal("late callback changed the snapshot")
	}
}
