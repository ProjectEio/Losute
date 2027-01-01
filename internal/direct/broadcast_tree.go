package direct

import (
	"math/bits"
)

type targets [32]byte

func (t *targets) add(slot byte)      { t[slot/8] |= 1 << (slot % 8) }
func (t *targets) has(slot byte) bool { return t[slot/8]&(1<<(slot%8)) != 0 }

func (t *targets) slots(yield func(byte) bool) {
	for i, word := range t {
		for word != 0 {
			if !yield(byte(8*i + bits.TrailingZeros8(word))) {
				return
			}
			word &= word - 1
		}
	}
}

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
	start := len(b)
	b = append(b, make([]byte, len(targets{}))...)
	for slot, p := range &t.parent {
		if p != 0 {
			b[start+slot/8] |= 1 << (slot % 8)
			b = append(b, p)
		}
	}
	return b
}

func (t *broadcastTree) decode(raw []byte, origin, self, prev byte) []byte {
	if len(raw) < len(targets{}) {
		return nil
	}
	mask := (*targets)(raw)
	if mask.has(0) || mask.has(255) {
		return nil
	}
	rows := raw[len(mask):]
	for slot := range mask.slots {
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
	roots      targets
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
		g.roots.add(slot)
	}
}

// Build from local delivery paths. Exported vectors may legitimately omit a
// usable destination while two neighbors disagree on its preferred prefix.
func (s *Session) planGroup() groupPlan {
	var plan groupPlan
	var relayed targets
	self := s.lan.prefix[3]
	for _, p := range &s.lan.bySlot {
		if p == nil {
			continue
		}
		if p.selected.Via != "" {
			relayed.add(p.slot)
		} else if p.Plan.Primary != "" {
			plan.recipients.add(p.slot)
			plan.attach(p.slot, self)
		}
	}
	for slot := range relayed.slots {
		p := s.lan.bySlot[slot]
		plan.recipients.add(slot)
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
