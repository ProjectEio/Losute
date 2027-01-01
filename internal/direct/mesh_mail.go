package direct

// A peer may have sent us its candidates through a different neighbor
// before we had a route back. Use that working reverse path for the reply.
// An older letter may already be behind the new neighbor's sync cursor.
// Only requeue that destination's mail, preserving the origin sequence.
func (h *hub) routeMail(peers map[string]*peer) {
	for id, box := range h.inbox {
		if id == h.self {
			continue
		}
		hop := h.nextHop(id, peers)
		if hop == h.routes[id] {
			continue
		}
		h.routes[id] = hop
		if hop == "" || hop == id {
			continue
		}
		h.requeue(box, hop, targets{})
	}
}

// Preserve each sender's sequence. Only the local stream position changes.
// A route change applies to the whole inbox. A repair can select sources.
func (h *hub) requeue(box map[string]letter, hop string, sources targets) {
	for src, msg := range box {
		if src == hop || msg.via == hop {
			continue
		}
		if sources != (targets{}) && !sources.has(h.records[src].Slot) {
			continue
		}
		h.revision++
		msg.revision = h.revision
		box[src] = msg
	}
}

func (h *hub) mailHop(id string) string {
	if hop := h.routes[id]; hop != "" {
		return hop
	}
	return h.records[id].via
}

func (h *hub) nextHop(id string, peers map[string]*peer) string {
	p := peers[id]
	if p == nil {
		return ""
	}
	if p.Plan.Primary != "" {
		return id
	}
	if p.ViaID != "" {
		return p.ViaID
	}
	reverse := h.inbox[h.self][id].via
	if via := peers[reverse]; via != nil && via.Plan.Primary != "" {
		return reverse
	}
	return h.records[id].via
}
