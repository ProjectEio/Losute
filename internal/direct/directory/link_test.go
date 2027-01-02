package directory

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"losute/internal/direct/wire"
)

func TestMeshDeltaRetriesOnlyMissingParts(t *testing.T) {
	const a = "000000000000000a"
	const b = "000000000000000b"
	home, remote := New(a, nil), New(b, nil)
	avatar := bytes.Repeat([]byte{42}, 6000)
	mustUpdate(t, home, Record{ID: a, Seq: 1, Body: []byte{1}, Avatar: avatar, AvatarSet: true})
	var send, recv Link
	now := time.Now()
	frames := send.Send(home, b, now, false)
	if len(frames) < 3 {
		t.Fatal("expected fragmentation")
	}
	for i := len(frames) - 1; i >= 0; i-- {
		if i == 1 {
			continue
		}
		if !recv.Receive(remote, a, frames[i]) {
			t.Fatal("out-of-order delivery rejected")
		}
		if i != 2 {
			send.Confirm(wire.AckSync(bytes.Clone(frames[i])), now)
		}
	}
	if len(remote.records) > 0 || len(send.Send(home, b, now, false)) > 0 {
		t.Fatal("partial data committed or premature retry")
	}
	retry := send.Send(home, b, now.Add(time.Second), false)
	if len(retry) != 2 {
		t.Fatal("unnecessary retransmits", len(retry))
	}
	for _, f := range retry {
		if !recv.Receive(remote, a, f) {
			t.Fatal("retry rejected")
		}
		send.Confirm(wire.AckSync(bytes.Clone(f)), now)
	}
	if !bytes.Equal(remote.records[a].Avatar, avatar) || send.cursor != home.revision {
		t.Fatal("missing picture or confirmation")
	}
	revision := remote.revision
	if !recv.Receive(remote, a, frames[0]) || remote.revision != revision {
		t.Fatal("duplicate applied")
	}
	mustUpdate(t, home, Record{ID: a, Seq: 2, Cursor: home.revision, Body: []byte{2}})
	frames = send.Send(home, b, now, false)
	if len(frames) != 1 || !recv.Receive(remote, a, frames[0]) || !bytes.Equal(remote.records[a].Avatar, avatar) {
		t.Fatal("name-only delta resent or cleared avatar")
	}
}

func TestConcurrentInvitesResolveSameSlot(t *testing.T) {
	const a = "000000000000000a"
	const b = "000000000000000b"
	first, second := New(a, nil), New(b, nil)
	for _, h := range []*Book{first, second} {
		mustUpdate(t, h, Record{ID: h.self, Seq: 1, Body: []byte{1}, Want: 10})
	}
	x, _ := first.changes(b, 0, nil)
	y, _ := second.changes(a, 0, nil)
	first.applyPage(b, y)
	second.applyPage(a, x)
	for _, h := range []*Book{first, second} {
		if h.records[a].Slot != 10 || h.records[b].Slot != 11 {
			t.Fatal("assignments diverged")
		}
	}
}

func TestMeshInventoryAndACKCredit(t *testing.T) {
	h := New("", nil)
	for i := range 12 {
		mustUpdate(t, h, Record{ID: fmt.Sprintf("%016x", i), Seq: 1, Body: []byte{1}, AvatarSet: true, Avatar: bytes.Repeat([]byte{42}, 4096)})
	}
	have := h.inventory()
	known, end := h.changes("new", 0, have)
	if len(known.Cards) != 0 || end != h.revision {
		t.Fatal("known profiles resent")
	}
	mustUpdate(t, h, Record{ID: "0000000000000001", Seq: 2, Body: []byte{2}, Cursor: h.revision})
	delta, _ := h.changes("new", 0, have)
	if len(delta.Cards) != 1 || delta.Cards[0].Seq != 2 {
		t.Fatal("inventory hid an update")
	}

	var link Link
	now := time.Now()
	for _, f := range link.Send(h, "new", now, false) {
		link.Confirm(wire.AckSync(bytes.Clone(f)), now)
	}
	page := link.Send(h, "new", now, false)
	if len(page) != meshWindow {
		t.Fatal("initial window size", len(page))
	}
	f := wire.AckSync(bytes.Clone(page[0]))
	if next := link.Confirm(f, now); len(next) == 0 {
		t.Fatal("idle ACK did not release credit")
	}
	if next := link.Confirm(f, now); len(next) > 0 {
		t.Fatal("duplicate ACK released credit")
	}
	if syncBudget(true).credit != 0 {
		t.Fatal("active traffic lost priority")
	}
}

func TestRouteMailResumesAfterCursorAdvanced(t *testing.T) {
	const (
		a = "000000000000000a"
		b = "000000000000000b"
		c = "000000000000000c"
		d = "000000000000000d"
	)
	h := New(a, nil)
	for _, id := range []string{a, b, c, d} {
		mustUpdate(t, h, Record{ID: id, Seq: 1, Body: []byte{1}})
	}
	routes := map[string]string{b: b, c: c, d: ""}
	lookup := func(id string) (string, bool) { hop, ok := routes[id]; return hop, ok }
	mustUpdate(t, h, Record{ID: a, Seq: 2, Cursor: h.revision, Mail: map[string][]byte{d: []byte("offer")}})
	h.RouteMail(lookup)
	first, cursor := h.changes(b, 0, nil)
	if len(first.Mail) != 0 {
		t.Fatal("flooded unrelated neighbors")
	}
	h.applyPage(b, meshDelta{Mail: []meshMail{{From: d, To: a, Seq: 2, Body: []byte("incoming")}}})
	h.RouteMail(lookup)
	reply, ack := h.changes(b, cursor, nil)
	if len(reply.Mail) != 1 || reply.Mail[0].Seq != 2 || reply.Mail[0].To != d || string(reply.Mail[0].Body) != "offer" {
		t.Fatalf("lost reverse route %+v", reply.Mail)
	}
	h.RouteMail(lookup)
	if delta, _ := h.changes(b, ack, nil); len(delta.Mail) > 0 {
		t.Fatal("stable route resent mail")
	}
	if delta, _ := h.changes(c, cursor, nil); len(delta.Mail) > 0 {
		t.Fatal("addressed mail leaked to incidental neighbor")
	}

	routes[b] = ""
	routes[d] = c
	h.RouteMail(lookup)
	if delta, _ := h.changes(c, ack, nil); len(delta.Mail) != 1 || delta.Mail[0].Seq != 2 {
		t.Fatal("letter lost during route change")
	}
}
