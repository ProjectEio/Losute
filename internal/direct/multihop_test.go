package direct

import (
	"bytes"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/tunnel"
)

// A--UDP4--B--TCP4--C--UDP6--D--TCP6--E. Adjacent members are the only
// participants with a common ICE transport. No external servers are used.
func TestFourTransportChain(t *testing.T) {
	if os.Getenv("LOSUTE_TEST_IPV6") != "1" {
		t.Skip("requires a bindable IPv6 address")
	}
	nic := localIPv6Adapter(t)
	ips, _ := nic.iface.Addrs()
	if len(ips) < 2 {
		t.Skip("requires both address families")
	}
	types := [][]ice.NetworkType{
		{ice.NetworkTypeUDP4},
		{ice.NetworkTypeUDP4, ice.NetworkTypeTCP4},
		{ice.NetworkTypeTCP4, ice.NetworkTypeUDP6},
		{ice.NetworkTypeUDP6, ice.NetworkTypeTCP6},
		{ice.NetworkTypeTCP6},
	}
	var nodes []testNode
	var code string
	for i, networks := range types {
		if i > 0 {
			prev := nodes[i-1]
			waitFor(t, func() bool { prev.mu.Lock(); defer prev.mu.Unlock(); return prev.book != nil })
			if i > 1 {
				if err := prev.Switch(tunnel.ProviderLocal); err != nil {
					t.Fatal(err)
				}
			}
			code = prev.Status().Code
		}
		nodes = append(nodes, startWithOptions(t, code, Options{Name: string(rune('A' + i)), Networks: networks, iceNet: nic}))
	}
	a, b, c, d, e := nodes[0], nodes[1], nodes[2], nodes[3], nodes[4]
	ready := func() bool {
		fwd, back := a.remote(e).Hops, e.remote(a).Hops
		return slices.Equal(hopIDs(fwd), []string{b.id, c.id, d.id, e.id}) && slices.Equal(hopIDs(back), []string{d.id, c.id, b.id, a.id})
	}
	waitFor(t, ready)
	for i, hop := range a.remote(e).Hops {
		if hop.Network != types[i][len(types[i])-1].String() {
			t.Fatalf("link %d: %s", i, hop.Network)
		}
	}
	for _, g := range nodes {
		g.mu.Lock()
		if g.stopInvite != nil {
			g.stopInvite()
		}
		g.mu.Unlock()
	}
	checkDatagram(t, a, e, bytes.Repeat([]byte{23}, maxUDP))
	checkDatagram(t, e, a, bytes.Repeat([]byte{37}, maxUDP))
	for _, g := range nodes[1:4] {
		if g.Status().Forwarded != 2 {
			t.Fatal("missing forwarding hop", g.Status().Name)
		}
	}
	if err := a.SendMessage("", "discovery"); err != nil {
		t.Fatal(err)
	}
	for _, g := range nodes {
		waitFor(t, func() bool { return len(g.Status().Messages) == 1 })
		if g.Status().Messages[0].From != "A" {
			t.Fatal("wrong origin")
		}
	}
	if v := a.Status().LAN; v.Copies != 1 || v.Saved != 3 {
		t.Fatal("unexpected fanout", v)
	}
	// A new bridge must learn both sides before the old bridge goes away.
	if err := b.Switch(tunnel.ProviderLocal); err != nil {
		t.Fatal(err)
	}
	spare := startWithOptions(t, b.Status().Code, Options{Name: "C2", Networks: types[2], iceNet: nic})
	waitFor(t, func() bool {
		return spare.remote(b).Plan.Primary != "" && spare.remote(d).Plan.Primary != "" &&
			b.remote(spare).Plan.Primary != "" && d.remote(spare).Plan.Primary != ""
	})
	now := time.Now()
	c.Close()
	c = spare
	waitFor(t, ready)
	t.Logf("handover=%s", time.Since(now))
	checkDatagram(t, a, e, []byte("again"))
	checkDatagram(t, e, a, []byte("return"))
	spare.Close()
	waitFor(t, func() bool { return a.remote(e).ViaID == "" && e.remote(a).ViaID == "" })
	if a.SendMessage(e.id, "no route") == nil {
		t.Fatal("route persisted through withdrawal")
	}
}
