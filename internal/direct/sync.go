package direct

import (
	"context"
	"errors"
	"time"

	"losute/internal/direct/directory"
)

const (
	signalPoll = 900 * time.Millisecond
	fastPoll   = 140 * time.Millisecond
)

func (s *Session) leave() {
	s.mu.Lock()
	if s.book != nil {
		s.mu.Unlock()
		return
	}
	i := s.invite
	s.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	_, _ = i.exchange(ctx, directory.Record{ID: s.id})
}

// After bootstrap this worker only operates on the local replica.
// Batch simultaneous interface changes without holding the transport lock.
func (s *Session) run() {
	defer s.leave()
	backoff := signalPoll
	timer := time.NewTimer(signalPoll)
	defer timer.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.wake:
			timer.Reset(25 * time.Millisecond)
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
			}
			select {
			case <-s.wake:
			default:
			}
		case <-timer.C:
		}
		err := s.refresh(allowBootstrap)
		s.mu.Lock()
		if s.book == nil && s.invite.provider.Public() {
			s.vacant = errors.Is(err, errNoListener) && s.seat.Cursor != 0 && time.Since(s.lastSignal) > 3*time.Second
			if s.vacant {
				s.entryChange.send()
			}
		}
		delay := signalPoll
		s.warning = ""
		if err != nil {
			s.warning = err.Error()
		} else if s.book == nil && time.Now().Before(s.fastUntil) && s.waitingForOffers() {
			delay = fastPoll
		}
		if err == nil && !s.repairAt.IsZero() {
			delay = min(delay, time.Until(s.repairAt))
		}
		s.mu.Unlock()
		if RetryInvitation(err) {
			// A failed public bootstrap must not turn every new candidate
			// into a TLS connection while the server is unreachable.
			delay = backoff
			backoff = min(backoff*2, 8*time.Second)
			timer.Reset(delay)
			select {
			case <-s.ctx.Done():
				return
			case <-timer.C:
			}
			s.wake.send()
			continue
		}
		backoff = signalPoll
		timer.Reset(delay)
	}
}

// Stop short polling as soon as there is no candidate left to wait for.
// A new local candidate will still wake the signal worker immediately.
func (s *Session) waitingForOffers() bool {
	for _, p := range s.peers {
		for _, l := range p.paths {
			if l.waitingForOffer() {
				return true
			}
		}
	}
	return false
}

func (l *path) waitingForOffer() bool {
	if l.out != nil || len(l.local.Candidates) == 0 {
		return false
	}
	if l.remote.Generation < l.local.Generation || !l.remote.Complete {
		return true
	}
	needsPunch := l.local.Punch.Valid() || l.ice.State == "tcp-discovery" || l.ice.State == "tcp-waiting"
	return needsPunch && !l.remote.Punch.Valid()
}

func (l *path) publishable() bool {
	return l.local.User != "" && (l.local.Complete || len(l.local.Candidates) > 0)
}

type syncMode uint8

const (
	allowBootstrap syncMode = iota
	requireLocal
)

// The worker and an immediately requested invitation must not acknowledge
// different directory revisions. Only publication is serialized, never ICE.
func (s *Session) refresh(mode syncMode) error {
	s.publishMu.Lock()
	defer s.publishMu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return err
	}
	s.mu.Lock()
	if mode == requireLocal && s.book != nil {
		s.mu.Unlock()
		return nil
	}
	s.attachBook()
	book := s.book
	s.mu.Unlock()
	if book == nil && mode == requireLocal {
		return errors.New("请等待首条连接建立")
	}

	pub := s.publication()
	var items map[string]directory.Record
	var err error
	if book != nil {
		items, err = book.Update(pub.Record)
	} else {
		items, err = pub.invite.exchange(s.ctx, pub.Record)
	}
	if err != nil {
		if errors.Is(err, directory.ErrExpired) {
			s.resetPublication()
		}
		return err
	}
	self, peers, err := s.decodeMembership(pub, items)
	if err != nil {
		return err
	}
	events, err := s.applyPublication(pub, self, peers)
	if err != nil {
		return err
	}
	s.notifyPeers(events)
	return nil
}

func (s *Session) resetPublication() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.signal.cursor = 0
	for _, p := range s.peers {
		p.dirty++
	}
	s.wake.send()
}

// Commit a single directory revision under the session lock. Platform
// callbacks run in refresh after this method releases the lock.
func (s *Session) applyPublication(pub publication, self directory.Record, peers map[string]member) ([]peerEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.ctx.Err(); err != nil {
		return nil, err
	}
	s.lastSignal = time.Now()
	full := self.Full
	s.lan.view.Polls++
	s.lan.view.Letters += uint64(len(pub.Mail))
	if len(peers) == 0 && !full {
		s.lan.view.Unchanged++
	}
	events := s.reconcile(self, peers, full)
	s.repairConnectivity(s.lastSignal)
	s.seat = self
	if full || len(peers) > 0 {
		s.entryChange.send()
	}
	s.signal.cursor = self.Cursor
	if len(pub.Body) > 0 {
		s.signal.profile = pub.profile
		s.signal.photo = pub.photo
	}
	for id, rev := range pub.sent {
		if p := s.peers[id]; p != nil && p.dirty == rev {
			p.dirty = 0
		}
	}
	return events, nil
}
