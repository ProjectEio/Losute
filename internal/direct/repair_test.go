package direct

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/route"
	"losute/pkg/tunnel"
)

func (h *hub) applyPage(from string, d meshDelta) pendingIDs {
	var need pendingIDs
	h.merge(from, d, &need)
	return need
}

func TestRepairExpiredMembership(t *testing.T) {
	const a, b, c = "000000000000000a", "000000000000000b", "000000000000000c"
	home, remote := newBook(a, "", nil), newBook(b, "", nil)
	avatar := bytes.Repeat([]byte{42}, 6000)
	for i, id := range []string{a, b, c} {
		in := record{ID: id, Attached: true, Seq: 1, Body: []byte{1}, AvatarSet: true, Want: byte(i + 1)}
		if id == a {
			in.Avatar = avatar
		}
		home.update(in)
		if id == b {
			remote.update(in)
		}
	}
	home.update(record{ID: a, Cursor: home.revision, Seq: 2, Mail: map[string][]byte{b: []byte("only B"), c: []byte("only C")}})
	var ab, ba meshLink
	now := time.Now()
	transfer := func(src, dst *hub, tx, rx *meshLink) {
		t.Helper()
		frames := tx.send(src, dst.self, now, syncBudget(false))
		if len(frames) == 0 {
			t.Fatal("missing transfer")
		}
		for i := len(frames) - 1; i >= 0; i-- {
			f := frames[i]
			if !rx.receive(dst, src.self, f) {
				t.Fatal("order-dependent transfer")
			}
			tx.confirm(f[:11], now)
		}
	}
	transfer(home, remote, &ab, &ba)
	// Drop a lease, then receive an ordinary heartbeat. A forwarded
	// heartbeat alone must not assign an IP or resurrect the old route.
	remote.remove(a)
	r := home.records[a]
	r.beatAt = time.Time{}
	home.records[a] = r
	home.update(record{ID: a, Cursor: home.revision, Seq: 3})
	transfer(home, remote, &ab, &ba)
	if len(ba.need) != 1 || remote.records[a].ID != "" {
		t.Fatal("missing repair request")
	}
	transfer(remote, home, &ba, &ab)
	if len(ab.reply) != 1 {
		t.Fatal("unrelated records requested")
	}
	cursor := ab.cursor
	home.update(record{ID: c, Seq: 4, Body: []byte{9}, Cursor: home.revision})
	transfer(home, remote, &ab, &ba)
	if ab.cursor != cursor || !bytes.Equal(remote.records[a].Avatar, avatar) || remote.records[a].Slot != 1 {
		t.Fatal("repair skipped a change or lost the lease")
	}
	if string(remote.inbox[b][a].body) != "only B" || remote.inbox[c][a].seq != 0 {
		t.Fatal("addressed offer was lost or sent to the wrong node")
	}
	transfer(home, remote, &ab, &ba)
	if !bytes.Equal(remote.records[c].Body, []byte{9}) || ab.cursor != home.revision {
		t.Fatal("normal stream did not resume")
	}
	remote.remove(a)
	remote.applyPage(c, meshDelta{Left: []string{a}})
	need := remote.applyPage(c, meshDelta{Cards: []record{home.records[a]}, Beats: map[string]uint64{a: 9}})
	if remote.records[a].ID != "" || len(need) != 0 {
		t.Fatal("delayed repair resurrected an explicit departure")
	}
}

func TestRepairPartialAvatar(t *testing.T) {
	const a, b = "000000000000000a", "000000000000000b"
	h := newBook(b, "", nil)
	r := record{ID: a, Order: 1, Slot: 1, Seq: 4, Body: []byte("name")}
	need := h.applyPage(a, meshDelta{Cards: []record{r}})
	if _, ok := need[a]; len(need) != 1 || !ok {
		t.Fatal("did not request complete card")
	}
	seen := h.records[a].seen
	r.Avatar, r.AvatarSet, r.Body = []byte("picture"), true, []byte("wrong")
	h.applyPage(a, meshDelta{Cards: []record{r}})
	cur := h.records[a]
	if string(cur.Avatar) != "picture" || string(cur.Body) != "name" || !cur.seen.Equal(seen) {
		t.Fatal("avatar repair changed the lease or metadata")
	}
}

