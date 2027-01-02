package direct

import (
	"net"
	"net/netip"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"
	"losute/internal/network/inventory"
	"losute/pkg/stun"
)

// The secondary interface has a public address and no default route. If
// bound for STUN, its unmodified address would also appear as a srflx.
type twoLinkNet struct {
	transport.Net
	primary, secondary *multiRouter
	secondaryBinds     atomic.Int32
}

func (n *twoLinkNet) Interfaces() ([]*transport.Interface, error) {
	var links []*transport.Interface
	for i, r := range []*multiRouter{n.primary, n.secondary} {
		nic := transport.NewInterface(net.Interface{Index: i + 1, Name: r.localIP.String(), Flags: net.FlagUp, MTU: 1500})
		bits := r.localIP.BitLen()
		nic.AddAddress(&net.IPNet{IP: r.localIP.AsSlice(), Mask: net.CIDRMask(bits, bits)})
		links = append(links, nic)
	}
	return links, nil
}

func (n *twoLinkNet) ListenUDP(_ string, addr *net.UDPAddr) (transport.UDPConn, error) {
	if addr.AddrPort().Addr().Unmap() == n.secondary.localIP {
		n.secondaryBinds.Add(1)
		return n.secondary.listen(addr.Port), nil
	}
	return n.primary.listen(addr.Port), nil
}

func TestICEAgentFiltersBeforeGathering(t *testing.T) {
	for _, tc := range []struct {
		network ice.NetworkType
		stun    bool
	}{
		{ice.NetworkTypeUDP4, true},
		{ice.NetworkTypeUDP4, false},
		{ice.NetworkTypeTCP4, false},
		{ice.NetworkTypeUDP6, false},
		{ice.NetworkTypeTCP6, false},
	} {
		name := tc.network.String()
		if tc.stun {
			name += "-stun"
		}
		t.Run(name, func(t *testing.T) {
			w := newMultiWorld()
			t.Cleanup(w.close)
			v, err := vnet.NewNet(&vnet.NetConfig{})
			if err != nil {
				t.Fatal(err)
			}
			local, public, extra := "192.168.1.15", "198.51.100.10", "203.0.113.20"
			if tc.network.IsIPv6() {
				local, public, extra = "2001:db8:1::1", "2001:db8:1::1", "2001:db8:2::1"
			}
			n := &twoLinkNet{Net: v, primary: w.addRouter(public, local, multiFullCone, 1), secondary: w.addRouter(extra, extra, multiOpen, 2)}
			opts := Options{Name: "filter", Networks: []ice.NetworkType{tc.network}, iceNet: n}
			want := []string{"host " + local}
			if tc.stun {
				server := w.addRouter("192.0.2.11", "192.0.2.11", multiOpen, 3).listen(3478)
				go stun.ServeSTUN(server, nil)
				opts.STUN = []string{"stun:192.0.2.11:3478"}
				want = append(want, "srflx "+public)
			}
			s := testSession(t, opts)
			s.installNetwork(inventory.Capture(func() (inventory.Inventory, error) {
				return inventory.Inventory{RoutesKnown: true, Links: []inventory.Link{
					{Name: local, Addresses: []netip.Addr{n.primary.localIP}, Default4: tc.network.IsIPv4(), Default6: tc.network.IsIPv6()},
					{Name: extra, Addresses: []netip.Addr{n.secondary.localIP}},
				}}, nil
			}))
			checkGatheredCandidates(t, s, tc.network, want)
			if count := n.secondaryBinds.Load(); count != 0 {
				t.Errorf("bound %d sockets on excluded link", count)
			}
		})
	}
}

func checkGatheredCandidates(t *testing.T, s *Session, network ice.NetworkType, want []string) {
	t.Helper()
	l := &path{plan: s.plan.Load(), local: offer{Generation: 1, User: "test"}, ice: ICEView{Network: network.String()}, changed: make(notice, 1)}
	p := &peer{ctx: t.Context()}
	agent, closeAgent, err := s.newAgent(network, l, 1)
	if err != nil {
		t.Fatal(err)
	}
	defer closeAgent()
	handler := s.candidateHandler(t.Context(), p, l, network, "test")
	done := make(chan struct{})
	if err := agent.OnCandidate(func(c ice.Candidate) {
		handler(c)
		if c == nil {
			close(done)
		}
	}); err != nil {
		t.Fatal(err)
	}
	if err := agent.GatherCandidates(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-done:
	case <-time.After(gatherBudget):
		t.Fatal("ICE gathering timed out")
	}
	candidates, err := agent.GetLocalCandidates()
	if err != nil {
		t.Fatal(err)
	}
	var internal, published []string
	for _, c := range candidates {
		internal = append(internal, c.Type().String()+" "+c.Address())
	}
	for _, raw := range l.local.Candidates {
		c, err := ice.UnmarshalCandidate(raw)
		if err != nil {
			t.Fatal(err)
		}
		published = append(published, c.Type().String()+" "+c.Address())
	}
	slices.Sort(internal)
	slices.Sort(published)
	if !l.local.Complete || !slices.Equal(internal, want) || !slices.Equal(published, want) {
		t.Errorf("agent %v, offer %v, want %v", internal, published, want)
	}
}
