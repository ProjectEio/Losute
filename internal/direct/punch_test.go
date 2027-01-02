package direct

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"

	"github.com/pion/ice/v4"
	"github.com/pion/logging"
	"github.com/pion/transport/v5/vnet"
	"losute/internal/network/stunpool"
	"losute/internal/traversal"
	"losute/pkg/stun"
)

func TestPunchOfferWireAndAdvancement(t *testing.T) {
	punch := traversal.Offer{Addr: netip.MustParseAddr("198.51.100.7"), Port: 41234, Mode: traversal.Variable, Delta: -2}
	base := offer{Generation: 1, User: "ufrag1", Password: strings.Repeat("p", 22), Candidates: []string{"cand1"}}
	finished := base
	finished.Complete = true
	withPunch := finished
	withPunch.Punch = punch

	if !withPunch.advances(finished) || !withPunch.advances(base) {
		t.Fatal("punch offer did not advance completed/in-progress offer")
	}
	if finished.advances(withPunch) || withPunch.advances(withPunch) {
		t.Fatal("non-monotone punch offer accepted")
	}
	otherPunch := withPunch
	otherPunch.Punch.Port = 41235
	if otherPunch.advances(withPunch) {
		t.Fatal("mutated punch accepted in same generation")
	}

	raw := encodeOffers(map[string]offer{"udp4": withPunch})
	got, ok := decodeOffers(raw)
	if !ok || got["udp4"].Punch != punch {
		t.Fatalf("wire round-trip mismatch: ok=%v got=%+v", ok, got["udp4"].Punch)
	}
	if _, ok := decodeOffers(raw[:len(raw)-1]); ok {
		t.Fatal("truncated punch accepted")
	}
	// Corrupt IP to private 10.0.0.1 and verify rejection.
	bad := append([]byte(nil), raw...)
	copy(bad[len(bad)-9:len(bad)-5], []byte{10, 0, 0, 1})
	if _, ok := decodeOffers(bad); ok {
		t.Fatal("private punch IP accepted")
	}
}

func virtualDualSTUNRoom(t *testing.T, nats ...vnet.NATType) []Options {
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
		return !c.DestinationAddr().(*net.UDPAddr).IP.IsPrivate()
	})
	var urls []string
	var stunConns []net.PacketConn
	for idx, stunIP := range []string{"192.0.2.101", "192.0.2.102"} {
		srv, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{stunIP}})
		check(err)
		check(wan.AddNet(srv))
		urls = append(urls, fmt.Sprintf("stun:%s:%d", stunIP, 3478+idx))
		sock, err := srv.ListenUDP("udp4", &net.UDPAddr{IP: net.ParseIP(stunIP), Port: 3478 + idx})
		check(err)
		stunConns = append(stunConns, sock)
	}
	var opts []Options
	for i := range nats {
		lan, err := vnet.NewRouter(&vnet.RouterConfig{
			StaticIPs:     []string{fmt.Sprintf("198.51.100.%d", i+1)},
			CIDR:          fmt.Sprintf("10.%d.0.0/24", i+1),
			NATType:       &nats[i],
			LoggerFactory: logger,
		})
		check(err)
		node, err := vnet.NewNet(&vnet.NetConfig{StaticIPs: []string{fmt.Sprintf("10.%d.0.2", i+1)}})
		check(err)
		check(lan.AddNet(node))
		check(wan.AddRouter(lan))
		opts = append(opts, Options{
			Name:     fmt.Sprint(i + 1),
			iceNet:   node,
			STUN:     urls,
			Networks: []ice.NetworkType{ice.NetworkTypeUDP4},
		})
	}
	check(wan.Start())
	t.Cleanup(func() { _ = wan.Stop() })
	for _, sock := range stunConns {
		t.Cleanup(func() { _ = sock.Close() })
		go stun.ServeSTUN(sock, nil)
	}
	return opts
}

