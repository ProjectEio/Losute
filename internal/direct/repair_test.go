package direct

import (
	"context"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
	"losute/pkg/route"
	"losute/pkg/tunnel"
)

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
		return p.mesh.Cursor() > 0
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
		h.Expire(time.Now().Add(2 * directory.Lease))
		for _, p := range s.peers {
			p.paths["udp4"].sample.Up = false
			s.choose(p)
		}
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
	self := directory.Record{Slot: 1}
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
		const a, b = "000000000000000a", "000000000000000b"
		self := directory.Record{ID: a, Slot: 1}
		book := directory.New(a, nil)
		if _, err := book.Update(directory.Record{ID: b, Seq: 1, Body: []byte("peer"), Want: 2}); err != nil {
			t.Fatal(err)
		}
		p := &peer{slot: 2, PeerView: PeerView{ID: b}, paths: map[string]*path{"udp4": {out: make(chan route.Packet)}}}
		p.ctx, p.cancel = context.WithCancel(t.Context())
		t.Cleanup(p.cancel)
		s := &Session{id: a, book: book, peers: map[string]*peer{b: p}}
		s.indexRoom(self)
		if expired {
			book.Expire(time.Now().Add(2 * directory.Lease))
			s.prune(self, nil, nil)
			if !p.absent || p.ctx.Err() != nil {
				t.Fatal("expired lease destroyed the last socket")
			}
		}
		book.Depart(b)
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
