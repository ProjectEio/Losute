package direct

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	"losute/internal/direct/directory"
	"losute/internal/profile"
)

func TestAvatarDelta(t *testing.T) {
	h := directory.New("", nil)
	join := func(id string) directory.Record {
		return directory.Record{ID: id, Body: []byte{1}, Seq: 1, AvatarSet: true, Avatar: []byte{2}}
	}
	h.Update(join("a"))
	b := h.Update(join("b"))
	if len(b["a"].Avatar) == 0 {
		t.Fatal("missing initial avatar")
	}
	h.Update(join("c"))
	renew := directory.Record{ID: "b", Seq: 2, Cursor: b["b"].Cursor}
	changes := h.Update(renew)
	if !changes["b"].Full || changes["a"].Avatar != nil || len(changes["c"].Avatar) == 0 {
		t.Fatal("roster resent a known avatar or omitted the new one")
	}
	renew.Avatar = []byte{3}
	if renew.ValidRequest() {
		t.Fatal("renewal changed avatar")
	}
	large := join("d")
	large.Avatar = make([]byte, profile.MaxBytes+33)
	if large.ValidRequest() {
		t.Fatal("oversize picture accepted")
	}
}

func TestCorruptAvatarDoesNotBlockMembership(t *testing.T) {
	i, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewGray(image.Rect(0, 0, 96, 96)), nil); err != nil {
		t.Fatal(err)
	}
	s, err := newSession(t.Context(), Options{Name: "self"})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	remote, err := newSession(t.Context(), Options{Name: "peer"})
	if err != nil {
		t.Fatal(err)
	}
	defer remote.Close()
	id := remote.id
	card := hello{Name: "peer", MAC: "02:00:00:00:00:01", RelayKey: remote.private.PublicKey().Bytes(), Networks: udp4}
	r := directory.Record{ID: id, Seq: 1, Slot: 2, Order: 2, AvatarSet: true, Body: sealBinary(i.aead, "ice:"+id, encodeHello(card))}
	good := i.aead.Seal(nil, nil, buf.Bytes(), []byte("avatar:"+id))
	for _, avatar := range [][]byte{good, good[:len(good)-1], i.aead.Seal(nil, nil, []byte("bad"), []byte("avatar:"+id)), nil} {
		r.Avatar = avatar
		_, members, err := s.decodeMembership(publication{invite: i}, map[string]directory.Record{s.id: {Cursor: 2, Slot: 1, Order: 1}, id: r})
		if err != nil || members[id].Name != "peer" || (len(members[id].avatar) > 0) != bytes.Equal(avatar, good) {
			t.Fatal("avatar validation affected room registration", err)
		}
	}
}
