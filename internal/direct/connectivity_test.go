package direct

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/network/inventory"
	"losute/internal/network/portmap"
	"losute/pkg/route"
	"losute/pkg/stun"
)

func testSession(t *testing.T, o Options) *Session {
	t.Helper()
	s, err := newSession(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func TestNetworkPreflightWithoutPeers(t *testing.T) {
	o := newMultiTestEnv(t, multiFullCone)[0]
	o.NetworkSource = func() (inventory.Inventory, error) {
		t.Error("virtual transport read OS routes")
		return inventory.Inventory{}, nil
	}
	s := startWithOptions(t, "", o)
	waitFor(t, func() bool { return s.Status().Network.UDP4.Replies == 2 })
	got := s.Status()
	if got.Network.UDP4.Pattern != "stable" || got.Network.UDP4.Samples != 2 || len(got.Peers) != 0 {
		t.Fatalf("before first peer: %+v network=%+v", got.Network.UDP4, got.Network)
	}
}

func TestNetworkValidationAndLoopbackDoNotProbe(t *testing.T) {
	o := Options{Name: "isolated", LoopbackOnly: true, STUN: []string{"stun:example.org"}, TCPSTUN: []string{"stun:example.org"},
		NetworkSource: func() (inventory.Inventory, error) {
			t.Fatal("unexpected interface query")
			return inventory.Inventory{}, nil
		}}
	if err := ValidateNetwork(o); err != nil {
		t.Fatal(err)
	}
	s := testSession(t, o)
	for _, v6 := range []bool{false, true} {
		p := s.plan.Load().Family(v6)
		if p.UDPCount() != 0 || p.TCPCount() != 0 {
			t.Fatal("loopback started STUN")
		}
	}
}

func TestNetworkRefreshSerializesCallbacks(t *testing.T) {
	var reads atomic.Int32
	var changed atomic.Bool
	gate, resume := context.WithCancel(t.Context())
	defer resume()
	source := func() (inventory.Inventory, error) {
		if reads.Add(1) == 2 {
			<-gate.Done() // keep the worker busy during a burst of callbacks
		}
		link := inventory.Link{Name: "test", Addresses: []netip.Addr{netip.MustParseAddr("10.0.1.4")}, Default4: !changed.Load()}
		return inventory.Inventory{RoutesKnown: true, Links: []inventory.Link{link}}, nil
	}
	s := testSession(t, Options{Name: "events", NetworkSource: source})
	old := s.plan.Load()
	s.startDiscovery()
	s.NetworkChanged()
	waitFor(t, func() bool { return reads.Load() == 2 })
	for range 100 {
		s.NetworkChanged()
	}
	resume()
	waitFor(t, func() bool { return reads.Load() == 3 })
	if s.plan.Load() != old {
		t.Fatal("unchanged routes reset discovery")
	}
	s.Reconnect()
	waitFor(t, func() bool { return old.Context.Err() == context.Canceled })
	if reads.Load() != 4 {
		t.Fatal("duplicate or stale discovery after manual refresh", reads.Load())
	}
	manual := s.plan.Load()
	changed.Store(true)
	s.NetworkChanged()
	waitFor(t, func() bool { return manual.Context.Err() == context.Canceled && !s.Status().Network.IPv4.DefaultRoute })
	s.Close()
	s.NetworkChanged()
	s.Reconnect()
	if reads.Load() != 5 {
		t.Fatal("late callbacks ran discovery after close")
	}
}

func TestNetworkHandoverIgnoresOldResults(t *testing.T) {
	ip := netip.MustParseAddr
	link := inventory.Link{Name: "wifi-test", Addresses: []netip.Addr{ip("10.99.8.7"), ip("fdc0::9")}, Gateways: []netip.Addr{ip("10.99.8.1")}, Server4: ip("10.99.8.5"), Default4: true}
	source := func() (inventory.Inventory, error) {
		return inventory.Inventory{Links: []inventory.Link{link}, RoutesKnown: true}, nil
	}
	urls := []string{"stun:example.org"}
	s := testSession(t, Options{Name: "handover", NetworkSource: source, STUN: urls, TCPSTUN: urls})
	old := s.plan.Load()
	if old.IPv4.UDPCount() != 1 || old.IPv4.TCPCount() != 1 || old.IPv6.UDPCount() != 0 || old.IPv6.TCPCount() != 0 || !s.networkView.IPv6.Available || s.networkView.IPv6.DefaultRoute || s.networkView.DHCPGateways != 1 {
		t.Fatalf("unexpected initial selection %+v", s.networkView)
	}
	body, err := json.Marshal(s.networkView)
	if err != nil || strings.Contains(string(body), "10.99.") || strings.Contains(string(body), "wifi-test") || strings.Contains(string(body), "fdc0") {
		t.Fatal("network view exposes local link details")
	}

	pending := &path{plan: old, local: offer{Generation: 1}, remote: offer{Generation: 1}, changed: make(notice, 1)}
	active := &path{plan: old, changed: make(notice, 1), out: make(chan route.Packet, 1)}
	stalled := &path{plan: old, changed: make(notice, 1), out: make(chan route.Packet, 1), sample: route.Sample{Stalled: true}}
	p := &peer{ctx: s.ctx, paths: map[string]*path{"tcp4": pending, "udp4": active, "udp6": stalled}}
	s.peers["peer"] = p
	queued := make(chan bool, 1)
	blocked := make(chan struct{}, 1)
	blocked <- struct{}{}
	go func() { _, ok := s.acquireSlot(p, pending, 1, blocked); queued <- ok }()
	link.Default4, link.Default6 = false, true
	link.Name = "cell-test"
	next := s.installNetwork(inventory.Capture(source))
	if old.Context.Err() != context.Canceled || next.Context.Err() != nil || next.IPv4.UDPCount() != 0 || next.IPv6.TCPCount() != 1 || next.IPv6.UDPCount() != 1 || s.plan.Load() != next {
		t.Fatal("route change did not replace discovery pools")
	}
	select {
	case ok := <-queued:
		if ok {
			t.Fatal("stale attempt acquired slot")
		}
	case <-time.After(time.Second):
		t.Fatal("obsolete attempt stayed queued")
	}
	if active.out == nil || len(active.changed) != 0 || len(stalled.changed) != 1 {
		t.Fatal("wrong handover state")
	}
	s.recordObservation(old, false, stun.MappingView{Replies: 8, Changes: 4})
	s.recordObservation(old, true, stun.MappingView{Replies: 8, Changes: 4})
	s.markRetry(pending, 1)
	s.setPunchDiag(pending, 1, PunchView{Local: NATModeView{Mode: "stable"}, Strategy: "direct"})
	if s.networkView.UDP4.Replies != 0 || s.networkView.UDP6.Replies != 0 || pending.ice.State != "" || pending.ice.Punch != (PunchView{}) {
		t.Fatal("late result committed to new network")
	}
	s.recordObservation(next, true, stun.MappingView{Replies: 3, Changes: 1})
	if s.networkView.UDP6.Replies != 3 || s.networkView.UDP6.Changes != 1 {
		t.Fatal("current measurement ignored")
	}
}

func TestNetworkPendingSetupEndsOnSupersedingOffer(t *testing.T) {
	s := testSession(t, Options{Name: "worker", LoopbackOnly: true})
	active := offer{Generation: 1, User: "user", Password: "1234567890123456789012"}
	l := &path{plan: s.plan.Load(), local: active, remote: active, changed: make(notice, 1)}
	p := &peer{ctx: s.ctx, paths: map[string]*path{"tcp4": l}}
	_, ctx, done := s.startSetup(p, l, 1)
	update := func(next offer) {
		s.mu.Lock()
		defer s.mu.Unlock()
		s.consumeOffers(p, map[string]offer{"tcp4": next})
	}
	same := active
	same.Complete = true
	update(same)
	if ctx.Err() != nil {
		t.Fatal("same-generation trickle canceled the handshake")
	}
	next := active
	next.Generation++
	update(next)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("a newer offer did not cancel the handshake")
	}
	done()
	if l.stopSetup != nil || p.ctx.Err() != nil {
		t.Fatal("cancellation escaped the pending worker")
	}
	_, stale, finish := s.startSetup(p, l, 1)
	defer finish()
	if stale.Err() == nil {
		t.Fatal("stale worker could start another dial")
	}
}

func TestNetworkGatewayIgnoresUnrelatedInterface(t *testing.T) {
	// The gateway may appear after ICE has gathered the only available host.
	// Even then, a lease on another interface cannot describe this socket.
	target := portmap.Target{
		IP: netip.MustParseAddr("192.168.1.1"), Local: netip.MustParseAddr("192.168.1.2"),
		Protocol: portmap.ProtocolPCP,
	}
	discover := func(context.Context, []portmap.RouteEntry) (portmap.Target, error) {
		return target, nil
	}
	s := testSession(t, Options{Name: "other-interface", discoverGateway: discover})
	plan := s.plan.Load()
	if !plan.GatewayEnabled || !plan.DiscoverGateway(discover) {
		t.Fatal("gateway result missing")
	}
	host := netip.MustParseAddrPort("10.0.0.2:6000")
	g := localCandidates{
		session: s, plan: plan, peer: &peer{ctx: t.Context()}, path: &path{}, network: ice.NetworkTypeUDP4,
		hosts: map[netip.Addr]netip.AddrPort{host.Addr(): host},
	}
	g.finish(t.Context())
	if g.mapped != nil || !g.path.local.Complete {
		t.Fatal("the unrelated gateway should not start mapping or block gathering")
	}
}

func TestOldGatewayLeaseCannotOverwriteNewGeneration(t *testing.T) {
	l := &path{local: offer{User: "current"}}
	l.ice.Gateway = "current mapping"
	g := localCandidates{session: &Session{}, path: l, user: "previous", network: ice.NetworkTypeUDP4}
	lease := portmap.Lease{External: netip.MustParseAddrPort("192.0.2.1:5432")}
	if g.publishLease(t.Context(), &lease) || l.ice.Gateway != "current mapping" || len(l.local.Candidates) != 0 {
		t.Fatal("late gateway lease changed the current generation")
	}
}

func TestAutoGatewayDiscoveryAndHandover(t *testing.T) {
	ip := netip.MustParseAddr
	var gwIP atomic.Value
	gwIP.Store("192.168.10.1")
	var discovered atomic.Int32
	source := func() (inventory.Inventory, error) {
		g := gwIP.Load().(string)
		local := "192.168.10.22"
		if g == "10.20.0.1" {
			local = "10.20.0.88"
		}
		return inventory.Inventory{
			RoutesKnown: true,
			Links: []inventory.Link{{
				Name:      "wlan",
				Addresses: []netip.Addr{ip(local)},
				Gateways:  []netip.Addr{ip(g)},
				Default4:  true,
			}},
		}, nil
	}
	discover := func(ctx context.Context, routes []portmap.RouteEntry) (portmap.Target, error) {
		if len(routes) != 1 {
			t.Errorf("expected 1 private gateway route, got %+v", routes)
		}
		discovered.Add(1)
		return portmap.Target{
			IP:       routes[0].Gateway,
			Local:    routes[0].Local,
			Protocol: portmap.ProtocolPCP,
		}, nil
	}
	s := testSession(t, Options{Name: "auto-gw", NetworkSource: source, discoverGateway: discover})
	s.startDiscovery()
	waitFor(t, func() bool { return s.plan.Load().GatewayDone() })
	target := s.plan.Load().GatewayTarget()
	if discovered.Load() != 1 || target.IP != ip("192.168.10.1") || target.Local != ip("192.168.10.22") || target.Protocol != portmap.ProtocolPCP {
		t.Fatalf("unexpected initial auto gateway: %+v calls=%d", target, discovered.Load())
	}

	// Simulate switching to a different router/subnet; discovery must re-run automatically.
	gwIP.Store("10.20.0.1")
	s.NetworkChanged()
	waitFor(t, func() bool {
		return discovered.Load() == 2 && s.plan.Load().GatewayDone() && s.plan.Load().GatewayTarget().IP == ip("10.20.0.1")
	})
	if s.plan.Load().GatewayTarget().Local != ip("10.20.0.88") {
		t.Fatalf("unexpected handover gateway: %+v", s.plan.Load().GatewayTarget())
	}
}

func TestLocalCandidatesExcludeNonDefaultPublicHost(t *testing.T) {
	ip := netip.MustParseAddr
	source := func() (inventory.Inventory, error) {
		return inventory.Inventory{
			RoutesKnown: true,
			Links: []inventory.Link{
				{Name: "wlan", Addresses: []netip.Addr{ip("192.168.1.15"), ip("203.0.113.10")}, Gateways: []netip.Addr{ip("192.168.1.1")}, Default4: true},
				{Name: "vpn", Addresses: []netip.Addr{ip("2.0.0.1")}},
			},
		}, nil
	}
	s := testSession(t, Options{Name: "filter", NetworkSource: source, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}})
	plan := s.plan.Load()
	filter := hostIPFilter(plan.Snapshot)
	if filter(net.ParseIP("2.0.0.1")) || filter(net.ParseIP("::ffff:2.0.0.1")) || !filter(net.ParseIP("192.168.1.15")) || !filter(net.ParseIP("203.0.113.10")) {
		t.Fatal("unexpected hostIPFilter decision")
	}
	l := &path{local: offer{Generation: 1, User: "u"}, ice: ICEView{Network: "udp4"}, changed: make(notice, 1)}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"udp4": l}}
	handler := s.candidateHandler(t.Context(), p, l, ice.NetworkTypeUDP4, "u", plan)
	for _, addr := range []string{"2.0.0.1", "192.168.1.15", "203.0.113.10"} {
		c, err := ice.NewCandidateHost(&ice.CandidateHostConfig{Network: "udp4", Address: addr, Port: 40000, Component: 1})
		if err != nil {
			t.Fatal(err)
		}
		handler(c)
	}
	if len(l.local.Candidates) != 2 || strings.Contains(strings.Join(l.local.Candidates, " "), "2.0.0.1") {
		t.Fatalf("unexpected gathered candidates: %v", l.local.Candidates)
	}
}
