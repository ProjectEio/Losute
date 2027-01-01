package direct

import (
	"crypto/cipher"
	"errors"

	"losute/internal/profile"
)

type member struct {
	card   record
	avatar []byte
	hello
	slot   byte
	order  uint64
	pair   cipher.AEAD
	offers map[string]offer
}

func (s *Session) decodeMembership(pub publication, items map[string]record) (record, map[string]member, error) {
	self := items[s.id]
	if self.Cursor == 0 || len(items) > maxMembers ||
		self.Slot == 0 || self.Slot > maxMembers || self.Order == 0 {
		return record{}, nil, errors.New("网络地址分配无效")
	}
	delete(items, s.id)
	if len(items) == 0 {
		return self, nil, nil
	}
	peers := make(map[string]member, len(items))
	var used targets
	used.add(self.Slot)
	for id, r := range items {
		if id != r.ID || !r.validCard() {
			continue
		}
		m, ok := s.decodeMember(pub.invite, r)
		if !ok {
			continue
		}
		if used.has(r.Slot) {
			return record{}, nil, errors.New("网络地址冲突")
		}
		used.add(r.Slot)
		peers[id] = m
	}
	return self, peers, nil
}

func (s *Session) decodeMember(i Invitation, r record) (member, bool) {
	m := member{slot: r.Slot, order: r.Order}
	rawHello, ok := openBinary(i.aead, "ice:"+r.ID, r.Body)
	if !ok {
		return member{}, false
	}
	m.hello, ok = decodeHello(rawHello)
	if !ok || !profile.ValidName(m.Name) || !validMAC(m.MAC) ||
		m.Networks == 0 || m.Networks > allTransports {
		return member{}, false
	}
	s.mu.Lock()
	if p := s.peers[r.ID]; p != nil {
		m.pair = p.pair
	}
	s.mu.Unlock()
	if m.pair == nil {
		m.pair = s.derivePair(r.ID, m.RelayKey, i.secret)
		if m.pair == nil {
			return member{}, false
		}
	}
	if len(r.Avatar) != 0 {
		picture, err := i.aead.Open(nil, nil, r.Avatar, []byte("avatar:"+r.ID))
		if err == nil && profile.Valid(picture) {
			m.avatar = picture
		}
	}
	if len(r.Letter) > 0 {
		if payload, ok := openBinary(m.pair, "offers:"+r.ID+s.id, r.Letter); ok {
			m.offers, _ = decodeOffers(payload)
		}
	}
	// Only the immutable card is replicated. A letter belongs to this node.
	m.card = r.card()
	return m, true
}
