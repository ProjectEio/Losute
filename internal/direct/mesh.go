package direct

import (
	"sort"
	"time"
)

// Every participant has its own address book. Only a new arrival talks to
// the invite URL. Once a live pair exists even the local member reads and
// writes the same book directly, without a listener or a running tunnel.
func newBook(id, token string, wake notice) *hub {
	return &hub{
		self: id, token: token, membership: wake,
		records: make(map[string]record), gone: make(map[string]departure),
		routes: make(map[string]string), inbox: make(map[string]map[string]letter),
	}
}

// Called under Session.mu while publishing a directory revision.
func (s *Session) attachBook() {
	if s.seat.Cursor == 0 {
		return
	}
	if s.book == nil {
		var contact string
		for id, p := range s.peers {
			if p.Plan.Primary != "" && p.card.Attached {
				contact = id
				break
			}
		}
		if contact == "" {
			return
		}
		h := newBook(s.id, s.invite.token, s.wake)
		h.revision = s.seat.Cursor
		for id, p := range s.peers {
			if p.slot == 0 || p.absent {
				continue
			}
			r := p.card
			h.revision++
			r.revision, r.avatarRevision = h.revision, h.revision
			r.via = contact
			r.seen = time.Now()
			h.records[id] = r
			h.occupied[r.Slot] = true
			if !p.OnDemand {
				p.dirty++
			}
		}
		// Preserve the slot and admission order assigned at bootstrap. Mark
		// candidates dirty so the second transport can finish on the first.
		h.records[s.id] = record{ID: s.id, Slot: s.seat.Slot, Want: s.seat.Slot, Order: s.seat.Order}
		h.occupied[s.seat.Slot] = true
		h.roster = h.revision
		s.book = h
		s.bootstrapSpare, s.repairAt = "", time.Time{}
		s.signal = signalState{}
	}
	h := s.book
	h.mu.Lock()
	defer h.mu.Unlock()
	h.routeMail(s.peers)
}

type departure struct {
	revision uint64
	until    time.Time
}

func (h *hub) depart(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forget(id)
}
func (h *hub) forget(id string) {
	if id == h.self {
		return
	}
	until := time.Now().Add(2 * lease)
	if h.records[id].ID == "" {
		// Leave can overtake the reply to a repair. Remember it locally
		// without publishing an unknown member to the rest of the room.
		if _, seen := h.gone[id]; !seen && len(h.gone) < maxMembers {
			h.gone[id] = departure{until: until}
		}
		return
	}
	h.remove(id)
	h.gone[id] = departure{h.revision, until}
}

func (h *hub) mergeCard(from string, r record, now time.Time) {
	if r.ID == h.self || !r.validCard() {
		return
	}
	if _, gone := h.gone[r.ID]; gone {
		return
	}
	prev, known := h.records[r.ID]
	if r.Seq <= prev.Seq {
		if r.Seq == prev.Seq && !prev.AvatarSet && r.AvatarSet {
			h.revision++
			prev.revision = h.revision
			prev.setAvatar(r, h.revision)
			h.records[r.ID] = prev
			h.membership.send()
		}
		return
	}
	if !known {
		if len(h.records) >= maxMembers {
			return
		}
		prev = h.place(r)
		h.roster = h.revision + 1
	}
	h.revision++
	prev.Body, prev.Seq, prev.Attached = r.Body, r.Seq, r.Attached
	prev.Beat, prev.seen, prev.via, prev.revision = max(prev.Beat, r.Beat), now, from, h.revision
	prev.setAvatar(r, h.revision)
	h.records[r.ID] = prev
	h.membership.send()
}

// Simultaneous invitations can grant the same address. Only a collision
// needs a sort and a deterministic reconstruction of the room's slots.
func (h *hub) place(r record) record {
	seat := record{ID: r.ID, Order: r.Order, Slot: r.Slot, Want: r.Want}
	if seat.Want == 0 || seat.Want > maxMembers {
		seat.Want = seat.Slot
	}
	if !h.occupied[seat.Slot] {
		h.occupied[seat.Slot] = true
		return seat
	}
	h.records[seat.ID] = seat
	h.settleSlots()
	return h.records[seat.ID]
}

func (h *hub) settleSlots() {
	entries := make([]record, 0, len(h.records))
	for _, r := range h.records {
		entries = append(entries, r)
	}
	sort.Slice(entries, func(i, j int) bool {
		a, b := entries[i], entries[j]
		if a.Order == b.Order {
			return a.ID < b.ID
		}
		return a.Order < b.Order
	})
	h.occupied = [256]bool{}
	for _, r := range entries {
		if r.Want == 0 {
			r.Want = r.Slot
		}
		r.Slot = h.reserve(r.Want, r.ID)
		h.records[r.ID] = r
	}
}
