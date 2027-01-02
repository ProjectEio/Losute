package directory

import (
	"bytes"
	"fmt"
	"testing"
	"time"

	"losute/internal/direct/wire"
)

func (h *Book) applyPage(from string, d meshDelta) pendingIDs {
	var need pendingIDs
	h.merge(from, d, &need)
	return need
}

func TestRepairExpiredMembership(t *testing.T) {
	const a, b, c = "000000000000000a", "000000000000000b", "000000000000000c"
	home, remote := New(a, nil), New(b, nil)
	avatar := bytes.Repeat([]byte{42}, 6000)
	for i, id := range []string{a, b, c} {
		in := Record{ID: id, Attached: true, Seq: 1, Body: []byte{1}, AvatarSet: true, Want: byte(i + 1)}
		if id == a {
			in.Avatar = avatar
		}
		mustUpdate(t, home, in)
		if id == b {
			mustUpdate(t, remote, in)
		}
	}
	mustUpdate(t, home, Record{ID: a, Cursor: home.revision, Seq: 2, Mail: map[string][]byte{b: []byte("only B"), c: []byte("only C")}})
	var ab, ba Link
	now := time.Now()
	transfer := func(src, dst *Book, tx, rx *Link) {
		t.Helper()
		frames := tx.Send(src, dst.self, now, false)
		if len(frames) == 0 {
			t.Fatal("missing transfer")
		}
		for i := len(frames) - 1; i >= 0; i-- {
			f := frames[i]
			if !rx.Receive(dst, src.self, f) {
				t.Fatal("order-dependent transfer")
			}
			tx.Confirm(wire.AckSync(bytes.Clone(f)), now)
		}
	}
	transfer(home, remote, &ab, &ba)
	// Drop a lease, then receive an ordinary heartbeat. A forwarded
	// heartbeat alone must not assign an IP or resurrect the old route.
	remote.remove(a)
	r := home.records[a]
	r.beatAt = time.Time{}
	home.records[a] = r
	mustUpdate(t, home, Record{ID: a, Cursor: home.revision, Seq: 3})
	transfer(home, remote, &ab, &ba)
	if len(ba.need) != 1 || remote.records[a].ID != "" {
		t.Fatal("missing repair request")
	}
	transfer(remote, home, &ba, &ab)
	if len(ab.reply) != 1 {
		t.Fatal("unrelated records requested")
	}
	cursor := ab.cursor
	mustUpdate(t, home, Record{ID: c, Seq: 4, Body: []byte{9}, Cursor: home.revision})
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
	need := remote.applyPage(c, meshDelta{Cards: []Record{home.records[a]}, Beats: map[string]uint64{a: 9}})
	if remote.records[a].ID != "" || len(need) != 0 {
		t.Fatal("delayed repair resurrected an explicit departure")
	}
}

func TestRepairPartialAvatar(t *testing.T) {
	const a, b = "000000000000000a", "000000000000000b"
	h := New(b, nil)
	r := Record{ID: a, Order: 1, Slot: 1, Seq: 4, Body: []byte("name")}
	need := h.applyPage(a, meshDelta{Cards: []Record{r}})
	if _, ok := need[a]; len(need) != 1 || !ok {
		t.Fatal("did not request complete card")
	}
	seen := h.records[a].seen
	r.Avatar, r.AvatarSet, r.Body = []byte("picture"), true, []byte("wrong")
	h.applyPage(a, meshDelta{Cards: []Record{r}})
	cur := h.records[a]
	if string(cur.Avatar) != "picture" || string(cur.Body) != "name" || !cur.seen.Equal(seen) {
		t.Fatal("avatar repair changed the lease or metadata")
	}
}

func TestRepairFullRoomPages(t *testing.T) {
	h := New("", nil)
	pending := pendingIDs{}
	for i := range maxMembers {
		id := fmt.Sprintf("%016x", i)
		mustUpdate(t, h, Record{ID: id, Body: []byte{1}, Seq: 1, AvatarSet: true, Avatar: make([]byte, MaxAvatarEnvelope)})
		pending.add(id)
	}
	pending.add("excess")
	if len(pending) != maxMembers {
		t.Fatal("request set exceeded capacity")
	}
	n := 0
	for len(pending) > 0 {
		page := h.repair("other", pending)
		if len(page.Cards) == 0 || len(page.encode()) > MaxLetter {
			t.Fatal("invalid repair page")
		}
		n += len(page.Cards)
	}
	if n != maxMembers {
		t.Fatal(n)
	}
}

func TestRepairWhenOffersArriveBeforeCards(t *testing.T) {
	const a, b, c, d, e, f = "000000000000000a", "000000000000000b", "000000000000000c", "000000000000000d", "000000000000000e", "000000000000000f"
	for _, lost := range [][]string{{c}, {d}, {c, d}} {
		t.Run(fmt.Sprint(lost), func(t *testing.T) {
			home, via := New(a, nil), New(b, nil)
			for _, id := range []string{a, b, c, d, e, f} {
				r := Record{ID: id, Seq: 1, Body: []byte{1}, AvatarSet: true}
				mustUpdate(t, home, r)
				mustUpdate(t, via, r)
			}
			for _, id := range lost {
				via.remove(id)
			}
			home.routes[d], home.routes[e], home.routes[f] = b, b, e
			cursor := home.revision
			mustUpdate(t, home, Record{ID: c, Cursor: cursor, Seq: 2, Mail: map[string][]byte{
				b: []byte("local"), d: []byte("transit"), f: []byte("unrelated hop"),
			}})
			mustUpdate(t, home, Record{ID: a, Cursor: cursor, Seq: 2, Mail: map[string][]byte{e: []byte("unrelated pair")}})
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
