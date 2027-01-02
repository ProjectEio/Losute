package directory

import (
	"bytes"
	"fmt"
	"testing"
)

func TestRosterPreservesNewLettersOnly(t *testing.T) {
	h := New("b", nil)
	h.Update(Record{ID: "a", Body: []byte{1}, Seq: 1})
	h.Update(Record{ID: "b", Body: []byte{2}, Seq: 1})
	h.storeLetter(meshMail{From: "a", To: "b", Seq: 1, Body: []byte("first")}, "", nil)
	refresh := func(cursor uint64) map[string]Record { return h.snapshot(h.records["b"], cursor, true) }
	start := refresh(0)
	if !bytes.Equal(start["a"].Letter, []byte("first")) {
		t.Fatal("missing initial offer")
	}
	h.Update(Record{ID: "c", Body: []byte{3}, Seq: 1})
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
		h.Update(Record{ID: fmt.Sprintf("%016x", i), Body: []byte("v")})
	}
	req := Record{ID: "0000000000000000", Cursor: h.revision}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(h.Update(req)) != 1 {
			b.Fatal("idle roster")
		}
	}
}