func TestRepairFullRoomPages(t *testing.T) {
	h := newBook("", "", nil)
	pending := pendingIDs{}
	for i := range maxMembers {
		id := fmt.Sprintf("%016x", i)
		h.update(record{ID: id, Body: []byte{1}, Seq: 1, AvatarSet: true, Avatar: make([]byte, maxAvatarEnvelope)})
		pending.add(id)
	}
	pending.add("excess")
	if len(pending) != maxMembers {
		t.Fatal("request set exceeded capacity")
	}
	n := 0
	for len(pending) > 0 {
		page := h.repair("other", pending)
		if len(page.Cards) == 0 || len(page.encode()) > maxLetter {
			t.Fatal("invalid repair page")
		}
		n += len(page.Cards)
	}
	if n != maxMembers {
		t.Fatal(n)
	}
}

func TestLiveRepairWithoutInvitation(t *testing.T) {
	opts := Options{Name: "A", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	a, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	opts.Name = "B"
	b, err := Join(t.Context(), opts, a.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	ready := func(s, other *Session) bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		p := s.peers[other.id]
		if s.book == nil || p == nil || p.absent || p.Plan.Primary == "" {
			return false
		}
		p.mesh.mu.Lock()
		defer p.mesh.mu.Unlock()
		return p.mesh.cursor > 0
	}
	waitFor(t, func() bool { return ready(a, b) && ready(b, a) })
	a.mu.Lock()
	a.stopInvite()
	a.mu.Unlock()
	// Inject expiry on both replicas while keeping the live sockets.
	// The peer is temporarily unschedulable just as during a probe timeout.
	for _, s := range []*Session{a, b} {
		s.mu.Lock()
		h := s.book
		h.mu.Lock()
		for id, p := range s.peers {
			h.remove(id)
			p.paths["udp4"].sample.Up = false
			s.choose(p)
		}
		h.mu.Unlock()
		s.prune(s.seat, nil, nil)
		if len(s.peers) != 1 {
			s.mu.Unlock()
			t.Fatal("last socket closed during outage")
		}
		s.mu.Unlock()
		s.wake.send()
	}
	waitFor(t, func() bool { return ready(a, b) && ready(b, a) })
	if err := a.SendMessage(b.id, "after lease expiry"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) == 1 })
}

func TestMembershipEventIdentity(t *testing.T) {
	s := &Session{ctx: t.Context(), peers: make(map[string]*peer)}
	s.lan.prefix = [4]byte{10, 0, 42, 0}
	s.opts.OnPeerEvent = func(bool, string, string) { t.Fatal("callback under the membership lock") }
	self := record{Slot: 1}
	syncPeer := func(id, name string, slot byte) []peerEvent {
		return s.reconcile(self, map[string]member{id: {hello: hello{Name: name}, slot: slot}}, true)
	}
	if events := syncPeer("a", "first", 2); len(events) != 0 {
		t.Fatal("announced existing member", events)
	}
	s.seat = self
	if events := syncPeer("a", "renamed", 3); len(events) != 0 {
		t.Fatal("profile or address change counted as a join", events)
	}
	events := syncPeer("b", "new", 3)
	if len(events) != 2 || events[0] != (peerEvent{name: "renamed", ip: "10.0.42.3"}) ||
		events[1] != (peerEvent{joined: true, name: "new", ip: "10.0.42.3"}) {
		t.Fatal("wrong events for a reused address", events)
	}
	s.opts.OnPeerEvent = nil
	if events := syncPeer("c", "silent", 3); len(events) != 0 {
		t.Fatal("built events without a listener", events)
	}
}

