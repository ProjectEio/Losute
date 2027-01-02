package direct

import (
	"bytes"
	"fmt"
	"testing"

	"losute/internal/direct/directory"
)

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
			h := directory.New(s.id, nil)
			publish := func(rec directory.Record) map[string]directory.Record {
				records, err := h.Update(rec)
				if err != nil {
					b.Fatal(err)
				}
				return records
			}
			registration := s.publication().Record
			publish(registration)
			for i := 1; i < n; i++ {
				other := session()
				other.invite = s.invite
				other.lan.view.MAC = roomMAC(s.invite.secret, other.opts.Identity)
				r := other.publication().Record
				pair := other.derivePair(s.id, s.private.PublicKey().Bytes(), s.invite.secret)
				payload := encodeOffers(map[string]offer{"udp4": {User: "member", Generation: 1, Password: "member-password-0123456789", Complete: true}})
				r.Mail = map[string][]byte{s.id: sealBinary(pair, "offers:"+r.ID+s.id, payload)}
				publish(r)
			}
			pub := publication{invite: s.invite}
			seat, ms, err := s.decodeMembership(pub, publish(registration))
			if err != nil || len(ms) != n-1 {
				b.Fatal(err, len(ms))
			}
			for id, m := range ms {
				s.addPeer(id, m).updateMember(m)
			}
			// A join followed by a departure forces a full roster at this cursor.
			publish(directory.Record{ID: "transient", Body: []byte{1}})
			h.Depart("transient")
			self := directory.Record{ID: s.id, Cursor: seat.Cursor}
			b.ReportAllocs()
			for b.Loop() {
				_, members, err := s.decodeMembership(pub, publish(self))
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
	r := other.publication().Record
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
