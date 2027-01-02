package direct

import (
	"bytes"
	"crypto/cipher"
	"errors"

	"losute/internal/direct/directory"
	"losute/internal/direct/wire"
	"losute/internal/profile"
)

type member struct {
	card   directory.Record
	avatar []byte
	hello
	slot   byte
	order  uint64
	pair   cipher.AEAD
	offers map[string]offer
}

func (s *Session) decodeMembership(pub publication, items map[string]directory.Record) (directory.Record, map[string]member, error) {
	self := items[s.id]
	if self.Cursor == 0 || len(items) > maxMembers ||
		self.Slot == 0 || self.Slot > maxMembers || self.Order == 0 {
		return directory.Record{}, nil, errors.New("网络地址分配无效")
	}
	delete(items, s.id)
	if len(items) == 0 {
		return self, nil, nil
	}
	peers := make(map[string]member, len(items))
	var used wire.Slots
	used.Add(self.Slot)
	for id, r := range items {
		if id != r.ID || !r.ValidCard() {
			continue
		}
		m, ok := s.decodeMember(pub.invite, r)
		if !ok {
			continue
		}
		if used.Has(r.Slot) {
			return directory.Record{}, nil, errors.New("网络地址冲突")
		}
		used.Add(r.Slot)
		peers[id] = m
	}
	return self, peers, nil
}

func (s *Session) decodeMember(i Invitation, r directory.Record) (member, bool) {
	m := member{slot: r.Slot, order: r.Order, card: r.Card()}
	// Roster changes repeat immutable, previously authenticated profiles.
	// Scope reuse to the same room and peer. A new letter or picture must
	// be processed independently, even if the profile bytes match.
	s.mu.Lock()
	if p := s.peers[r.ID]; p != nil && s.invite.secret == i.secret {
		m.pair = p.pair
		if bytes.Equal(p.card.Body, r.Body) {
			m.hello = hello{Name: p.Name, MAC: p.MAC, Networks: p.networks, Entry: p.entry}
		}
	}
	s.mu.Unlock()
	if m.Name == "" {
		raw, ok := openBinary(i.aead, "ice:"+r.ID, r.Body)
		if !ok {
			return member{}, false
		}
		m.hello, ok = decodeHello(raw)
		if !ok || !profile.ValidName(m.Name) || !validMAC(m.MAC) ||
			m.Networks == 0 || m.Networks > allTransports {
			return member{}, false
		}
	}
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
	return m, true
}
