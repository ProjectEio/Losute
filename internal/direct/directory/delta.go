package directory

import (
	"cmp"
	"slices"
	"time"
)

// Metadata is versioned by its origin. A forwarded heartbeat never creates
// a new lease on its own, and a forwarded ICE letter retains its recipient.
type meshMail struct {
	From, To string
	Seq      uint64
	Body     []byte
}
type meshDelta struct {
	Have  map[string]uint64
	Cards []Record
	Beats map[string]uint64
	Mail  []meshMail
	Left  []string
	Need  []string
}
type change struct {
	rev  uint64
	id   string
	mail *meshMail
	size int
}

// Exchange origin revisions once per neighbor. A new arrival should not
// upload its entire initial roster back through every volunteer.
func (h *Book) inventory() map[string]uint64 {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.records) <= MeshSize {
		return nil
	}
	known := make(map[string]uint64, len(h.records))
	for id, r := range h.records {
		known[id] = r.Seq
	}
	return known
}

func (h *Book) changes(to string, cursor uint64, known map[string]uint64) (meshDelta, uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	var d meshDelta
	if cursor == h.revision {
		return d, cursor
	}
	changed := h.memberChanges(&d, to, cursor, known)
	changed = h.mailChanges(changed, to, cursor)
	slices.SortFunc(changed, func(a, b change) int { return cmp.Compare(a.rev, b.rev) })
	end := h.fillPage(&d, changed, cursor)
	return d, end
}

func (h *Book) memberChanges(d *meshDelta, to string, cursor uint64, known map[string]uint64) []change {
	var changed []change
	for id, r := range h.records {
		if id == to || r.via == to {
			continue
		}
		if r.revision > cursor && r.Seq > known[id] {
			changed = append(changed, change{rev: r.revision, id: id, size: len(r.Body) + len(r.Avatar) + 300})
		} else if r.pulse > cursor {
			if d.Beats == nil {
				d.Beats = map[string]uint64{}
			}
			d.Beats[id] = r.Beat
		}
	}
	for id, leave := range h.gone {
		if leave.revision > cursor && id != to {
			d.Left = append(d.Left, id)
		}
	}
	return changed
}

func (h *Book) mailChanges(changed []change, to string, cursor uint64) []change {
	for dst, box := range h.inbox {
		if dst == h.self {
			continue
		}
		if dst != to && h.mailHop(dst) != to {
			continue
		}
		for src, msg := range box {
			if src == to || msg.via == to || msg.revision <= cursor || msg.seq == 0 {
				continue
			}
			changed = append(changed, change{rev: msg.revision, mail: &meshMail{src, dst, msg.seq, msg.body}, size: len(msg.body) + 200})
		}
	}
	return changed
}

// The page cursor must not skip the first card or message that didn't fit.
func (h *Book) fillPage(d *meshDelta, changed []change, cursor uint64) uint64 {
	end := h.revision
	total := 0
	for _, c := range changed {
		if total > 0 && total+c.size > 64<<10 {
			end = c.rev - 1
			break
		}
		total += c.size
		if c.mail != nil {
			d.Mail = append(d.Mail, *c.mail)
			continue
		}
		r := h.records[c.id]
		if r.avatarRevision <= cursor {
			r.Avatar = nil
			r.AvatarSet = false
		}
		d.Cards = append(d.Cards, r)
	}
	return end
}

func (h *Book) merge(from string, d meshDelta, need *pendingIDs) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	for _, id := range d.Left {
		h.forget(id)
	}
	for _, r := range d.Cards {
		h.mergeCard(from, r, now)
		if local, ok := h.records[r.ID]; ok && !local.AvatarSet && local.ID != h.self {
			// A name change can overtake a complete profile from another route.
			need.add(r.ID)
		}
	}
	for id, beat := range d.Beats {
		r, ok := h.records[id]
		if !ok {
			h.requestMissing(need, id)
			continue
		}
		if id == h.self || r.Beat >= beat {
			continue
		}
		h.revision++
		r.Beat, r.pulse, r.seen, r.via = beat, h.revision, now, from
		h.records[id] = r
	}
	for _, msg := range d.Mail {
		if msg.From != h.self {
			h.storeLetter(msg, from, need)
		}
	}
}
