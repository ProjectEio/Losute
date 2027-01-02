package direct

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"

	"losute/internal/direct/directory"
	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

// Duty changes travel with encrypted profiles. During steady state only the
// listener talks to the broker. Followers use the existing mesh heartbeats.
type entryRole struct {
	State byte
	Next  byte // nominated member's slot, zero until a planned rotation
}

const (
	standby       byte = 1
	serving       byte = 2
	rotation           = 30 * time.Minute
	handoffWindow      = 15 * time.Second
)

// These control frames occupy a separate namespace from directory requests.
// The broker only swaps listeners after the current one grants a handoff.
const handoffProbe = "\x00Losute/handoff/1"
const handoffGrant = "\x00Losute/granted/1"

// Caller holds s.mu.
func (s *Session) setEntry(role entryRole) {
	if role != s.entry {
		s.entry = role
		s.profileRevision++
		s.wake.send()
	}
}

func (s *Session) openChannel() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.invite.server.Valid() {
		return errors.New("缺少受信任的信令服务器")
	}
	if s.stopInvite != nil {
		s.stopInvite()
	}
	ctx, cancel := context.WithCancel(s.ctx)
	s.inviteCtx, s.stopInvite = ctx, cancel
	s.invite.provider = tunnel.ProviderServer
	s.publicSignal, s.inviteError = "opening", ""
	s.setEntry(entryRole{State: standby})
	first := s.pendingHost
	s.pendingHost = nil
	i := s.invite
	s.workers.Go(func() { s.manageEntry(ctx, i, first) })
	return nil
}

// Before the first ICE link a confirmed vacancy is required for takeover.
// Among live replicas the lowest ID fills a vacancy. The current owner
// otherwise stays in place until it nominates its successor.
func (s *Session) candidate(ctx context.Context, cooling bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inviteCtx != ctx || s.signal.cursor == 0 {
		return false
	}
	if s.book == nil {
		return s.vacant && !cooling
	}
	if !cooling {
		s.setEntry(entryRole{State: standby})
	}
	first := true
	for _, p := range s.peers {
		if !p.eligible() {
			continue
		}
		if p.entry.State == serving {
			s.publicSignal, s.inviteError = "ready", ""
			return !cooling && p.entry.Next == s.seat.Slot
		}
		if p.ID < s.id {
			first = false
		}
	}
	if !cooling {
		s.publicSignal, s.inviteError = "opening", ""
	}
	return !cooling && first
}

func (p *peer) eligible() bool {
	return !p.absent && p.card.Attached && p.entry.State != 0 && (p.Plan.Primary != "" || p.ViaID != "")
}

// Walk a stable ring, skipping unreachable or opted-out members.
func (s *Session) successor(after string) *peer {
	var next, wrap *peer
	for _, p := range s.peers {
		if !p.eligible() || p.entry.State != standby {
			continue
		}
		if wrap == nil || p.ID < wrap.ID {
			wrap = p
		}
		if p.ID > after && (next == nil || p.ID < next.ID) {
			next = p
		}
	}
	if next != nil {
		return next
	}
	return wrap
}

func (s *Session) manageEntry(ctx context.Context, i Invitation, host *channel.Host) {
	var retry time.Time
	delay := time.Second
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		if host == nil && ctx.Err() == nil && s.candidate(ctx, time.Now().Before(retry)) {
			var err error
			host, err = i.register(ctx)
			if errors.Is(err, channel.ErrUnavailable) {
				s.repairEntry(ctx, i)
			}
			if err != nil {
				retry = s.entryFailed(ctx, delay, err)
				delay = min(delay*2, time.Minute)
			}
		}
		if host != nil {
			start := time.Now()
			s.serveEntry(ctx, host, start)
			host = nil
			if time.Since(start) > time.Minute {
				delay = time.Second
			}
			retry = s.entryFailed(ctx, delay, errSignaling)
			delay = min(delay*2, time.Minute)
		}
		select {
		case <-ctx.Done():
			return
		case <-s.entryChange:
		case <-s.entryRetry:
			retry, delay = time.Time{}, time.Second
		case <-tick.C:
		}
	}
}

// Withdraw eligibility on failure so another reachable member can try.
// Jitter and capped backoff avoid synchronized reconnects after an outage.
func (s *Session) entryFailed(ctx context.Context, delay time.Duration, err error) time.Time {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inviteCtx == ctx && ctx.Err() == nil {
		s.setEntry(entryRole{})
		s.publicSignal, s.inviteError = "retrying", "邀请入口暂不可用，正在自动恢复"
		if errors.Is(err, channel.ErrUnavailable) {
			s.inviteError = "正在同步房间入口"
		}
	}
	return time.Now().Add(delay + rand.N(delay/3))
}

func (s *Session) serveEntry(ctx context.Context, h *channel.Host, start time.Time) {
	if !s.prepareListener(ctx) {
		h.Close()
		return
	}
	s.mu.Lock()
	if s.inviteCtx != ctx || ctx.Err() != nil || s.book == nil {
		s.mu.Unlock()
		h.Close()
		return
	}
	s.setEntry(entryRole{State: serving})
	s.publicSignal, s.inviteError = "ready", ""
	handle := signaling.ChannelHandler(s.book)
	s.mu.Unlock()

	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = h.Serve(func(data []byte) []byte {
			if string(data) == handoffProbe {
				s.mu.Lock()
				grant := s.inviteCtx == ctx && s.entry.Next != 0
				s.mu.Unlock()
				if grant {
					return []byte(handoffGrant)
				}
				return nil
			}
			return handle(data)
		})
	}()
	turn := time.NewTimer(time.Until(start.Add(rotation)))
	defer turn.Stop()
	after := s.id
	for {
		select {
		case <-ctx.Done():
			h.Close()
			<-closed
			return
		case <-closed:
			return
		case <-turn.C:
			var wait time.Duration
			after, wait = s.nominate(ctx, after)
			turn.Reset(wait)
		}
	}
}

// Failed nominations never tear down the working listener. Avoid moving
// the invitation in the middle of a new member's initial exchange.
func (s *Session) nominate(ctx context.Context, after string) (string, time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inviteCtx != ctx || s.entry.State != serving {
		return after, rotation
	}
	role := entryRole{State: serving}
	defer func() { s.setEntry(role) }()
	for _, p := range s.peers {
		if !p.card.Attached {
			return after, directory.Lease
		}
	}
	next := s.successor(after)
	if next == nil || next.ID == after {
		return s.id, time.Minute
	}
	role.Next = next.slot
	return next.ID, handoffWindow
}
