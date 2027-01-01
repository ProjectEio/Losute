package direct

import (
	"net"
	"slices"
	"time"

	"github.com/pion/ice/v4"
)

func hasGlobalUDP4(cands []ice.Candidate) bool {
	for _, c := range cands {
		ip := net.ParseIP(c.Address())
		if ip == nil {
			continue
		}
		if v4 := ip.To4(); v4 != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

func (s *Session) checkPairs(p *peer, l *path, n ice.NetworkType, gen int, start time.Time, user string, agent *ice.Agent, selected <-chan [2]string) (string, bool) {
	var feed remoteFeed
	var conn *ice.Conn
	var err error
	punchEligible := n == ice.NetworkTypeUDP4 && s.plan.Load().v4.UDPCount() > 0
	var tcpEligible bool
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()
	gather := time.NewTimer(5 * time.Second)
	defer gather.Stop()
	var inspectTimer *time.Timer
	var inspect <-chan time.Time
	defer func() {
		if inspectTimer != nil {
			inspectTimer.Stop()
		}
	}()
	for {
		s.mu.Lock()
		local, remote := l.local, l.remote
		obsolete := s.obsolete(l, gen)
		s.mu.Unlock()
		// An observation on another socket can shorten a retry delay.
		// It cannot prove that a live candidate pair has failed.
		if obsolete {
			return "restart", false
		}
		if local.Complete && len(local.Candidates) == 0 {
			return "no-local", false
		}
		if remote.Generation == gen {
			feed.apply(s, n, remote, agent.AddRemoteCandidate)
			if remote.Complete && len(feed.accepted) == 0 && local.Complete {
				return "no-remote", false
			}
			if punchEligible && local.Complete && remote.Punch.Valid() && hasGlobalUDP4(feed.accepted) {
				return "exhausted", true
			}
			if !tcpEligible && local.Complete && remote.Complete && local.OpenTCP && remote.OpenTCP {
				tcpEligible = n.IsIPv4() || tcp6Endpoint(local).IsValid() && tcp6Endpoint(remote).IsValid()
			}
			if tcpEligible && n.IsIPv4() && remote.Punch.Valid() {
				return "tcp-opening", false
			}
			if conn == nil && len(feed.accepted) > 0 && len(local.Candidates) > 0 {
				if s.id < p.ID {
					conn, err = agent.StartDial(remote.User, remote.Password)
				} else {
					conn, err = agent.StartAccept(remote.User, remote.Password)
				}
				if err != nil {
					return "agent-error", false
				}
				timeout.Reset(13 * time.Second)
				inspectTimer = time.NewTimer(1500 * time.Millisecond)
				inspect = inspectTimer.C
			}
		}
		s.mu.Lock()
		l.ice.Remote = len(feed.accepted)
		if conn != nil {
			l.ice.State = "checking"
		} else if len(local.Candidates) != 0 {
			l.ice.State = "waiting"
		}
		s.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return "closed", false
		case <-timeout.C:
			if tcpEligible {
				return "tcp-opening", false
			}
			return "timeout", punchEligible && conn != nil && hasGlobalUDP4(feed.accepted)
		case <-inspect:
			// Never abandon a peer that can still trickle a candidate.
			// A late nomination can still complete on a succeeded pair.
			if local.Complete && remote.Complete {
				pairs := agent.GetCandidatePairsStats()
				if len(pairs) > 0 && !slices.ContainsFunc(pairs, func(pair ice.CandidatePairStats) bool {
					return pair.State != ice.CandidatePairStateFailed
				}) {
					if tcpEligible {
						return "tcp-opening", false
					}
					return "exhausted", punchEligible && hasGlobalUDP4(feed.accepted)
				}
			}
			inspectTimer.Reset(500 * time.Millisecond)
		case <-gather.C:
			s.gather(p, l, user, "")
		case <-l.changed:
		case pair := <-selected:
			s.gather(p, l, user, "")
			stats, _ := agent.GetSelectedCandidatePairStats()
			return s.activatePath(p, l, n, gen, start, conn, stats.CurrentRoundTripTime*1000, pair[0], pair[1]), false
		}
	}
}