func TestBirthdayPunchSymmetricVsPortRestrictedVNet(t *testing.T) {
	port := vnet.NATType{FilteringBehavior: vnet.EndpointAddrPortDependent}
	sym := vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}

	t.Run("dual-stun", func(t *testing.T) {
		a, b, _ := connectUDP(t, virtualDualSTUNRoom(t, port, sym))
		t.Logf("A ICE=%+v B ICE=%+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
		if a.Status().Network.UDP4.Mode != "consistent" || b.Status().Network.UDP4.Mode != "variable-port" || b.Status().Network.UDP4.Delta != 1 {
			t.Fatalf("unexpected mapping views: A=%+v B=%+v", a.Status().Network.UDP4, b.Status().Network.UDP4)
		}
	})

	t.Run("single-stun-fallback", func(t *testing.T) {
		// Single STUN server cannot pre-classify Cone vs Symmetric; two-half-round
		// fallback still succeeds directly on generation 1.
		a, b, _ := connectUDP(t, virtualRoom(t, nil, sym, port))
		t.Logf("A ICE=%+v B ICE=%+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
	})
}

func TestSeqDiagonalPunchSymmetricVsSymmetricVNet(t *testing.T) {
	sym := vnet.NATType{MappingBehavior: vnet.EndpointAddrPortDependent, FilteringBehavior: vnet.EndpointAddrPortDependent}
	a, b, _ := connectUDP(t, virtualDualSTUNRoom(t, sym, sym))
	t.Logf("A ICE=%+v B ICE=%+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
	if len(a.punchSem) != 0 || len(b.punchSem) != 0 {
		t.Fatal("established data path still holds the setup permit")
	}
	if a.remote(b).ICE[0].LocalType != "predicted" || b.remote(a).ICE[0].LocalType != "predicted" {
		t.Fatalf("expected predicted diagonal punch, got A=%+v B=%+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
	}
}

// --- Multi-socket Random Symmetric / Port-Restricted NAT Simulator ---
// Models a true multi-socket host behind a single public IPv4 NAT router,
// including uniform-random Symmetric NAT where sequential prediction cannot hit.

func TestBirthdayPunchRandomSymmetricVsPortRestricted(t *testing.T) {
	opts := newMultiTestEnv(t, multiPortRestricted, multiSymRandom)
	a, b, elapsed := connectUDP(t, opts)
	t.Logf("random-symmetric <-> port-restricted direct UDP in %v: A=%+v B=%+v", elapsed, a.remote(b).ICE[0], b.remote(a).ICE[0])
	if a.Status().Network.UDP4.Mode != "consistent" || b.Status().Network.UDP4.Mode != "variable-port" || b.Status().Network.UDP4.Delta != 0 {
		t.Fatalf("unexpected mappings: A=%+v B=%+v", a.Status().Network.UDP4, b.Status().Network.UDP4)
	}
	if a.remote(b).ICE[0].RemoteType != "birthday" || b.remote(a).ICE[0].LocalType != "birthday" {
		t.Fatalf("expected birthday punch, got A=%+v B=%+v", a.remote(b).ICE[0], b.remote(a).ICE[0])
	}
}

func TestRandomMappingsPreserveRelayDuringRetries(t *testing.T) {
	opts := newMultiTestEnv(t, multiSymRandom, multiFullCone, multiSymRandom)
	a := startWithOptions(t, "", opts[0])
	code := a.Status().Code
	b := startWithOptions(t, code, opts[1])
	c := startWithOptions(t, code, opts[2])

	waitFor(t, func() bool {
		return a.remote(b).Plan.Primary == "udp4" && c.remote(b).Plan.Primary == "udp4" &&
			a.remote(c).ViaID == b.id && c.remote(a).ViaID == b.id
	})
	if a.remote(c).Plan.Primary != "" || c.remote(a).Plan.Primary != "" {
		t.Fatal("random symmetric pair unexpectedly connected directly")
	}
	checkDatagram(t, a, c, []byte("relayed-random-sym"))
	waitFor(t, func() bool {
		ac, ca := a.remote(c), c.remote(a)
		return len(ac.ICE) != 0 && len(ca.ICE) != 0 &&
			ac.ICE[0].State == "paired-retry" && ca.ICE[0].State == "paired-retry"
	})
	checkDatagram(t, c, a, []byte("relay-during-paired-retry"))
	waitFor(t, func() bool {
		view := a.remote(c)
		return len(view.ICE) > 0 && view.ICE[0].Generation > 1 && view.ViaID == b.id
	})
	checkDatagram(t, a, c, []byte("relay-after-next-generation"))
}

func TestPunchDiagnosticsFormattingAndInvalidLocal(t *testing.T) {
	if got := formatOfferMode(traversal.Offer{Mode: traversal.Variable, Delta: 2}); got != "variable(+2)" {
		t.Fatalf("unexpected positive delta mode: %q", got)
	}
	if got := formatOfferMode(traversal.Offer{Mode: traversal.Variable, Delta: -1}); got != "variable(-1)" {
		t.Fatalf("unexpected negative delta mode: %q", got)
	}
	for _, tc := range []struct {
		view  stun.MappingView
		offer traversal.Offer
		want  string
	}{
		{stun.MappingView{Pattern: "single"}, traversal.Offer{Mode: traversal.Unknown}, "unknown(single)"},
		{stun.MappingView{Pattern: "unobserved"}, traversal.Offer{Mode: traversal.Unknown}, "unknown(unobserved)"},
		{stun.MappingView{Pattern: "incomplete"}, traversal.Offer{Mode: traversal.Unknown}, "unknown(incomplete)"},
		{stun.MappingView{Pattern: "stable"}, traversal.Offer{Mode: traversal.Unknown}, "unknown"},
		{stun.MappingView{Pattern: "irregular"}, traversal.Offer{Mode: traversal.Unknown}, "unknown"},
		{stun.MappingView{Pattern: "sequential"}, traversal.Offer{Mode: traversal.Variable, Delta: 1}, "variable(+1)"},
		{stun.MappingView{Pattern: "stable"}, traversal.Offer{Mode: traversal.Stable}, "stable"},
	} {
		if got := formatLocalMode(tc.view, tc.offer); got != tc.want {
			t.Errorf("formatLocalMode(%+v, %+v) = %q, want %q", tc.view, tc.offer, got, tc.want)
		}
	}

	s := testSession(t, Options{Name: "diag", LoopbackOnly: true})
	l := &path{local: offer{Generation: 2}, remote: offer{Generation: 2}, changed: make(notice, 1)}
	p := &peer{ctx: t.Context(), paths: map[string]*path{"udp4": l}}
	obs := stunpool.Observation{
		Latest: netip.MustParseAddrPort("192.168.1.2:40000"),
		View:   stun.MappingView{Mode: "consistent", Pattern: "stable"},
	}
	got, state := s.publishUDPObservation(p, l, 2, obs)
	if state != "exhausted" || got.Mode != traversal.Stable || formatLocalMode(obs.View, got) != "stable" {
		t.Fatalf("invalid local observation lost detected mode: state=%q offer=%+v", state, got)
	}
	s.setPunchDiag(l, 2, "stable", "variable(+1)", "birthday-scan")
	s.setPunchDiag(l, 1, "unknown", "unknown", "skip")
	if l.ice.LocalMode != "stable" || l.ice.RemoteMode != "variable(+1)" || l.ice.Strategy != "birthday-scan" {
		t.Fatalf("unexpected punch diagnostics (stale write leaked?): %+v", l.ice)
	}
}
