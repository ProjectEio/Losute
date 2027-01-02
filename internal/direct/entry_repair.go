package direct

import (
	"context"
	"time"

	"losute/internal/direct/directory"
)

// A denied registration with no reachable listener can mean two islands
// survived an outage. Only the elected member briefly uses the broker for
// ICE again. Its existing book, device and local links keep running.
func (s *Session) repairEntry(parent context.Context, i Invitation) {
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	var cursor uint64
	var target string
	for ctx.Err() == nil {
		s.mu.Lock()
		book := s.book
		seq := s.clock
		found := s.hasListener()
		s.mu.Unlock()
		if found || book == nil {
			return
		}
		req := book.Contact(target, cursor, seq)
		if len(req.Body) == 0 && cursor == 0 {
			return
		}
		items, err := i.exchange(ctx, req)
		if err != nil || ctx.Err() != nil {
			return
		}
		self, members, err := s.decodeMembership(publication{invite: i}, items)
		if err != nil {
			return
		}
		cursor = self.Cursor
		target = s.mergeContact(book, target, members)
		if target == "" {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(450 * time.Millisecond):
		}
	}
}

func (s *Session) hasListener() bool {
	for _, p := range s.peers {
		if p.entry.State == serving && p.eligible() {
			return true
		}
	}
	return false
}

func (s *Session) mergeContact(book *directory.Book, target string, members map[string]member) string {
	cards := make([]directory.Record, 0, len(members))
	for id, m := range members {
		cards = append(cards, m.card)
		if m.Entry.State == serving && m.card.Attached {
			target = id
		}
	}
	book.ImportContact(cards)
	s.mu.Lock()
	defer s.mu.Unlock()
	if p := s.peers[target]; p != nil && !p.absent {
		s.activate(p)
		s.consumeOffers(p, members[target].offers)
	}
	return target
}

// If the last listener disappeared between admission and the first ICE
// path, no attached member may be left to take over. Require a confirmed
// vacancy and a successful registration before seeding a private book.
func (s *Session) prepareListener(ctx context.Context) bool {
	s.publishMu.Lock()
	s.mu.Lock()
	ok := s.inviteCtx == ctx && ctx.Err() == nil
	restore := ok && s.book == nil && s.vacant
	if restore {
		s.book = directory.Restore(s.seat, "", nil, s.wake)
		s.signal = signalState{}
		s.bootstrapSpare, s.repairAt = "", time.Time{}
		s.vacant = false
	}
	s.mu.Unlock()
	s.publishMu.Unlock()
	return ok && (!restore || s.refresh(allowBootstrap) == nil)
}
