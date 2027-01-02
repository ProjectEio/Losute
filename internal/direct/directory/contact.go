package directory

import "time"

// Contact returns the same encrypted card and one addressed offer that are
// already published locally. A partition repair has an independent cursor.
func (h *Book) Contact(to string, cursor, seq uint64) Record {
	h.mu.Lock()
	defer h.mu.Unlock()
	self := h.records[h.self]
	req := Record{ID: h.self, Attached: true, Seq: seq, Cursor: cursor, Want: self.Slot}
	if cursor == 0 {
		req.Body, req.Avatar, req.AvatarSet = self.Body, self.Avatar, self.AvatarSet
	}
	if offer := h.inbox[to][h.self]; len(offer.body) != 0 {
		req.Mail = map[string][]byte{to: offer.body}
	}
	return req
}

// ImportContact merges a validated snapshot without pruning local members
// absent on the far side of a partition or replacing the local cursor.
func (h *Book) ImportContact(cards []Record) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for _, card := range cards {
		h.mergeCard("", card, now)
	}
}
