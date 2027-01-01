package direct

import (
	"encoding/binary"
	"fmt"
	"testing"
	"time"

	"losute/pkg/route"
)

func fullRoom(now time.Time) *Session {
	s := &Session{peers: make(map[string]*peer, maxMembers-1)}
	s.lan.prefix[3] = maxMembers
	for i := 1; i < maxMembers; i++ {
		id := fmt.Sprintf("%016x", i)
		plan := route.Plan{Primary: "udp4", Paths: []route.Sample{{Name: "udp4", Up: true, RTT: 21}}}
		p := &peer{slot: byte(i), PeerView: PeerView{ID: id, Plan: plan, Paths: plan.Paths}, advert: announcement{at: now}}
		s.peers[id], s.lan.bySlot[i] = p, p
	}
	return s
}

func TestCompactTTL(t *testing.T) {
	now := time.Unix(123, 0)
	s := fullRoom(now)
	dst := s.lan.bySlot[1]
	makeHeader := func(seq uint64) []byte { return append(binary.BigEndian.AppendUint64(nil, seq), 0) }
	full := s.appendTable(makeHeader(1), dst, now)
	if len(full) != 9+route.TableSize(253) {
		t.Fatal(len(full))
	}
	for _, size := range []int{0, 80, 1127} {
		frame := padPing(append(make([]byte, 9+reportSize), full...), size)
		if len(pingAnnouncement(frame)) != len(full) {
			t.Fatal("padded compact table")
		}
	}
	keep := s.appendTable(makeHeader(2), dst, now.Add(interval))
	if len(keep) != 17 {
		t.Fatal("redundant table")
	}
	s.readLinks(dst, keep, now)
	s.readLinks(dst, full, now)
	if dst.advert.seq != 2 || len(dst.advert.paths) != 252 {
		t.Fatal("cross-path ordering")
	}
	original := dst.advert.tableAt
	s.readLinks(dst, binary.BigEndian.AppendUint64(append(makeHeader(3)[:8], retainFlag), 1), now.Add(routeTTL+1))
	if dst.advert.tableAt != original || !dst.advert.refresh {
		t.Fatal("retain extended table lifetime")
	}
	s.lan.bySlot[2].Plan = route.Plan{}
	smaller := s.appendTable(makeHeader(4), dst, now.Add(interval*2))
	if len(smaller) != 23 || smaller[8]&deltaFlag == 0 {
		t.Fatal("withdrawal held")
	}
	s.readLinks(dst, smaller, now)
	for _, path := range dst.advert.paths {
		if path.dst == s.lan.bySlot[2] {
			t.Fatal("withdrawn leg retained")
		}
	}
	s.readLinks(dst, full, now)
	if len(dst.advert.paths) != 251 {
		t.Fatal("replayed old table")
	}
}

func TestIdenticalSnapshotAdvancesRevisionWithoutRebuilding(t *testing.T) {
	now := time.Unix(100, 0)
	var s Session
	p := &peer{slot: 2, fullAt: now}
	var tree route.Tree
	snapshot := func(seq uint64, flags byte) []byte {
		header := append(binary.BigEndian.AppendUint64(nil, seq), compactFlag|flags)
		return tree.AppendTo(header)
	}
	s.readLinks(p, snapshot(1, 0), now)
	if !s.routes.pending || p.advert.tableSeq != 1 {
		t.Fatal("missing initial table")
	}

	s.routes.pending = false
	next := now.Add(interval)
	s.readLinks(p, snapshot(2, 0), next)
	s.readLinks(p, snapshot(1, refreshFlag), next)
	if s.routes.pending || p.advert.tableSeq != 2 || p.advert.tableAt != next {
		t.Fatal("an unchanged table should only advance revision and freshness")
	}
	if p.fullAt != now {
		t.Fatal("an old refresh request invalidated the last full reply")
	}
}

func TestDecodeLinksRequiresExactFrame(t *testing.T) {
	header := append(binary.BigEndian.AppendUint64(nil, 9), retainFlag|refreshFlag)
	frame := binary.BigEndian.AppendUint64(header, 7)
	update, ok := decodeLinks(frame)
	if !ok || update.kind != retainFlag || !update.refresh || update.seq != 9 || update.base != 7 || len(update.payload) != 0 {
		t.Fatalf("unexpected retained table %+v", update)
	}
	unknown := append(binary.BigEndian.AppendUint64(nil, 9), retainFlag|1)
	for _, bad := range [][]byte{nil, frame[:len(frame)-1], append(frame, 0), binary.BigEndian.AppendUint64(unknown, 7)} {
		if _, ok := decodeLinks(bad); ok {
			t.Fatalf("accepted malformed announcement %x", bad)
		}
	}
}

