package direct

import (
	"bytes"
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"losute/internal/direct/directory"
	"losute/internal/direct/wire"
	"losute/pkg/route"
)

// In-memory direct links exercise the actual advertisement, admission,
// encoding and forwarding logic independent of local transport support.
func routedRoom(t testing.TB, links [][3]int) []*Session {
	t.Helper()
	rooms := make([]*Session, 5)
	for i := range rooms {
		s, err := newSession(t.Context(), Options{Name: string(rune('A' + i))})
		if err != nil {
			t.Fatal(err)
		}
		s.lan.prefix[3] = byte(i + 1)
		t.Cleanup(s.Close)
		rooms[i] = s
	}
	for _, s := range rooms {
		for _, other := range rooms {
			if other == s {
				continue
			}
			key := s.derivePair(other.id, other.private.PublicKey().Bytes(), "test")
			p := &peer{slot: other.lan.prefix[3], pair: key, PeerView: PeerView{ID: other.id, Name: other.opts.Name}}
			s.peers[p.ID], s.lan.bySlot[p.slot] = p, p
		}
	}
	for _, link := range links {
		a, b := rooms[link[0]], rooms[link[1]]
		for range 2 {
			p := a.peers[b.id]
			p.Plan = route.Plan{Primary: "udp4", K: 1, Paths: []route.Sample{{Name: "udp4", Up: true, RTT: float64(link[2])}}}
			p.paths = map[string]*path{"udp4": {out: make(chan route.Packet, 4)}}
			a, b = b, a
		}
	}
	syncVectors(rooms, links)
	return rooms
}

func syncVectors(rooms []*Session, links [][3]int) {
	start := time.Now().Add(-time.Duration(len(rooms)) * interval)
	for tick := range len(rooms) + 1 {
		at := start.Add(time.Duration(tick) * interval)
		for _, s := range rooms {
			s.reroute(at)
		}
		for _, link := range links {
			a, b := rooms[link[0]], rooms[link[1]]
			for range 2 {
				b.readLinks(b.peers[a.id], a.appendLinks(nil, a.peers[b.id], at), at)
				a, b = b, a
			}
		}
	}
	for _, s := range rooms {
		s.reroute(time.Now())
	}
}

func (p *peer) decode(frame []byte) route.Datagram {
	var batch [1]route.Datagram
	p.decodeBatch(frame, batch[:])
	return batch[0]
}

func drainLink(t *testing.T, from, to *Session) []byte {
	t.Helper()
	out := from.peers[to.id].paths["udp4"].out
	for len(out) > 0 {
		packet := to.peers[from.id].decode((<-out).Frame)
		body := bytes.Clone(packet.Data)
		packet.Release()
		if body != nil {
			return body
		}
	}
	t.Fatalf("missing packet on %s -> %s", from.opts.Name, to.opts.Name)
	return nil
}

func TestWeightedChainAndBackup(t *testing.T) {
	// A can use B or E. B has a direct route to D but C is much faster.
	rooms := routedRoom(t, [][3]int{{0, 1, 10}, {1, 2, 8}, {2, 3, 7}, {1, 3, 350}, {0, 4, 55}, {4, 3, 60}})
	a, b, c, d, e := rooms[0], rooms[1], rooms[2], rooms[3], rooms[4]
	dst := a.peers[d.id]
	var main, backup []HopView
	for _, p := range a.Status().Peers {
		if p.ID == dst.ID {
			main, backup = p.Hops, p.Backup
		}
	}
	if !slices.Equal(hopIDs(main), []string{b.id, c.id, d.id}) || !slices.Equal(hopIDs(backup), []string{e.id, d.id}) {
		t.Fatal("slow direct edge hid the better downstream route", main, backup)
	}
	if main[0].RTT != 10 || main[1].RTT != 8 || main[2].RTT != 7 || dst.ViaRTT != 25 {
		t.Fatal("wrong link delay", main)
	}
	payload := append([]byte{appSegment}, udpSegment(bytes.Repeat([]byte{17}, maxUDP))...)
	if err := a.send(dst, payload); err != nil {
		t.Fatal(err)
	}
	packet := drainLink(t, a, b)
	now := time.Now()
	from := b.peers[a.id]
	loop, skip, unknown := bytes.Clone(packet), bytes.Clone(packet), bytes.Clone(packet)
	loop[5], skip[1], unknown[5] = 1, 2, 254
	for _, bad := range [][]byte{packet[:4], loop, skip, unknown} {
		if src, _ := b.unwrap(from, bad, now); src != nil || b.forwarded != 0 {
			t.Fatal("accepted a loop or truncated route")
		}
	}
	b.unwrap(from, packet, now)
	packet = drainLink(t, b, c)
	c.peers[d.id].advert.at = now.Add(-2 * routeTTL)
	c.unwrap(c.peers[b.id], bytes.Clone(packet), now)
	if c.forwarded != 0 || c.forwardDrops != 1 {
		t.Fatal("forwarded to a stale neighbor")
	}
	c.peers[d.id].advert.at = now
	c.unwrap(c.peers[b.id], packet, now)
	packet = drainLink(t, c, d)
	forged := bytes.Clone(packet)
	forged[4] = 5 // A -> E -> C -> D, valid slots but not the sealed route.
	prev := d.peers[c.id]
	if src, _ := d.unwrap(prev, forged, now); src != nil {
		t.Fatal("rewritten path")
	}
	if src, _ := d.unwrap(d.peers[e.id], packet, now); src != nil {
		t.Fatal("wrong predecessor")
	}
	if src, data := d.unwrap(prev, bytes.Clone(packet), now); src != d.peers[a.id] || !bytes.Equal(data, payload) {
		t.Fatal("lost payload")
	}
	if src, _ := d.unwrap(prev, packet, now); src != nil {
		t.Fatal("duplicate accepted")
	}
	out := a.peers[b.id].paths["udp4"].out
	for len(out) < cap(out) {
		out <- route.Packet{}
	}
	if err := a.send(dst, payload); err != nil {
		t.Fatal("alternate not tried on local saturation", err)
	}
	e.unwrap(e.peers[a.id], drainLink(t, a, e), now)
	if src, data := d.unwrap(d.peers[e.id], drainLink(t, e, d), now); src != d.peers[a.id] || !bytes.Equal(data, payload) {
		t.Fatal("alternate dropped payload")
	}
	if dst.RelayedSent != 2 || b.forwarded != 1 || c.forwarded != 1 || e.forwarded != 1 {
		t.Fatal("wrong counters")
	}
}

