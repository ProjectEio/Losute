package directory

import "losute/internal/direct/wire"

// A peer may have sent us its candidates through a different neighbor
// before we had a route back. Use that working reverse path for the reply.
// An older letter may already be behind the new neighbor's sync cursor.
// Only requeue that destination's mail, preserving the origin sequence.
func (h *Book) RouteMail(lookup func(string) (string, bool)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for id, box := range h.inbox {
		if id == h.self {
			continue
		}
		hop := h.nextHop(id, lookup)
		if hop == h.routes[id] {
			continue
		}
		h.routes[id] = hop
		if hop == "" || hop == id {
			continue
		}
		h.requeue(box, hop, wire.Slots{})
	}
}

// Preserve each sender's sequence. Only the local stream position changes.
// A route change applies to the whole inbox. A repair can select sources.
func (h *Book) requeue(box map[string]letter, hop string, sources wire.Slots) {
	for src, msg := range box {
		if src == hop || msg.via == hop {
			continue
		}
		if sources != (wire.Slots{}) && !sources.Has(h.records[src].Slot) {
			continue
		}
		h.revision++
		msg.revision = h.revision
		box[src] = msg
	}
}

func (h *Book) mailHop(id string) string {
	if hop := h.routes[id]; hop != "" {
		return hop
	}
	return h.records[id].via
}

// A lookup returns the destination itself for a direct route, the relay
// ID for an indirect route, or an empty hop when the route is unknown.
func (h *Book) nextHop(id string, lookup func(string) (string, bool)) string {
	hop, known := lookup(id)
	if !known || hop != "" {
		return hop
	}
	reverse := h.inbox[h.self][id].via
	if reverse != "" {
		if via, ok := lookup(reverse); ok && via == reverse {
			return reverse
		}
	}
	return h.records[id].via
}
