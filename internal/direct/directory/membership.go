// Package directory maintains peer membership, versioned profiles and addressed mail.
package directory

import (
	"sort"
	"time"
)

// Every participant has its own address book. Only a new arrival talks to
// the invite URL. Once a live pair exists even the local member reads and
// writes the same book directly, without a listener or a running tunnel.
func New(id string, wake chan<- struct{}) *Book {
	return &Book{
		self: id, membership: wake,
		records: make(map[string]Record), gone: make(map[string]departure),
		routes: make(map[string]string), inbox: make(map[string]map[string]letter),
	}
}

type departure struct {
	revision uint64
	until    time.Time
}

func (h *Book) Depart(id string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.forget(id)
}

func (h *Book) forget(id string) {
	if id == h.self {
		return
	}
	until := time.Now().Add(2 * Lease)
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

func (h *Book) mergeCard(from string, r Record, now time.Time) {
	if r.ID == h.self || !r.ValidCard() {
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
			h.changed()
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
	h.changed()
}

// Simultaneous invitations can grant the same address. Only a collision
// needs a sort and a deterministic reconstruction of the room's slots.
func (h *Book) place(r Record) Record {
	seat := Record{ID: r.ID, Order: r.Order, Slot: r.Slot, Want: r.Want}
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

func (h *Book) settleSlots() {
	entries := make([]Record, 0, len(h.records))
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

// Restore seeds a private book from the last authenticated bootstrap snapshot.
// The caller has already checked that all assigned slots are distinct.
func Restore(self Record, via string, cards []Record, wake chan<- struct{}) *Book {
	h := New(self.ID, wake)
	h.revision = self.Cursor
	now := time.Now()
	for _, r := range cards {
		h.revision++
		r.revision, r.avatarRevision = h.revision, h.revision
		r.via, r.seen = via, now
		h.records[r.ID] = r
		h.occupied[r.Slot] = true
	}
	h.records[self.ID] = Record{ID: self.ID, Slot: self.Slot, Want: self.Slot, Order: self.Order}
	h.occupied[self.Slot] = true
	h.roster = h.revision
	return h
}

// Departures returns a snapshot so the session can close transports
// without holding the directory lock.
func (h *Book) Departures() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	ids := make([]string, 0, len(h.gone))
	for id := range h.gone {
		ids = append(ids, id)
	}
	return ids
}