func hopIDs(hops []HopView) []string {
	ids := make([]string, len(hops))
	for i, hop := range hops {
		ids[i] = hop.ID
	}
	return ids
}

func TestEveryMemberCanReceiveAndForward(t *testing.T) {
	rooms := routedRoom(t, [][3]int{{0, 1, 5}, {1, 2, 10}, {2, 3, 7}, {3, 4, 6}})
	a, b, c, d, e := rooms[0], rooms[1], rooms[2], rooms[3], rooms[4]
	for _, dst := range []*Session{c, d, e} {
		if a.peers[dst.id].ViaID != b.id {
			t.Fatal("missing path through first neighbor")
		}
	}
	data := []byte{appText, '1'}
	if err := a.broadcast(data); err != nil {
		t.Fatal(err)
	}
	if a.lan.view.Copies != 1 || a.lan.view.Saved != 3 {
		t.Fatal("missing broadcast recipients", a.lan.view)
	}
	now := time.Now()
	for i := 1; i < len(rooms); i++ {
		prev, n := rooms[i-1], rooms[i]
		src, payload := n.unpackGroup(n.peers[prev.id], drainLink(t, prev, n), now)
		if src != n.peers[a.id] || !bytes.Equal(payload, data) {
			t.Fatalf("lost broadcast on hop %d", i)
		}
	}
	if err := a.send(a.peers[d.id], data); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 3; i++ {
		prev, n := rooms[i-1], rooms[i]
		src, payload := n.unwrap(n.peers[prev.id], drainLink(t, prev, n), now)
		if n == d {
			if src != n.peers[a.id] || !bytes.Equal(payload, data) {
				t.Fatal("lost unicast")
			}
		} else if src != nil || payload != nil {
			t.Fatal("intermediate member received private unicast")
		}
	}
}

