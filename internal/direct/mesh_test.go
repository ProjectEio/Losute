package direct

import "testing"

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