func TestMeshDepartureRetiresLiveTransport(t *testing.T) {
	for _, expired := range []bool{false, true} {
		const a, b, c = "000000000000000a", "000000000000000b", "000000000000000c"
		self := record{ID: a, Slot: 1}
		book := newBook(a, "", nil)
		book.update(record{ID: b, Seq: 1, Body: []byte("peer"), Want: 2})
		p := &peer{slot: 2, PeerView: PeerView{ID: b}, paths: map[string]*path{"udp4": {out: make(chan route.Packet)}}}
		p.ctx, p.cancel = context.WithCancel(t.Context())
		t.Cleanup(p.cancel)
		s := &Session{id: a, book: book, peers: map[string]*peer{b: p}}
		s.indexRoom(self)
		if expired {
			book.remove(b)
			s.prune(self, nil, nil)
			if !p.absent || p.ctx.Err() != nil {
				t.Fatal("expired lease destroyed the last socket")
			}
		}
		book.applyPage(c, meshDelta{Left: []string{b}})
		var stale map[string]member
		if !expired {
			stale = map[string]member{b: {slot: 2}}
		}
		s.reconcile(self, stale, !expired)
		if p.ctx.Err() == nil || s.peers[b] != nil || s.lan.bySlot[2] != nil {
			t.Fatalf("stale socket or IP after mesh departure, expired=%t", expired)
		}
	}
}

func TestRepairWhenOffersArriveBeforeCards(t *testing.T) {
	const a, b, c, d, e, f = "000000000000000a", "000000000000000b", "000000000000000c", "000000000000000d", "000000000000000e", "000000000000000f"
	for _, lost := range [][]string{{c}, {d}, {c, d}} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			home, via := newBook(a, "", nil), newBook(b, "", nil)
			for _, id := range []string{a, b, c, d, e, f} {
				r := record{ID: id, Seq: 1, Body: []byte{1}, AvatarSet: true}
				home.update(r)
				via.update(r)
			}
			for _, id := range lost {
				via.remove(id)
			}
			home.routes[d], home.routes[e], home.routes[f] = b, b, e
			cursor := home.revision
			home.update(record{ID: c, Cursor: cursor, Seq: 2, Mail: map[string][]byte{
				b: []byte("local"), d: []byte("transit"), f: []byte("unrelated hop"),
			}})
			home.update(record{ID: a, Cursor: cursor, Seq: 2, Mail: map[string][]byte{e: []byte("unrelated pair")}})
			page, ack := home.changes(b, cursor, nil)
			if len(page.Mail) != 3 || len(page.Cards) != 0 {
				t.Fatal("expected only addressed offers", page)
			}
			pending := via.applyPage(a, page)
			if len(pending) != len(lost) || via.inbox[d][c].seq != 0 {
				t.Fatal("did not isolate unknown offers", pending)
			}
			repair := home.repair(b, pending)
			if len(repair.Cards) != len(lost) || len(pending) != 0 {
				t.Fatal("wrong repair scope")
			}
			via.applyPage(a, repair)
			replay, end := home.changes(b, ack, nil)
			if len(replay.Mail) != 1 || replay.Mail[0].To != d || replay.Mail[0].Seq != 2 {
				t.Fatal("unexpected transit replay", replay.Mail)
			}
			if need := via.applyPage(a, replay); len(need) != 0 || string(via.inbox[d][c].body) != "transit" || string(via.inbox[b][c].body) != "local" {
				t.Fatal("repair lost offers", need)
			}
			if again, _ := home.changes(b, end, nil); len(again.Mail) != 0 {
				t.Fatal("replayed offers after convergence")
			}
			via.forget(c)
			if need := via.applyPage(a, page); len(need) != 0 || via.inbox[d][c].seq != 0 {
				t.Fatal("resurrected a departed origin")
			}
		})
	}
}
