package direct

import (
	"net"
	"slices"
	"time"

	"github.com/pion/ice/v4"
)

const (
	gatherBudget    = 5 * time.Second
	firstInspection = 1500 * time.Millisecond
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

// One generation owns an agent and one cumulative feed. Candidate callbacks
// publish offers under Session.mu. Only the check loop touches this state.
type pairChecks struct {
	agent                      *ice.Agent
	network                    ice.NetworkType
	generation                 int
	feed                       remoteFeed
	conn                       *ice.Conn
	punchEligible, tcpEligible bool
	responseBudget             time.Duration
}

func (c *pairChecks) update(s *Session, p *peer, local, remote offer) (string, bool) {
	if local.Complete && len(local.Candidates) == 0 {
		return "no-local", false
	}
	if remote.Generation != c.generation {
		return "", false
	}
	c.feed.apply(s, c.network, remote, c.agent.AddRemoteCandidate)
	if local.Complete && remote.Complete && len(c.feed.accepted) == 0 {
		return "no-remote", false
	}
	if c.punchEligible && local.Complete && remote.Punch.Valid() && hasGlobalUDP4(c.feed.accepted) {
		return "exhausted", true
	}
	if !c.tcpEligible && local.Complete && remote.Complete && local.OpenTCP && remote.OpenTCP {
		c.tcpEligible = c.network.IsIPv4() || tcp6Endpoint(local).IsValid() && tcp6Endpoint(remote).IsValid()
	}
	if c.tcpEligible && c.network.IsIPv4() && remote.Punch.Valid() {
		return "tcp-opening", false
	}
	if c.conn == nil && len(c.feed.accepted) != 0 && len(local.Candidates) != 0 {
		start := c.agent.StartAccept
		if s.id < p.ID {
			start = c.agent.StartDial
		}
		conn, err := start(remote.User, remote.Password)
		if err != nil {
			return "agent-error", false
		}
		c.conn = conn
	}
	return "", false
}

func (c *pairChecks) finish(reason string) (string, bool) {
	if c.tcpEligible {
		return "tcp-opening", false
	}
	return reason, c.punchEligible && c.conn != nil && hasGlobalUDP4(c.feed.accepted)
}

// An empty table or a succeeded pair awaiting nomination is still pending.
func allPairsFailed(pairs []ice.CandidatePairStats) bool {
	return len(pairs) > 0 && !slices.ContainsFunc(pairs, func(pair ice.CandidatePairStats) bool {
		return pair.State != ice.CandidatePairStateFailed
	})
}

// Inspect only completed offers. Give late candidates their own check budget
// and leave even one-way connectivity to ICE for peer-reflexive nomination.
func (c *pairChecks) exhausted(pairs []ice.CandidatePairStats) bool {
	if allPairsFailed(pairs) {
		return true
	}
	if !c.punchEligible || len(pairs) == 0 || !hasGlobalUDP4(c.feed.accepted) {
		return false
	}
	// Base the decision on time actually spent checking each pair. A
	// burst of requests is not evidence of sustained silence.
	window := max(firstInspection/2, 2*min(c.responseBudget, gatherBudget/2))
	for _, pair := range pairs {
		if pair.State == ice.CandidatePairStateFailed {
			continue
		}
		if pair.State != ice.CandidatePairStateInProgress || pair.FirstRequestTimestamp.IsZero() ||
			pair.LastRequestTimestamp.Sub(pair.FirstRequestTimestamp) < window ||
			pair.RequestsReceived != 0 || pair.ResponsesReceived != 0 {
			return false
		}
	}
	return true
}

func (s *Session) checkPairs(p *peer, l *path, n ice.NetworkType, gen int, start time.Time, user string, agent *ice.Agent, selected <-chan [2]string) (string, bool) {
	checks := pairChecks{
		agent: agent, network: n, generation: gen,
		punchEligible: n == ice.NetworkTypeUDP4 && s.plan.Load().IPv4.UDPCount() > 0,
	}
	timeout := time.NewTimer(25 * time.Second)
	defer timeout.Stop()
	gather := time.NewTimer(gatherBudget)
	defer gather.Stop()
	var inspect *time.Timer
	var tick <-chan time.Time
	defer func() {
		if inspect != nil {
			inspect.Stop()
		}
	}()
	for {
		s.mu.Lock()
		local, remote := l.local, l.remote
		obsolete := s.obsolete(l, gen)
		s.mu.Unlock()
		if obsolete {
			return "restart", false
		}
		if state, punch := checks.update(s, p, local, remote); state != "" {
			return state, punch
		}
		if checks.conn != nil && inspect == nil {
			timeout.Reset(13 * time.Second)
			inspect = time.NewTimer(firstInspection)
			tick = inspect.C
		}
		s.mu.Lock()
		l.ice.Remote = len(checks.feed.accepted)
		if checks.conn != nil {
			l.ice.State = "checking"
		} else if len(local.Candidates) != 0 {
			l.ice.State = "waiting"
		}
		s.mu.Unlock()
		select {
		case <-p.ctx.Done():
			return "closed", false
		case <-timeout.C:
			return checks.finish("timeout")
		case <-tick:
			// A peer can still trickle candidates until both offers complete.
			if local.Complete && remote.Complete && checks.inspect(s, p) {
				return checks.finish("exhausted")
			}
			inspect.Reset(500 * time.Millisecond)
		case <-gather.C:
			s.gather(p, l, user, "")
		case <-l.changed:
		case pair := <-selected:
			s.gather(p, l, user, "")
			stats, _ := agent.GetSelectedCandidatePairStats()
			return s.activatePath(p, l, n, gen, start, checks.conn, stats.CurrentRoundTripTime*1000, pair[0], pair[1]), false
		}
	}
}

// Snapshot the current primary at inspection time. A vanished primary
// must not leave the next generation waiting on a stale delay estimate.
func (c *pairChecks) inspect(s *Session, p *peer) bool {
	s.mu.Lock()
	c.responseBudget = 0
	if len(p.Plan.Paths) > 0 {
		c.responseBudget = p.Plan.Paths[0].ResponseBudget()
	}
	s.mu.Unlock()
	return c.exhausted(c.agent.GetCandidatePairsStats())
}
