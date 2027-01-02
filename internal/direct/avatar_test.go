package direct

import (
	"bytes"
	"image"
	"image/jpeg"
	"testing"

	"losute/internal/direct/directory"
)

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
