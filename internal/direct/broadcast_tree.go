package direct

import (
	"math/bits"
)

type targets [32]byte

func (t *targets) add(slot byte)      { t[slot/8] |= 1 << (slot % 8) }
func (t *targets) has(slot byte) bool { return t[slot/8]&(1<<(slot%8)) != 0 }

func (t *targets) intersects(other targets) bool {
	for i, word := range t {
		if word&other[i] != 0 {
			return true
		}
	}
	return false
}

// Each recipient has just one parent, even when several volunteers can
// reach it. Only interior nodes need the forwarding tree. A leaf receives
// the origin and sequence with no bitmap.
type broadcastTree struct {
	parent   [256]byte
	branches targets
}

func (t *broadcastTree) add(slot, parent byte) {
	t.parent[slot] = parent
	t.branches.add(parent)
}

func (t *broadcastTree) encode(b []byte) []byte {
	var slots targets
	for slot, p := range t.parent {
		if p != 0 {
			slots.add(byte(slot))
		}
	}
	b = append(b, slots[:]...)
	for _, p := range t.parent {
		if p != 0 {
			b = append(b, p)
		}
	}
	return b
}

func (t *broadcastTree) decode(raw []byte, origin, self, prev byte) []byte {
	if len(raw) < 32 || raw[0]&1 != 0 || raw[31]&128 != 0 {
		return nil
	}
	rows := raw[32:]
	for i, word := range raw[:32] {
		for word != 0 {
			if len(rows) == 0 {
				return nil
			}
			slot := byte(8*i + bits.TrailingZeros8(word))
			word &= word - 1
			parent := rows[0]
			rows = rows[1:]
			if slot == origin || slot == parent || parent == 0 || parent == 255 {
				return nil
			}
			t.add(slot, parent)
		}
	}
	if t.parent[self] != prev {
		return nil
	}
	var visited targets
	for id := self; id != origin; id = t.parent[id] {
		if id == 0 || visited.has(id) {
			return nil
		}
		visited.add(id)
	}
	return rows
}

// Resolve each prefix once. A member that only permits transit belongs
// in the tree exactly when it leads to a real recipient.
type groupPlan struct {
	broadcastTree
	first      [256]byte
	recipients targets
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
	}
}

// Build from local delivery paths. Exported vectors may legitimately omit a
// usable destination while two neighbors disagree on its preferred prefix.
func (s *Session) planGroup() groupPlan {
	var plan groupPlan
	self := s.lan.prefix[3]
	for _, p := range &s.lan.bySlot {
		if p != nil && p.Plan.Primary != "" && p.selected.Via == "" {
			plan.recipients.add(p.slot)
			plan.attach(p.slot, self)
		}
	}
	for _, p := range &s.lan.bySlot {
		if p == nil || p.selected.Via == "" {
			continue
		}
		plan.recipients.add(p.slot)
		prev := self
		for i := 0; i < len(p.selected.hops); i++ {
			next := p.selected.hops[i]
			plan.attach(next, prev)
			prev = next
		}
		plan.attach(p.slot, prev)
	}
	return plan
}