func TestStableRouteUpdates(t *testing.T) {
	start := time.Unix(1000, 0)
	s := fullRoom(start)
	to := s.lan.bySlot[1]
	total, full := 0, 0
	for tick := range 80 {
		at := start.Add(time.Duration(tick) * interval)
		for _, p := range s.peers {
			p.advert.at = at
		}
		frame := s.appendTable(append(binary.BigEndian.AppendUint64(nil, uint64(tick+1)), 0), to, at)
		total += len(frame)
		if frame[8]&compactFlag != 0 {
			full++
		}
	}
	if full != 3 {
		t.Fatal("unexpected refresh count", full)
	}
	t.Logf("12s, 253 destinations, %d full tables, %d total link announcement bytes per neighbor", full, total)
	to.Plan.Paths[0].RTT = 85
	next := s.appendTable(append(binary.BigEndian.AppendUint64(nil, 81), 0), to, start.Add(12*time.Second))
	if next[8]&deltaFlag == 0 || len(next) != 23 {
		t.Fatal("expected a single changed route", len(next))
	}
	t.Logf("one edge changed: %d vs %d bytes", len(next), 9+route.TableSize(253))
}

func TestRecoverLostRouteWithdrawal(t *testing.T) {
	now := time.Unix(100, 0)
	a, b := Session{}, Session{}
	a.lan.prefix[3], b.lan.prefix[3] = 1, 2
	dst := &peer{slot: 3, PeerView: PeerView{ID: "dst", Plan: route.Plan{Primary: "udp6", Paths: []route.Sample{{Name: "udp6", RTT: 7}}}}, advert: announcement{at: now}}
	a.peers = map[string]*peer{"dst": dst}
	b.lan.bySlot[3] = dst
	from, to := &peer{slot: 1}, &peer{slot: 2}
	b.readLinks(from, a.appendLinks(nil, to, now), now)
	if len(from.advert.paths) != 1 {
		t.Fatal("missing initial table")
	}
	dst.Plan = route.Plan{}
	_ = a.appendLinks(nil, to, now.Add(interval)) // Lost withdrawal
	at := now.Add(2 * interval)
	b.readLinks(from, a.appendLinks(nil, to, at), at)
	if !from.advert.refresh || from.advert.tableAt != now {
		t.Fatal("reference to missing table accepted")
	}
	a.readLinks(to, b.appendLinks(nil, from, at), at)
	reply := a.appendLinks(nil, to, at.Add(interval))
	if reply[8]&compactFlag == 0 {
		t.Fatal("repair request ignored")
	}
	b.readLinks(from, reply, at.Add(interval))
	if len(from.advert.paths) != 0 || from.advert.refresh {
		t.Fatal("lost withdrawal not recovered")
	}
}

func TestRouteRepairOnlyWhenMissingSlotArrives(t *testing.T) {
	s := Session{peers: map[string]*peer{}}
	self := record{Slot: 1}
	add := func(slot byte) *peer {
		p := &peer{slot: slot, PeerView: PeerView{ID: fmt.Sprint(slot)}}
		s.peers[p.ID] = p
		s.indexRoom(self)
		return p
	}
	neighbor := add(2)
	add(3)
	var tree route.Tree
	tree[4] = route.Branch{Leg: route.Leg{Cost: 5}}
	tree[3] = route.Branch{Parent: 4, Leg: route.Leg{Cost: 5}}
	now := time.Now()
	send := func(seq uint64) {
		header := append(binary.BigEndian.AppendUint64(nil, seq), compactFlag)
		s.readLinks(neighbor, tree.AppendTo(header), now)
	}
	send(1)
	add(5)
	if neighbor.advert.refresh || len(neighbor.advert.paths) != 0 {
		t.Fatal("unrelated addition refreshed unknown branch")
	}
	add(4)
	// A local directory update is sufficient to expand the cached tree.
	if neighbor.advert.refresh || len(neighbor.advert.paths) != 2 {
		t.Fatal("branch not restored")
	}
	delete(s.peers, "4")
	replacement := add(4)
	if !neighbor.advert.refresh || len(neighbor.advert.paths) != 0 {
		t.Fatal("route retained after occupant changed")
	}
	send(3)
	if neighbor.advert.paths[0].dst != replacement {
		t.Fatal("stale occupant")
	}
}

