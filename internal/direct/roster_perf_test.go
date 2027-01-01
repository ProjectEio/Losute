package direct

import (
	"bytes"
	"fmt"
	"testing"
)

func TestRosterPreservesNewLettersOnly(t *testing.T) {
	h := newBook("b", "", nil)
	h.update(record{ID: "a", Body: []byte{1}, Seq: 1})
	h.update(record{ID: "b", Body: []byte{2}, Seq: 1})
	h.storeLetter(meshMail{From: "a", To: "b", Seq: 1, Body: []byte("first")}, "", nil)
	refresh := func(cursor uint64) map[string]record { return h.snapshot(h.records["b"], cursor, true) }
	start := refresh(0)
	if !bytes.Equal(start["a"].Letter, []byte("first")) {
		t.Fatal("missing initial offer")
	}
	h.update(record{ID: "c", Body: []byte{3}, Seq: 1})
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

// Repeated full rosters are common during a join burst. Measure snapshot
// creation and decoding together with one already applied offer per peer.
func BenchmarkRoomRefresh(b *testing.B) {
	for _, n := range []int{2, 12, 25, 50} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			session := func() *Session {
				s, err := newSession(b.Context(), Options{Name: "member", LoopbackOnly: true})
				if err != nil {
					b.Fatal(err)
				}
				b.Cleanup(s.Close)
				return s
			}
			s := session()
			var err error
			s.invite, err = newInvitation(false)
			if err != nil {
				b.Fatal(err)
			}
			h := newBook(s.id, "", nil)
			h.update(s.publication().record)
			for i := 1; i < n; i++ {
				other := session()
				other.invite = s.invite
				other.lan.view.MAC = roomMAC(s.invite.secret, other.opts.Identity)
				r := other.publication().record
				h.update(r)
				pair := other.derivePair(s.id, s.private.PublicKey().Bytes(), s.invite.secret)
				payload := encodeOffers(map[string]offer{"udp4": {User: "member", Generation: 1, Password: "member-password-0123456789", Complete: true}})
				h.storeLetter(meshMail{From: r.ID, To: s.id, Seq: 1, Body: sealBinary(pair, "offers:"+r.ID+s.id, payload)}, "", nil)
			}
			pub := publication{invite: s.invite}
			self := h.records[s.id]
			_, ms, err := s.decodeMembership(pub, h.snapshot(self, 0, true))
			if err != nil || len(ms) != n-1 {
				b.Fatal(err, len(ms))
			}
			for id, m := range ms {
				s.addPeer(id, m).updateMember(m)
			}
			cursor := h.revision
			h.roster = cursor + 1
			h.revision++
			b.ReportAllocs()
			for b.Loop() {
				_, members, err := s.decodeMembership(pub, h.snapshot(self, cursor, true))
				if err != nil || len(members) != n-1 {
					b.Fatal(err, len(members))
				}
			}
		})
	}
}

func TestRepeatedProfileStillAcceptsChanges(t *testing.T) {
	s := testSession(t, Options{Name: "local", LoopbackOnly: true})
	other := testSession(t, Options{Name: "remote", LoopbackOnly: true})
	invite, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	s.invite, other.invite = invite, invite
	other.lan.view.MAC = roomMAC(invite.secret, other.opts.Identity)
	r := other.publication().record
	r.Slot, r.Order = 2, 1
	m, ok := s.decodeMember(invite, r)
	if !ok {
		t.Fatal("missing initial card")
	}
	s.addPeer(r.ID, m).updateMember(m)
	// A fresh offer can accompany a byte-identical card from another replica.
	r.Body = bytes.Clone(r.Body)
	payload := encodeOffers(map[string]offer{"udp4": {User: "remote", Generation: 2, Password: "member-password-0123456789", Complete: true}})
	r.Letter = sealBinary(m.pair, "offers:"+r.ID+s.id, payload)
	if updated, ok := s.decodeMember(invite, r); !ok || updated.Name != "remote" || updated.offers["udp4"].Generation != 2 {
		t.Fatal("cached card hid the new letter")
	}
	unrelated, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := s.decodeMember(unrelated, r); ok {
		t.Fatal("accepted a card from another room")
	}
	r.Body[0] ^= 1
	if _, ok := s.decodeMember(invite, r); ok {
		t.Fatal("accepted a changed, invalid card")
	}
	other.opts.Name = "renamed"
	r.Body = other.publication().Body
	if updated, ok := s.decodeMember(invite, r); !ok || updated.Name != "renamed" {
		t.Fatal("name update was skipped")
	}
}
