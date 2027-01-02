package direct

import (
	"fmt"
	"net"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5/vnet"

	"losute/internal/direct/directory"
)

// All seven clients offer UDP4. Only the third NAT will pass packets from
// the last member. Neither of the two preferred volunteers can reach it.
func TestRepairBlockedVolunteers(t *testing.T) {
	const members = 7
	filter := func(c vnet.Chunk) bool {
		a := c.SourceAddr().(*net.UDPAddr).IP
		b := c.DestinationAddr().(*net.UDPAddr).IP
		if a.String() == virtualSTUN || b.String() == virtualSTUN {
			return true
		}
		x, y := a.To4()[3], b.To4()[3]
		return x != members && y != members || x == 3 || y == 3
	}
	opts := virtualRoom(t, filter, make([]vnet.NATType, members)...)
	first := startWithOptions(t, "", opts[0])
	code := first.Status().Code
	var third testNode
	for i := 1; i < members-1; i++ {
		member := startWithOptions(t, code, opts[i])
		if i == 2 {
			third = member
		}
	}
	waitFor(t, func() bool {
		first.mu.Lock()
		defer first.mu.Unlock()
		return len(first.peers) == members-2 && first.peers[third.id].card.Attached
	})
	start := time.Now()
	last := startWithOptions(t, code, opts[members-1])
	if !last.remote(third).OnDemand {
		t.Fatal("spare link was started before the primary ICE checks")
	}
	waitFor(t, func() bool {
		return last.remote(first).ViaID == third.id && first.remote(last).ViaID == third.id
	})
	if last.remote(first).Plan.Primary != "" || last.remote(third).Plan.Primary != "udp4" {
		t.Fatal("unexpected NAT bypass")
	}
	checkDatagram(t, last, first, []byte("repaired"))
	checkDatagram(t, first, last, []byte("reply"))
	t.Logf("two blocked neighbors, first usable spare in %s", time.Since(start))
}

func TestStableNeighborOrder(t *testing.T) {
	s := Session{id: "z", networkState: networkState{networks: udp4}, peers: make(map[string]*peer)}
	for _, id := range []string{"d", "c", "a", "b", "incompatible", "leaf"} {
		s.peers[id] = &peer{order: 1, networks: udp4, card: directory.Record{Attached: true}, PeerView: PeerView{ID: id, OnDemand: true}}
	}
	s.peers["incompatible"].networks = tcp4 | udp6
	s.peers["leaf"].absent = true
	s.connectRoom(directory.Record{Order: 1})
	for id, p := range s.peers {
		if p.OnDemand == (id == "a" || id == "b") {
			t.Fatal("unstable election", id)
		}
	}
	now := time.Unix(100, 0)
	s.repairConnectivity(now)
	s.repairConnectivity(now.Add(3 * time.Second))
	if s.peers["c"].OnDemand || !s.peers["d"].OnDemand {
		t.Fatal("expected one extra attempt")
	}
	s.repairConnectivity(now.Add(4 * time.Second))
	if !s.peers["d"].OnDemand {
		t.Fatal("attempts not staggered")
	}
	s.book = directory.New(s.id, nil)
	for _, p := range s.peers {
		p.ViaID = "c"
	}
	s.repairConnectivity(now.Add(5 * time.Second))
	if !s.peers["d"].OnDemand || !s.repairAt.IsZero() {
		t.Fatal("full coverage should stop repair")
	}
	for _, networks := range [][]ice.NetworkType{{ice.NetworkTypeUDP4, ice.NetworkTypeUDP4}, {ice.NetworkType(255)}} {
		if ValidateNetwork(Options{Networks: networks}) == nil {
			t.Fatal("invalid transport list")
		}
	}
}

func TestTwoNeighborsWithOverlappingCoverage(t *testing.T) {
	now := time.Unix(145, 0)
	s := Session{id: "A", networkState: networkState{networks: udp4}, book: directory.New("A", nil), peers: make(map[string]*peer)}
	for _, id := range []string{"B", "C", "D", "E", "F", "G", "H"} {
		p := &peer{networks: udp4, card: directory.Record{Attached: true}, PeerView: PeerView{ID: id, OnDemand: true, ViaID: "B"}}
		s.peers[id] = p
	}
	for _, id := range []string{"B", "C"} {
		p := s.peers[id]
		p.OnDemand, p.ViaID, p.Plan.Primary = false, "", "udp4"
		p.advert.at = now
	}
	s.peers["F"].ViaID = ""
	s.peers["F"].networks = tcp6
	s.peers["G"].ViaID = ""
	s.peers["G"].card.Attached = false
	if s.spareNeighbor(now) != nil {
		t.Fatal("unrelated or unattached leaf selected")
	}
	s.peers["H"].ViaID = ""
	if s.spareNeighbor(now) != s.peers["H"] {
		t.Fatal("two live neighbors hid a coverage gap")
	}
	s.peers["H"].OnDemand = false
	if s.spareNeighbor(now) != nil {
		t.Fatal("retried an existing pair or flooded unrelated leaves")
	}
}

func TestBootstrapSpareUsesPlannedBranch(t *testing.T) {
	s := Session{id: "last", networkState: networkState{networks: udp4}, peers: make(map[string]*peer)}
	self := directory.Record{Order: maxMembers}
	now := time.Unix(100, 0)
	usage := make(map[string]int)
	for size := 1; size < maxMembers; size++ {
		id := fmt.Sprint(size)
		s.peers[id] = &peer{order: uint64(size), networks: udp4, card: directory.Record{Attached: true}, PeerView: PeerView{ID: id}}
		if size < directory.MeshSize {
			continue
		}
		s.book = nil
		s.repairAt = time.Time{}
		for _, p := range s.peers {
			p.OnDemand = true
		}
		s.connectRoom(self)
		reserved := s.spareNeighbor(now)
		if reserved == nil || !reserved.OnDemand || reserved.ID != s.bootstrapSpare {
			t.Fatal("spare missing", size)
		}
		usage[reserved.ID]++
		s.repairConnectivity(now)
		s.repairConnectivity(now.Add(signalPoll - time.Millisecond))
		if !reserved.OnDemand {
			t.Fatal("initial pair not given time to check", size)
		}
		s.repairConnectivity(now.Add(signalPoll))
		if reserved.OnDemand {
			t.Fatal("reserve still idle", size)
		}
		s.book = directory.New(s.id, nil)
		s.connectRoom(self)
		active := 0
		for _, p := range s.peers {
			if !p.OnDemand {
				active++
			}
		}
		if active != 3 {
			t.Fatal("unused extra contacts after attaching", size, active)
		}
	}
	peak := 0
	for _, n := range usage {
		peak = max(peak, n)
	}
	if peak > 4 {
		t.Fatal("overloaded standby", peak)
	}
	t.Logf("%d arrivals distributed across %d spare branches, peak %d", maxMembers-directory.MeshSize, len(usage), peak)
}
