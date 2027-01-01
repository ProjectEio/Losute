package direct

import (
	"testing"
	"time"

	"losute/pkg/route"
)

// Equal reports from several volunteers must not cause all destinations
// to bounce between them on every refresh. No data is sent in this test.
func TestStableEqualRelays(t *testing.T) {
	now := time.Unix(1000, 0)
	s := fullRoom(now)
	const paths = 3
	for _, p := range s.peers {
		if p.slot > paths {
			p.Plan = route.Plan{}
			p.advert = announcement{}
			continue
		}
		tree := new(route.Tree)
		for i := paths + 1; i < maxMembers; i++ {
			tree[i] = route.Branch{Leg: route.Leg{Cost: 7, RTT: 7}}
		}
		p.advert.tree, p.advert.tableAt, p.advert.tableSeq = tree, now, 1
		s.expandTable(p)
	}
	choices := func() ([paths]int, int) {
		var byHop [paths]int
		changes := 0
		for _, p := range s.peers {
			if p.slot <= paths {
				continue
			}
			if p.selected.Via == "" || p.backup.Via == "" || p.selected.Via == p.backup.Via {
				t.Fatal("missing route or backup", p.slot)
			}
			byHop[p.selected.hops[0]-1]++
			changes += p.Switches
		}
		return byHop, changes
	}
	s.reroute(now)
	initial, changes := choices()
	for i := 1; i < 28; i++ {
		s.reroute(now.Add(time.Duration(i) * routeRefresh))
	}
	steady, total := choices()
	t.Logf("250 destinations via %v, %d changes after initial selection", steady, total-changes)
	if total != changes || steady != initial {
		t.Fatal("constant announcements caused route oscillation")
	}
	for _, count := range steady {
		if count < 50 || count > 116 {
			t.Fatal("unbalanced equal relays", steady)
		}
	}
	// Removing one volunteer should move only its own destinations.
	s.lan.bySlot[1].advert.at = time.Time{}
	s.reroute(now.Add(28 * routeRefresh))
	after, switched := choices()
	if after[0] != 0 || switched != total+steady[0] {
		t.Fatal("withdrawal disturbed independent paths", steady, after, switched-total)
	}
}