func TestDroppedAndReorderedDelta(t *testing.T) {
	start := time.Unix(500, 0)
	a := Session{peers: map[string]*peer{}}
	b := Session{}
	a.lan.prefix[3], b.lan.prefix[3] = 1, 2
	for slot := byte(3); slot <= 10; slot++ {
		id := fmt.Sprint(slot)
		p := &peer{slot: slot, PeerView: PeerView{ID: id, Plan: route.Plan{Primary: "udp4", Paths: []route.Sample{{Name: "udp4", RTT: 8}}}}, advert: announcement{at: start}}
		a.peers[id] = p
		b.lan.bySlot[slot] = p
	}
	from, to := &peer{slot: 1}, &peer{slot: 2}
	send := func(tick int) []byte {
		return a.appendLinks(nil, to, start.Add(time.Duration(tick)*interval))
	}
	b.readLinks(from, send(0), start)
	a.peers["3"].Plan = route.Plan{}
	lost := send(1)
	a.peers["4"].Plan = route.Plan{}
	later := send(2)
	if len(lost) != 23 || len(later) != 23 || binary.BigEndian.Uint64(later[9:]) != 2 {
		t.Fatal("missing delta base")
	}
	at := start.Add(2 * interval)
	b.readLinks(from, later, at)
	b.readLinks(from, lost, at)
	v := &from.advert
	if !v.refresh || v.tableSeq != 1 || v.seq != 3 || len(v.paths) != 8 || v.tableAt != start {
		t.Fatal("modified the wrong base")
	}
	a.readLinks(to, b.appendLinks(nil, from, at), at)
	full := send(3)
	if full[8]&compactFlag == 0 {
		t.Fatal("did not resync")
	}
	b.readLinks(from, full, at)
	if len(v.paths) != 6 || v.refresh {
		t.Fatal("withdrawal not repaired")
	}
	a.peers["5"].Plan = route.Plan{}
	patch := send(4)
	keep := send(5)
	b.readLinks(from, keep, at)
	b.readLinks(from, patch, at)
	if len(v.paths) != 5 || v.refresh || v.seq != 6 || v.tableSeq != 5 {
		t.Fatal("lost out-of-order delivery", len(v.paths), v.tableSeq)
	}
	b.readLinks(from, full, at)
	if len(v.paths) != 5 || v.seq != 6 {
		t.Fatal("old snapshot resurrected route")
	}
}

func BenchmarkRouteHub254(b *testing.B) {
	for _, dense := range []bool{false, true} {
		label := "sparse"
		if dense {
			label = "dense"
		}
		b.Run(label, func(b *testing.B) {
			now := time.Unix(1234, 0)
			s := fullRoom(now)
			// In a sparse room most leaves have two upstream links.
			// A dense room has a full vector from every neighbor.
			for _, p := range s.peers {
				tree := &route.Tree{}
				for i := 1; i < maxMembers; i++ {
					if byte(i) == p.slot || !dense && i != 1 && p.slot != 1 {
						continue
					}
					tree[i] = route.Branch{Leg: route.Leg{Cost: 21, RTT: 21}}
				}
				p.advert.tree, p.advert.tableAt = tree, now
				s.expandTable(p)
			}
			s.reroute(now)
			b.ReportAllocs()
			b.ResetTimer()
			for b.Loop() {
				s.reroute(now)
			}
			if s.lan.bySlot[2].backup.Via == "" {
				b.Fatal("lost alternate")
			}
		})
	}
}

func TestIndexFollowsAddressChanges(t *testing.T) {
	s := fullRoom(time.Now())
	clear(s.lan.bySlot[:])
	s.lan.prefix = [4]byte{10, 0, 42, 0}
	self := record{Slot: maxMembers}
	s.indexRoom(self)
	a, b := s.lan.bySlot[1], s.lan.bySlot[2]
	a.slot, b.slot = b.slot, a.slot
	s.indexRoom(self)
	if a.IP != "10.0.42.2" || b.IP != "10.0.42.1" || s.lan.bySlot[2] != a || s.lan.bySlot[1] != b {
		t.Fatal("stale addresses after slot swap")
	}
	delete(s.peers, a.ID)
	next := &peer{slot: a.slot, PeerView: PeerView{ID: "replacement"}}
	s.peers[next.ID] = next
	s.indexRoom(self)
	if s.lan.bySlot[2] != next || next.IP != a.IP {
		t.Fatal("new occupant was not indexed")
	}
	b.slot, self.Slot = self.Slot, b.slot
	s.indexRoom(self)
	if s.lan.view.IP != "10.0.42.1" || b.IP != "10.0.42.254" || s.lan.bySlot[1] != nil {
		t.Fatal("stale self address")
	}
}

func BenchmarkIndexRoom254(b *testing.B) {
	s := fullRoom(time.Now())
	clear(s.lan.bySlot[:])
	s.lan.prefix = [4]byte{10, 0, 42, 0}
	self := record{Slot: maxMembers}
	s.indexRoom(self)
	b.ReportAllocs()
	for b.Loop() {
		s.indexRoom(self)
	}
	if s.lan.bySlot[1].IP != "10.0.42.1" || s.lan.view.IP != "10.0.42.254" {
		b.Fatal("invalid room index")
	}
}

func BenchmarkRoomSnapshot254(b *testing.B) {
	now := time.Now()
	s := fullRoom(now)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		v := s.Status()
		if len(v.Peers) != maxMembers-1 {
			b.Fatal(len(v.Peers))
		}
	}
}

func TestPeerViewsHaveIndependentStorage(t *testing.T) {
	s := fullRoom(time.Now())
	prev := s.Status().Peers
	if prev[0].Plan.Paths != nil {
		t.Fatal("selector scratch escaped into snapshot")
	}
	first, second := prev[0].Paths, prev[1].Paths
	if len(first) != 1 || cap(first) != 1 || len(second) != 1 {
		t.Fatal("sample bounds")
	}
	first[0].RTT = 700
	first = append(first, route.Sample{RTT: 500})
	if second[0].RTT != 21 || s.Status().Peers[0].Paths[0].RTT != 21 {
		t.Fatal("a reader mutated its neighbor or a live sample", first)
	}
}