// Exercise all 252 volunteer positions and the largest sealed datagram.
// Each link uses the real scheduler and decoder but no network sockets.
func TestFullSubnetRelay(t *testing.T) {
	i, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	// This fixture is a single directed line, so each peer owns one
	// outbound queue and has just one possible predecessor.
	s := Session{peers: make(map[string]*peer)}
	var sequence []byte
	for id := 1; id <= maxMembers; id++ {
		name := route.Transport(id % 4).String()
		plan := route.Plan{Primary: name, K: 1, Paths: []route.Sample{{Name: name, Up: true, RTT: 4}}}
		p := &peer{slot: byte(id), PeerView: PeerView{ID: fmt.Sprint(id), Plan: plan},
			advert: announcement{at: now},
			paths:  map[string]*path{name: {out: make(chan route.Packet, 2)}},
		}
		s.peers[p.ID], s.lan.bySlot[id] = p, p
		sequence = append(sequence, p.slot)
	}
	src, dst := s.lan.bySlot[1], s.lan.bySlot[maxMembers]
	src.pair, dst.pair = i.aead, i.aead
	s.lan.prefix[3] = src.slot
	v := forwardingPath{Hop: route.Hop{Via: s.lan.bySlot[2].ID}, hops: string(sequence[1 : len(sequence)-1])}
	data := append([]byte{appSegment}, bytes.Repeat([]byte{0xa9}, route.MaxPayload-1)...)
	if err := s.relayVia(dst, v, data, now); err != nil {
		t.Fatal(err)
	}
	for pos := 1; pos < len(sequence); pos++ {
		prev, here := s.lan.bySlot[pos], s.lan.bySlot[pos+1]
		s.lan.prefix[3] = here.slot
		out := here.paths[here.Plan.Primary].out
		if len(out) != 2 {
			t.Fatalf("hop %d fragments %d", pos, len(out))
		}
		one, two := <-out, <-out
		if packet := prev.decode(two.Frame); packet.Data != nil {
			t.Fatal("premature reassembly")
		}
		packet := prev.decode(one.Frame)
		defer packet.Release()
		b := packet.Data
		from, body := s.unwrap(prev, b, now)
		if here == dst {
			if from != src || !bytes.Equal(data, body) {
				t.Fatal("lost full-size datagram")
			}
		} else if from != nil || len(body) > 0 {
			t.Fatal("intermediate delivery")
		}
	}
	if s.forwarded != maxMembers-2 || s.forwardDrops != 0 {
		t.Fatal("wrong hop count", s.forwarded)
	}
}

// End-to-end two-hop unicast including route framing, sender pacing,
// intermediary forwarding, deduplication and endpoint authentication.
// Use a fast virtual transport to measure CPU without queue throttling.
func BenchmarkTwoHopRelay(b *testing.B) {
	rooms := routedRoom(b, [][3]int{{0, 1, 6}, {1, 2, 7}})
	src, mid, dst := rooms[0], rooms[1], rooms[2]
	target := src.peers[dst.id]
	now := time.Now()
	a, c := src.peers[mid.id], mid.peers[dst.id]
	a.Plan.Paths[0].Rate, c.Plan.Paths[0].Rate = 1e12, 1e12
	first, second := a.paths["udp4"].out, c.paths["udp4"].out
	via, last := mid.peers[src.id], dst.peers[mid.id]
	data := append([]byte{appSegment}, udpSegment(make([]byte, 310))...)
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if err := src.relayVia(target, target.selected, data, now); err != nil {
			b.Fatal(err)
		}
		envelope := via.decode((<-first).Frame)
		mid.unwrap(via, envelope.Data, now)
		envelope.Release()
		if len(second) == 0 {
			b.Fatal("relay dropped frame")
		}
		received := last.decode((<-second).Frame)
		if sender, got := dst.unwrap(last, received.Data, now); sender != dst.peers[src.id] || !bytes.Equal(got, data) {
			b.Fatal("lost data")
		}
		received.Release()
	}
}

func TestWithdrawBeforeNextPacket(t *testing.T) {
	// A has two disjoint two-hop routes. B withdraws D, but continues
	// volunteering for other destinations. Do not send even one stale
	// packet while routine feedback is coalesced.
	rooms := routedRoom(t, [][3]int{{0, 1, 4}, {1, 3, 5}, {0, 2, 9}, {2, 3, 10}})
	a, b, c, d := rooms[0], rooms[1], rooms[2], rooms[3]
	dst, first, second := a.peers[d.id], a.peers[b.id], a.peers[c.id]
	if dst.ViaID != b.id || dst.backup.Via != c.id {
		t.Fatal("missing independent routes")
	}
	now := time.Now()
	b.peers[d.id].Plan = route.Plan{}
	b.reroute(now)
	a.reroute(now)
	a.readLinks(first, b.appendLinks(nil, b.peers[a.id], now), now)
	data := []byte{appText, 5}
	if err := a.send(dst, data); err != nil {
		t.Fatal(err)
	}
	if len(first.paths["udp4"].out) != 0 || len(second.paths["udp4"].out) != 1 {
		t.Fatal("packet routed through a withdrawn branch")
	}
	c.unwrap(c.peers[a.id], drainLink(t, a, c), now)
	src, received := d.unwrap(d.peers[c.id], drainLink(t, c, d), now)
	if src != d.peers[a.id] || !bytes.Equal(received, data) {
		t.Fatal("backup did not deliver")
	}
}

