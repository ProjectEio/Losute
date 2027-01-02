package direct

import (
	"context"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/pion/ice/v4"
)

const (
	retryBase     = 1500 * time.Millisecond
	maxRetryShift = 3
	maxRetryDelay = retryBase << maxRetryShift
)

func (s *Session) activatePath(p *peer, l *path, n ice.NetworkType, gen int, start time.Time, conn io.ReadWriteCloser, rttMS float64, localType, remoteType string) string {
	s.mu.Lock()
	if p.ctx.Err() != nil || l.remote.Generation != gen || s.obsolete(l, gen) {
		s.mu.Unlock()
		return "restart"
	}
	l.ice.State = "connected"
	l.ice.LocalType, l.ice.RemoteType = localType, remoteType
	l.ice.SetupMS = time.Since(start).Milliseconds()
	if p.parallel && l.ice.Network == n.String() {
		s.ensureCompanion(p, n, l)
	}
	s.mu.Unlock()
	s.transport(p, l, conn, n.String(), gen, rttMS)
	return "restart"
}

func (s *Session) maintain(p *peer, l *path, n ice.NetworkType) {
	failures := 0
	for gen := 1; p.ctx.Err() == nil; gen++ {
		s.mu.Lock()
		gen = max(gen, l.remote.Generation)
		if plan := s.plan.Load(); l.plan != plan {
			failures = 0
			l.plan = plan
		}
		l.local = offer{}
		l.ice = ICEView{Network: l.ice.Network, Generation: gen, State: "gathering"}
		s.mu.Unlock()

		started := time.Now()
		state := s.attempt(p, l, n, gen)
		s.mu.Lock()
		if l.ice.State == "connected" {
			failures = 0
		}
		l.ice.State = state
		s.mu.Unlock()

		// A newer peer generation supersedes an in-flight check or a
		// retry delay. Avoid repeated binds on hosts without this family.
		delay := retryBase
		switch {
		case state == "restart":
			continue
		case state == "no-local" || state == "no-remote":
			delay = 25 * time.Second
		case state == "timeout" || state == "exhausted":
			// Repeated failures (e.g. two strict filters) should not
			// continually flood the shared uplink with new checks.
			delay <<= min(failures, maxRetryShift)
			// Bound the long-running retry rate even when unanswered
			// IPv4 checks finish early on a restrictive network.
			if n == ice.NetworkTypeUDP4 && delay == maxRetryDelay {
				delay += max(0, gatherBudget-time.Since(started))
			}
			failures++
		case strings.HasPrefix(state, "tcp-"):
			delay = 5 * time.Second << min(failures, 4)
			failures++
		}
		waitStart := time.Now()
		retry := time.NewTimer(delay)
	wait:
		for {
			s.mu.Lock()
			newer := l.remote.Generation > gen || l.plan != s.plan.Load() || (n == ice.NetworkTypeUDP4 && s.mappingChanged.After(waitStart))
			s.mu.Unlock()
			if newer {
				break
			}
			select {
			case <-p.ctx.Done():
				retry.Stop()
				return
			case <-l.changed:
			case <-retry.C:
				break wait
			}
		}
		retry.Stop()
	}
}

func (s *Session) attempt(p *peer, l *path, n ice.NetworkType, gen int) string {
	start := time.Now()
	agent, closeAgent, err := s.newAgent(n, l, gen)
	if err != nil {
		return "bind-error"
	}
	closeOnce := sync.OnceFunc(closeAgent)
	defer closeOnce()
	user, pwd, err := agent.GetLocalUserCredentials()
	if err != nil {
		return "agent-error"
	}
	s.mu.Lock()
	if l.plan != s.plan.Load() || l.remote.Generation > gen {
		s.mu.Unlock()
		return "restart"
	}
	l.local = offer{Generation: gen, User: user, Password: pwd, OpenTCP: s.canOpenTCP(n)}
	s.mu.Unlock()

	selected := make(chan [2]string, 1)
	if agent.OnSelectedCandidatePairChange(func(local, remote ice.Candidate) {
		s.mu.Lock()
		if l.local.Generation != gen {
			s.mu.Unlock()
			return
		}
		l.endpoint = remote.ID()
		if l.out != nil {
			l.ice.LocalType, l.ice.RemoteType = local.Type().String(), remote.Type().String()
			l.ice.Migrations++
			l.mtuEpoch.Add(1)
			s.mu.Unlock()
			return
		}
		s.mu.Unlock()
		select {
		case selected <- [2]string{local.Type().String(), remote.Type().String()}:
		default:
		}
	}) != nil {
		return "agent-error"
	}
	ctx, cancel := context.WithCancel(p.ctx)
	defer cancel()
	handler := s.candidateHandler(ctx, p, l, n, user)
	if agent.OnCandidate(handler) != nil || agent.GatherCandidates() != nil {
		return "agent-error"
	}
	state, canPunch := s.checkPairs(p, l, n, gen, start, user, agent, selected)
	if canPunch {
		cancel()
		closeOnce()
		return s.birthdayPunch(p, l, gen, start)
	}
	if state == "tcp-opening" {
		cancel()
		closeOnce()
		return s.openTCP(p, l, n, gen, start)
	}
	return state
}
