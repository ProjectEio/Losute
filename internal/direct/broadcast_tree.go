package direct

import "losute/internal/direct/wire"

// Each recipient has just one parent, even when several volunteers can
// reach it. Only interior nodes need the forwarding tree. A leaf receives
// the origin and sequence with no bitmap.
type broadcastTree struct {
	parent   [256]byte
	branches wire.Slots
}

func (t *broadcastTree) add(slot, parent byte) {
	t.parent[slot] = parent
	t.branches.Add(parent)
}

func (t *broadcastTree) encode(b []byte) []byte {
	start := len(b)
	b = append(b, make([]byte, len(wire.Slots{}))...)
	for slot, p := range &t.parent {
		if p != 0 {
			b[start+slot/8] |= 1 << (slot % 8)
			b = append(b, p)
		}
	}
	return b
}

func (t *broadcastTree) decode(raw []byte, origin, self, prev byte) []byte {
	if len(raw) < len(wire.Slots{}) {
		return nil
	}
	mask := (*wire.Slots)(raw)
	if mask.Has(0) || mask.Has(255) {
		return nil
	}
	rows := raw[len(mask):]
	for slot := range mask.All {
		if len(rows) == 0 {
			return nil
		}
		parent := rows[0]
		rows = rows[1:]
		if slot == origin || slot == parent || parent == 0 || parent == 255 {
			return nil
		}
		t.add(slot, parent)
	}
	if t.parent[self] != prev {
		return nil
	}
	var visited wire.Slots
	for id := self; id != origin; id = t.parent[id] {
		if id == 0 || visited.Has(id) {
			return nil
		}
		visited.Add(id)
	}
	return rows
}

// Resolve each prefix once. A member that only permits transit belongs
// in the tree exactly when it leads to a real recipient.
type groupPlan struct {
	broadcastTree
	first      [256]byte
	roots      wire.Slots
	recipients wire.Slots
}

// Attach a new member to an already connected prefix. Each slot gets
// exactly one parent, so overlapping local paths never form a cycle.
func (g *groupPlan) attach(slot, parent byte) {
	if g.first[slot] != 0 {
		return
	}
	g.add(slot, parent)
	g.first[slot] = g.first[parent]
	if g.first[slot] == 0 {
		g.first[slot] = slot
		g.roots.Add(slot)
	}
}

// Build from local delivery paths. Exported vectors may legitimately omit a
// usable destination while two neighbors disagree on its preferred prefix.
func (s *Session) planGroup() groupPlan {
	var plan groupPlan
	var relayed wire.Slots
	self := s.lan.prefix[3]
	for _, p := range &s.lan.bySlot {
		if p == nil {
			continue
		}
		if p.selected.Via != "" {
			relayed.Add(p.slot)
		} else if p.Plan.Primary != "" {
			plan.recipients.Add(p.slot)
			plan.attach(p.slot, self)
		}
	}
	for slot := range relayed.All {
		p := s.lan.bySlot[slot]
		plan.recipients.Add(slot)
		prev := self
		for i := range len(p.selected.hops) {
			next := p.selected.hops[i]
			plan.attach(next, prev)
			prev = next
		}
		plan.attach(p.slot, prev)
	}
	return plan
}
