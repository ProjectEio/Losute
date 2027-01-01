package direct

import (
	"bytes"
	"fmt"
	"testing"
	"time"
)

func TestMeshDeltaRetriesOnlyMissingParts(t *testing.T) {
	const a = "000000000000000a"
	const b = "000000000000000b"
	home, remote := newBook(a, "", nil), newBook(b, "", nil)
	avatar := bytes.Repeat([]byte{42}, 6000)
	home.update(record{ID: a, Seq: 1, Body: []byte{1}, Avatar: avatar, AvatarSet: true})
	var send, recv meshLink
	now := time.Now()
	frames := send.send(home, b, now, syncBudget(false))
	if len(frames) < 3 {
		t.Fatal("expected fragmentation")
	}
	for i := len(frames) - 1; i >= 0; i-- {
		if i == 1 {
			continue
		}
		if !recv.receive(remote, a, frames[i]) {
			t.Fatal("out-of-order delivery rejected")
		}
		if i != 2 {
			send.confirm(frames[i][:11], now)
		}
	}
	if len(remote.records) > 0 || len(send.send(home, b, now, syncBudget(false))) > 0 {
		t.Fatal("partial data committed or premature retry")
	}
	retry := send.send(home, b, now.Add(time.Second), syncBudget(false))
	if len(retry) != 2 {
		t.Fatal("unnecessary retransmits", len(retry))
	}
	for _, f := range retry {
		if !recv.receive(remote, a, f) {
			t.Fatal("retry rejected")
		}
		send.confirm(f[:11], now)
	}
	if !bytes.Equal(remote.records[a].Avatar, avatar) || send.cursor != home.revision {
		t.Fatal("missing picture or confirmation")
	}
	revision := remote.revision
	if !recv.receive(remote, a, frames[0]) || remote.revision != revision {
		t.Fatal("duplicate applied")
	}
	home.update(record{ID: a, Seq: 2, Cursor: home.revision, Body: []byte{2}})
	frames = send.send(home, b, now, syncBudget(false))
	if len(frames) != 1 || !recv.receive(remote, a, frames[0]) || !bytes.Equal(remote.records[a].Avatar, avatar) {
		t.Fatal("name-only delta resent or cleared avatar")
	}
}

func TestConcurrentInvitesResolveSameSlot(t *testing.T) {
	const a = "000000000000000a"
	const b = "000000000000000b"
	first, second := newBook(a, "", nil), newBook(b, "", nil)
	for _, h := range []*hub{first, second} {
		h.update(record{ID: h.self, Seq: 1, Body: []byte{1}, Want: 10})
	}
	x, _ := first.changes(b, 0, nil)
	y, _ := second.changes(a, 0, nil)
	first.applyPage(b, y)
	second.applyPage(a, x)
	for _, h := range []*hub{first, second} {
		if h.records[a].Slot != 10 || h.records[b].Slot != 11 {
			t.Fatal("assignments diverged")
		}
	}
}

func TestMeshInventoryAndACKCredit(t *testing.T) {
	h := newBook("", "", nil)
	for i := range 12 {
		h.update(record{ID: fmt.Sprintf("%016x", i), Seq: 1, Body: []byte{1}, AvatarSet: true, Avatar: bytes.Repeat([]byte{42}, 4096)})
	}
	have := h.inventory()
	known, end := h.changes("new", 0, have)
	if len(known.Cards) != 0 || end != h.revision {
		t.Fatal("known profiles resent")
	}
	h.update(record{ID: "0000000000000001", Seq: 2, Body: []byte{2}, Cursor: h.revision})
	delta, _ := h.changes("new", 0, have)
	if len(delta.Cards) != 1 || delta.Cards[0].Seq != 2 {
		t.Fatal("inventory hid an update")
	}

	var link meshLink
	now := time.Now()
	for _, f := range link.send(h, "new", now, syncBudget(false)) {
		link.confirm(f[:11], now)
	}
	page := link.send(h, "new", now, syncBudget(false))
	if len(page) != meshWindow {
		t.Fatal("initial window size", len(page))
	}
	f := page[0][:11]
	if next := link.confirm(f, now); len(next) == 0 {
		t.Fatal("idle ACK did not release credit")
	}
	if next := link.confirm(f, now); len(next) > 0 {
		t.Fatal("duplicate ACK released credit")
	}
	if syncBudget(true).credit != 0 {
		t.Fatal("active traffic lost priority")
	}
}

func TestCandidatesIndependentOfProfile(t *testing.T) {
	s, err := newSession(t.Context(), Options{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.invite, err = newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	s.signal = signalState{cursor: 1, profile: s.profileRevision}
	const to = "0123456789abcdef"
	s.peers[to] = &peer{pair: s.invite.aead, dirty: 1, paths: map[string]*path{
		"udp4": {local: offer{User: "user", Generation: 1, Candidates: []string{"candidate"}}},
	}}
	pub := s.publication()
	raw, ok := openBinary(s.invite.aead, "offers:"+s.id+to, pub.Mail[to])
	received, decoded := decodeOffers(raw)
	if len(pub.Body) != 0 || !ok || !decoded || received["udp4"].User != "user" {
		t.Fatal("ICE letter missing when profile was unchanged")
	}
}

func TestRouteMailResumesAfterCursorAdvanced(t *testing.T) {
	const (
		a = "000000000000000a"
		b = "000000000000000b"
		c = "000000000000000c"
		d = "000000000000000d"
	)
	h := newBook(a, "", nil)
	for _, id := range []string{a, b, c, d} {
		h.update(record{ID: id, Seq: 1, Body: []byte{1}})
	}
	peers := map[string]*peer{b: {}, c: {}, d: {}}
	peers[b].Plan.Primary = "udp4"
	peers[c].Plan.Primary = "tcp4"
	h.update(record{ID: a, Seq: 2, Cursor: h.revision, Mail: map[string][]byte{d: []byte("offer")}})
	h.routeMail(peers)
	first, cursor := h.changes(b, 0, nil)
	if len(first.Mail) != 0 {
		t.Fatal("flooded unrelated neighbors")
	}
	h.applyPage(b, meshDelta{Mail: []meshMail{{From: d, To: a, Seq: 2, Body: []byte("incoming")}}})
	h.routeMail(peers)
	reply, ack := h.changes(b, cursor, nil)
	if len(reply.Mail) != 1 || reply.Mail[0].Seq != 2 || reply.Mail[0].To != d || string(reply.Mail[0].Body) != "offer" {
		t.Fatalf("lost reverse route %+v", reply.Mail)
	}
	h.routeMail(peers)
	if delta, _ := h.changes(b, ack, nil); len(delta.Mail) > 0 {
		t.Fatal("stable route resent mail")
	}
	if delta, _ := h.changes(c, cursor, nil); len(delta.Mail) > 0 {
		t.Fatal("addressed mail leaked to incidental neighbor")
	}

	peers[b].Plan.Primary = ""
	peers[d].ViaID = c
	h.routeMail(peers)
	if delta, _ := h.changes(c, ack, nil); len(delta.Mail) != 1 || delta.Mail[0].Seq != 2 {
		t.Fatal("letter lost during route change")
	}
}

func TestNoEmptyCandidateLetters(t *testing.T) {
	s, err := newSession(t.Context(), Options{Name: "A"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	s.invite, err = newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	const id = "0123456789abcdef"
	s.peers[id] = &peer{dirty: 1, paths: map[string]*path{"tcp4": {}}}
	if p := s.publication(); len(p.Mail) != 0 || s.peers[id].dirty != 0 {
		t.Fatal("unpublishable candidate was sent")
	}
}
