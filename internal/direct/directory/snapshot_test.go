package directory

import (
	"bytes"
	"errors"
	"fmt"
	"testing"
)

func mustUpdate(t testing.TB, book *Book, rec Record) map[string]Record {
	t.Helper()
	records, err := book.Update(rec)
	if err != nil {
		t.Fatal(err)
	}
	return records
}

func TestDirectory254(t *testing.T) {
	h := New("", nil)
	ids := [maxMembers]string{}
	used := [256]bool{}
	var all map[string]Record
	for i := range ids {
		id := fmt.Sprintf("%016x", i)
		ids[i] = id
		all = mustUpdate(t, h, Record{ID: id, Body: []byte("a"), Want: 254})
		seat := all[id].Slot
		if seat == 0 || seat == 255 || used[seat] || !all[id].Full {
			t.Fatal("conflicting lease", seat)
		}
		used[seat] = true
	}
	if _, err := h.Update(Record{ID: "new", Body: []byte{1}}); !errors.Is(err, ErrFull) {
		t.Fatal("room overflow")
	}
	a, b, c := ids[0], ids[1], ids[2]
	cursor := all[ids[maxMembers-1]].Cursor
	send := Record{ID: a, Seq: 2, Cursor: cursor, Mail: map[string][]byte{b: []byte("private")}}
	if len(mustUpdate(t, h, send)) != 1 {
		t.Fatal("unexpected reply to sender")
	}
	poll := func(id string) map[string]Record {
		return mustUpdate(t, h, Record{ID: id, Cursor: cursor})
	}
	if x := poll(c); len(x) != 1 || x[c].Full {
		t.Fatal("unrelated ICE update")
	}
	got := poll(b)
	if len(got) != 2 || string(got[a].Letter) != "private" {
		t.Fatal("missing addressed letter")
	}
	cursor = got[b].Cursor
	idle := EncodeResponse(poll(b))
	if len(idle) > 32 {
		t.Fatalf("idle reply too large: %d bytes", len(idle))
	}
	mustUpdate(t, h, Record{ID: b})
	if _, err := h.Update(Record{ID: b, Cursor: cursor}); !errors.Is(err, ErrExpired) {
		t.Fatal("resurrected stale lease")
	}
	latest := mustUpdate(t, h, Record{ID: b, Body: []byte("new"), Want: all[b].Slot})
	if latest[b].Slot != all[b].Slot || latest[a].Letter != nil {
		t.Fatal("dirty seat reuse")
	}
	t.Logf("254 members, idle reply %d bytes", len(idle))
}

func TestSignalSnapshotsRemainIndependent(t *testing.T) {
	h := New("", nil)
	mustUpdate(t, h, Record{ID: "A", Body: []byte("a")})
	first := mustUpdate(t, h, Record{ID: "B", Body: []byte("observer")})
	mustUpdate(t, h, Record{ID: "A", Body: []byte("b")})
	next := mustUpdate(t, h, Record{ID: "B", Cursor: first["B"].Cursor})
	for i := 2; i < maxMembers; i++ {
		id := fmt.Sprintf("node-%d", i)
		mustUpdate(t, h, Record{ID: id, Body: []byte(id)})
	}
	if _, err := h.Update(Record{ID: "overflow", Body: []byte("e")}); !errors.Is(err, ErrFull) {
		t.Fatal("room limit lost")
	}
	mustUpdate(t, h, Record{ID: "A"})
	if len(first) != 2 || string(first["A"].Body) != "a" || len(next) != 2 || string(next["A"].Body) != "b" {
		t.Fatal("later heartbeats modified an in-flight response")
	}
}

func TestAvatarDelta(t *testing.T) {
	h := New("", nil)
	join := func(id string) Record {
		return Record{ID: id, Body: []byte{1}, Seq: 1, AvatarSet: true, Avatar: []byte{2}}
	}
	mustUpdate(t, h, join("a"))
	b := mustUpdate(t, h, join("b"))
	if len(b["a"].Avatar) == 0 {
		t.Fatal("missing initial avatar")
	}
	mustUpdate(t, h, join("c"))
	renew := Record{ID: "b", Seq: 2, Cursor: b["b"].Cursor}
	changes := mustUpdate(t, h, renew)
	if !changes["b"].Full || changes["a"].Avatar != nil || len(changes["c"].Avatar) == 0 {
		t.Fatal("roster resent a known avatar or omitted the new one")
	}
	renew.Avatar = []byte{3}
	if renew.ValidRequest() {
		t.Fatal("renewal changed avatar")
	}
	large := join("d")
	large.Avatar = make([]byte, MaxAvatarEnvelope+1)
	if large.ValidRequest() {
		t.Fatal("oversize picture accepted")
	}
}

func TestRosterPreservesNewLettersOnly(t *testing.T) {
	h := New("b", nil)
	mustUpdate(t, h, Record{ID: "a", Body: []byte{1}, Seq: 1})
	mustUpdate(t, h, Record{ID: "b", Body: []byte{2}, Seq: 1})
	h.storeLetter(meshMail{From: "a", To: "b", Seq: 1, Body: []byte("first")}, "", nil)
	refresh := func(cursor uint64) map[string]Record { return h.snapshot(h.records["b"], cursor, true) }
	start := refresh(0)
	if !bytes.Equal(start["a"].Letter, []byte("first")) {
		t.Fatal("missing initial offer")
	}
	mustUpdate(t, h, Record{ID: "c", Body: []byte{3}, Seq: 1})
	full := refresh(start["b"].Cursor)
	if !full["b"].Full || len(full["a"].Body) == 0 || len(full["a"].Letter) != 0 {
		t.Fatal("membership alone replayed a consumed offer")
	}
	h.storeLetter(meshMail{From: "a", To: "b", Seq: 2, Body: []byte("next")}, "", nil)
	for _, cursor := range []uint64{0, start["b"].Cursor, full["b"].Cursor, h.revision + 1} {
		if !bytes.Equal(refresh(cursor)["a"].Letter, []byte("next")) {
			t.Fatalf("new offer missing, cursor=%d", cursor)
		}
	}
}

func BenchmarkRenew254(b *testing.B) {
	h := New("", nil)
	for i := range maxMembers {
		mustUpdate(b, h, Record{ID: fmt.Sprintf("%016x", i), Body: []byte("v")})
	}
	req := Record{ID: "0000000000000000", Cursor: h.revision}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if records, err := h.Update(req); err != nil || len(records) != 1 {
			b.Fatal("idle roster")
		}
	}
}
