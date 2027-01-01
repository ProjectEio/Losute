package direct

// A short partition can outlast the local membership lease. A later beat
// carries an origin sequence, never enough information to assign an IP.
// Ask only the authenticated neighbor that delivered it for the full card.
type pendingIDs map[string]struct{}

func (p *pendingIDs) add(id string) {
	if len(*p) >= maxMembers {
		return
	}
	if *p == nil {
		*p = make(pendingIDs)
	}
	(*p)[id] = struct{}{}
}

func (h *hub) requestMissing(need *pendingIDs, id string) {
	if id == h.self || len(h.records) >= maxMembers || h.records[id].ID != "" {
		return
	}
	if _, left := h.gone[id]; !left {
		need.add(id)
	}
}

// Repair pages do not advance the regular stream. A full card includes
// the current picture and only the ICE offer addressed to this neighbor.
// Keep large replies within the same page budget as ordinary updates.
func (h *hub) repair(to string, pending pendingIDs) meshDelta {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out meshDelta
	var restored targets
	size := 0
	for id := range pending {
		r, ok := h.records[id]
		if !ok || id == to || !r.AvatarSet {
			delete(pending, id)
			continue
		}
		offer := h.inbox[to][id]
		page := size + len(r.Body) + len(r.Avatar) + len(offer.body) + 96
		if size != 0 && page > maxLetter {
			break
		}
		delete(pending, id)
		out.Cards = append(out.Cards, r)
		restored.add(r.Slot)
		if offer.seq != 0 {
			out.Mail = append(out.Mail, meshMail{id, to, offer.seq, offer.body})
		}
		size = page
	}
	if len(out.Cards) > 0 {
		h.replayTransit(to, restored)
	}
	return out
}

// The neighbor may also be a forwarder. Replay only the affected offers
// already routed through that neighbor, after the repair page is acknowledged.
func (h *hub) replayTransit(to string, restored targets) {
	for dst, box := range h.inbox {
		if dst == h.self || dst == to || h.mailHop(dst) != to {
			continue
		}
		sources := restored
		if restored.has(h.records[dst].Slot) {
			sources = targets{}
		}
		h.requeue(box, to, sources)
	}
}