func TestBroadcastAcrossDifferentPreferredPrefixes(t *testing.T) {
	rooms := routedRoom(t, [][3]int{{0, 1, 6}, {1, 2, 6}, {0, 2, 10}, {2, 3, 7}})
	a, b, c, d := rooms[0], rooms[1], rooms[2], rooms[3]
	// C's advertisement to A is still missing D. B has learned C -> D,
	// while A prefers its own direct path to C. The compressed export must
	// omit D, but A can use the known edges to deliver the broadcast.
	via, dst := a.peers[c.id], a.peers[d.id]
	via.advert.tree[dst.slot] = route.Branch{}
	a.expandTable(via)
	now := time.Now()
	a.reroute(now)
	if dst.ViaID != b.id || a.routes.tree[dst.slot].Cost > 0 {
		t.Fatal("expected a usable local route with an unexportable prefix")
	}
	body := []byte{appText, 77}
	if err := a.broadcast(body); err != nil {
		t.Fatal(err)
	}
	for _, target := range []*Session{b, c, d} {
		prev := a
		if target == d {
			prev = c
		}
		packet := drainLink(t, prev, target)
		origin, received := target.unpackGroup(target.peers[prev.id], packet, now)
		if origin != target.peers[a.id] || !bytes.Equal(received, body) {
			t.Fatal("missing broadcast recipient", target.opts.Name)
		}
		if duplicate, _ := target.unpackGroup(target.peers[prev.id], packet, now); duplicate != nil {
			t.Fatal("duplicate group delivery")
		}
	}
	if a.lan.view.Copies != 2 || a.lan.view.Saved != 1 || b.forwarded != 0 || c.forwarded != 1 {
		t.Fatal("redundant copies", a.lan.view, b.forwarded, c.forwarded)
	}
}

func TestDepartureInvalidatesStaleNeighborRoutes(t *testing.T) {
	// A learns C has left before B has sent an updated route.
	rooms := routedRoom(t, [][3]int{{0, 1, 4}, {1, 2, 5}, {2, 3, 5}, {0, 2, 300}, {0, 4, 55}, {4, 3, 60}})
	a, b, c, d, e := rooms[0], rooms[1], rooms[2], rooms[3], rooms[4]
	dst := a.peers[d.id]
	if dst.ViaID != b.id || dst.selected.hops != string([]byte{2, 3}) {
		t.Fatal("expected A-B-C-D")
	}
	// The authenticated goodbye arrives before the next membership poll.
	// C must disappear even from a route whose first hop is still B.
	a.seat = directory.Record{ID: a.id, Slot: 1}
	a.book = directory.New(a.id, nil)
	p := a.peers[c.id]
	p.ctx, p.cancel = context.WithCancel(a.ctx)
	if _, err := a.book.Update(directory.Record{ID: p.ID, Seq: 1, Want: p.slot, Body: []byte{1}}); err != nil {
		t.Fatal(err)
	}
	left := 0
	a.opts.OnPeerEvent = func(joined bool, name, ip string) {
		if joined || name != p.Name || !a.mu.TryLock() {
			t.Fatal("unexpected notification or session lock held")
		}
		a.mu.Unlock()
		left++
	}
	link := livePath{room: a, peer: p}
	for range 2 { // Multiple live transports can deliver the same goodbye.
		if err := link.handle([]byte{wire.Bye, 1}); err != nil {
			t.Fatal(err)
		}
	}
	if left != 1 {
		t.Fatalf("got %d departure notifications", left)
	}
	if p.ctx.Err() == nil || a.lan.bySlot[p.slot] != nil {
		t.Fatal("departed neighbor remained addressable")
	}
	if dst.ViaID != e.id || a.routes.tree[dst.slot].Parent != a.peers[e.id].slot {
		t.Fatalf("stale advertisement retained %v", []byte(dst.selected.hops))
	}
	plan := a.planGroup()
	if plan.recipients.Has(c.lan.prefix[3]) || !plan.recipients.Has(dst.slot) {
		t.Fatal("broadcast addressed a departed member or lost the alternative")
	}
}

func TestIndependentStandby(t *testing.T) {
	// The inexpensive second choice A-C-D shares C with A-B-C-D.
	// Keep A-E-D ready so the failure of C cannot take both paths out.
	room := routedRoom(t, [][3]int{{0, 1, 4}, {1, 2, 5}, {2, 3, 9}, {0, 2, 65}, {0, 4, 55}, {4, 3, 65}})
	a, b, c, d, e := room[0], room[1], room[2], room[3], room[4]
	dst := a.peers[d.id]
	if dst.ViaID != b.id || dst.backup.Via != e.id {
		t.Fatalf("non-independent paths %v %v", []byte(dst.selected.hops), []byte(dst.backup.hops))
	}
	// With E gone, C is still useful for a first-hop outage at B.
	a.peers[e.id].Plan = route.Plan{}
	a.reroute(time.Now())
	if dst.ViaID != b.id || dst.backup.Via != c.id {
		t.Fatal("shared standby discarded when no independent path remains")
	}
}
