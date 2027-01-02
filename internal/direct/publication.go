package direct

import (
	"bytes"
	"crypto/cipher"

	"losute/internal/direct/directory"
)

// SetProfile publishes the validated local settings. An empty display name
// keeps the nickname used when joining on devices without a system name.
func (s *Session) SetProfile(name string, picture []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if name != "" {
		s.opts.Name = name
	}
	if !bytes.Equal(s.opts.Avatar, picture) {
		s.photoRevision++
	}
	s.opts.Avatar = picture
	s.profileRevision++
	s.wake.send()
}

// The single signal worker owns the cursor. Candidate revisions are
// acknowledged only after a successful response, never on enqueue.
type signalState struct {
	photo   uint64
	profile uint64
	cursor  uint64
}
type publication struct {
	photo    uint64
	profile  uint64
	picture  []byte
	metadata bool
	directory.Record
	invite Invitation
	desc   hello
	sent   map[string]uint64
}

func (p *peer) offers() map[string]offer {
	var offers map[string]offer
	for name, l := range p.paths {
		if !l.publishable() {
			continue
		}
		if offers == nil {
			offers = make(map[string]offer, len(p.paths))
		}
		offers[name] = l.local
	}
	return offers
}

type outgoingLetter struct {
	to     string
	pair   cipher.AEAD
	offers map[string]offer
}

// Snapshot only dirty paths under the forwarding lock. Binary encoding and
// encryption may be slow on a busy volunteer and run after releasing it.
func (s *Session) snapshot() (publication, []outgoingLetter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	i := s.invite
	s.clock++
	st := s.signal
	pub := publication{invite: i, Record: directory.Record{Attached: s.book != nil, Seq: s.clock, ID: s.id, Cursor: st.cursor}}
	var letters []outgoingLetter
	for id, p := range s.peers {
		if p.dirty == 0 {
			continue
		}
		offers := p.offers()
		if len(offers) == 0 {
			p.dirty = 0
			continue
		}
		if len(letters) >= directory.MaxBatch {
			s.wake.send()
			break
		}
		if pub.sent == nil {
			pub.sent = make(map[string]uint64)
		}
		pub.sent[id] = p.dirty
		letters = append(letters, outgoingLetter{to: id, pair: p.pair, offers: offers})
	}
	pub.profile = s.profileRevision
	pub.photo = s.photoRevision
	if st.cursor == 0 || st.photo != pub.photo {
		pub.AvatarSet = true
		pub.picture = s.opts.Avatar
	}
	pub.metadata = st.profile != pub.profile || pub.AvatarSet
	if !pub.metadata {
		return pub, letters
	}
	h := &pub.desc
	h.RelayKey = s.private.PublicKey().Bytes()
	h.Name, h.MAC = s.opts.Name, s.lan.view.MAC
	h.Networks, h.Entry = s.networks, s.entry
	pub.Want = s.lan.preferred()
	return pub, letters
}

func (s *Session) publication() publication {
	pub, letters := s.snapshot()
	if len(pub.picture) != 0 {
		pub.Avatar = pub.invite.aead.Seal(nil, nil, pub.picture, []byte("avatar:"+s.id))
	}
	if pub.metadata {
		pub.Body = sealBinary(pub.invite.aead, "ice:"+s.id, encodeHello(pub.desc))
	}
	if len(letters) == 0 {
		return pub
	}
	pub.Mail = make(map[string][]byte, len(letters))
	for _, msg := range letters {
		pub.Mail[msg.to] = sealBinary(msg.pair, "offers:"+s.id+msg.to, encodeOffers(msg.offers))
	}
	return pub
}
