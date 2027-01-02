package direct

import (
	"time"

	"losute/internal/direct/directory"
)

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
		cards := make([]directory.Record, 0, len(s.peers))
		for _, p := range s.peers {
			if p.slot == 0 || p.absent {
				continue
			}
			cards = append(cards, p.card)
			if !p.OnDemand {
				p.dirty++
			}
		}
		s.book = directory.Restore(s.seat, contact, cards, s.wake)
		s.bootstrapSpare, s.repairAt = "", time.Time{}
		s.signal = signalState{}
	}
	s.book.RouteMail(func(id string) (string, bool) {
		p := s.peers[id]
		if p == nil {
			return "", false
		}
		if p.Plan.Primary != "" {
			return id, true
		}
		return p.ViaID, true
	})
}
