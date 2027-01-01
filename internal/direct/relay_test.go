package direct

import (
	"encoding/binary"
	"losute/internal/direct/wire"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/pkg/route"
	"losute/pkg/tunnel"
)

func TestMemberRelayCrossTransport(t *testing.T) {
	mid, err := Host(t.Context(), Options{Name: "B", LoopbackOnly: true}, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer mid.Close()
	left := startNode(t, mid.Status().Code, "A", true, ice.NetworkTypeUDP4)
	right := startNode(t, mid.Status().Code, "C", true, ice.NetworkTypeTCP4)
	a, c := left.Session, right.Session
	view := func(src, dst *Session) PeerView {
		for _, p := range src.Status().Peers {
			if p.ID == dst.id {
				return p
			}
		}
		return PeerView{}
	}
	ready := func() bool { return view(a, c).ViaID == mid.id && view(c, a).ViaID == mid.id }
	waitFor(t, ready)
	if view(a, c).Plan.Primary != "" || view(a, mid).Plan.Primary != "udp4" || view(c, mid).Plan.Primary != "tcp4" {
		t.Fatal("expected UDP to TCP through B only")
	}
	// Send only to C, not a broadcast to B.
	a.mu.Lock()
	err = a.send(a.peers[c.id], []byte("\x01via B"))
	a.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(c.Status().Messages) > 0 })
	msg := c.Status().Messages[0]
	if msg.From != "A" || msg.Text != "via B" || len(mid.Status().Messages) != 0 {
		t.Fatal("wrong application recipient")
	}
	payload := make([]byte, maxUDP)
	payload[0], payload[len(payload)-1] = 3, 5
	checkDatagram(t, right, left, payload)
	if mid.Status().Forwarded != 2 || mid.Status().ForwardBytes == 0 || view(a, c).RelayedReceived != 1 {
		t.Fatal("relay counters")
	}
	checkDatagram(t, left, right, []byte("return"))
	if mid.Status().Forwarded != 3 || view(c, a).RelayedReceived != 2 {
		t.Fatal("reverse relay did not preserve sender identity")
	}
}

func TestRelayBounds(t *testing.T) {
	now := time.Unix(100, 0)
	var w replayWindow
	if w.accept(0) || !w.accept(100) || w.accept(100) || !w.accept(99) || w.accept(30) {
		t.Fatal("replay window")
	}
	var bucket route.RelayBudget
	if !bucket.Take(now, 4096, 8) || bucket.Take(now, 100, 8) || !bucket.Take(now.Add(time.Second), 1000, 8) {
		t.Fatal("rate limit")
	}
	s := Session{}
	p := &peer{}
	a := &p.advert
	s.readLinks(p, binary.BigEndian.AppendUint64([]byte{0, 0, 0, 0, 0, 0, 0, 2, wire.RetainTable}, 1), now)
	s.readLinks(p, binary.BigEndian.AppendUint64([]byte{0, 0, 0, 0, 0, 0, 0, 1, wire.RetainTable}, 2), now.Add(time.Second))
	if a.seq != 2 || a.at != now || a.expected != 1 {
		t.Fatal("stale advertisement")
	}
	s.readLinks(p, []byte{0, 0, 0, 0, 0, 0, 0, 3, 0, 0}, now)
	if a.seq != 2 {
		t.Fatal("malformed advertisement accepted")
	}
}

func TestForwardingEnvelope(t *testing.T) {
	makeMember := func(name string) *Session {
		x, err := newSession(t.Context(), Options{Name: name})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(x.Close)
		return x
	}
	a, b, c := makeMember("A"), makeMember("B"), makeMember("C")
	now := time.Now()
	attach := func(remote *Session) *peer {
		p := &peer{PeerView: PeerView{ID: remote.id}, pair: c.derivePair(remote.id, remote.private.PublicKey().Bytes(), c.invite.secret), advert: announcement{at: now}}
		c.peers[p.ID] = p
		return p
	}
	origin, via := attach(a), attach(b)
	c.lan.prefix[3] = 3
	origin.slot, via.slot = 1, 2
	c.lan.bySlot[1], c.lan.bySlot[2] = origin, via
	key := a.derivePair(c.id, c.private.PublicKey().Bytes(), a.invite.secret)
	if key == nil || a.derivePair(b.id, c.private.PublicKey().Bytes(), a.invite.secret) != nil {
		t.Fatal("pair key identity")
	}
	delivery := func(seq uint64, kind byte) []byte {
		data := binary.BigEndian.AppendUint64(nil, seq)
		header := []byte{relayEnvelope, 2, 3, 1, 2, 3}
		return key.Seal(header, nil, append(data, kind, 7), a.relayFrames.context(header))
	}
	valid := delivery(1, 1)
	bad := delivery(2, 0)
	bad[len(bad)-1] ^= 1
	for _, frame := range [][]byte{nil, {relayEnvelope}, bad, delivery(3, relayEnvelope), delivery(4, groupDelivery)} {
		if got, _ := c.unwrap(via, frame, now); got != nil {
			t.Fatal("invalid or nested envelope accepted")
		}
	}
	if got, body := c.unwrap(via, append([]byte(nil), valid...), now); got != origin || len(body) != 2 || body[1] != 7 {
		t.Fatal("lost original sender")
	}
	if got, _ := c.unwrap(via, valid, now); got != nil {
		t.Fatal("duplicate delivery")
	}
	via.Plan = route.Plan{Primary: "udp4", Paths: []route.Sample{{Name: "udp4", RTT: 12}}}
	via.advert.tableAt = now
	leg := route.Leg{Cost: 20, RTT: 15}
	via.advert.paths = []learnedPath{{origin, route.Vector{Hops: "\x02", Leg: leg, Edge: route.Branch{Leg: leg}}}}
	c.reroute(now)
	if origin.ViaID != via.ID {
		t.Fatal("missing candidate")
	}
	c.reroute(now.Add(routeTTL + 1))
	if origin.ViaID != "" {
		t.Fatal("expired candidate")
	}
}
