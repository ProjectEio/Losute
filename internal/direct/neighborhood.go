package direct

import (
	"cmp"
	"math/bits"
	"slices"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/directory"
)

// The four bits are part of the room protocol. They do not depend on the
// numeric values or the presentation order of Pion's transport types.
type transports uint8

const (
	udp4 transports = 1 << iota
	udp6
	tcp4
	tcp6
	allTransports = udp4 | udp6 | tcp4 | tcp6
)

func transportBit(n ice.NetworkType) transports {
	switch n {
	case ice.NetworkTypeUDP4:
		return udp4
	case ice.NetworkTypeUDP6:
		return udp6
	case ice.NetworkTypeTCP4:
		return tcp4
	case ice.NetworkTypeTCP6:
		return tcp6
	}
	return 0
}

func (ns transports) breadth() int { return bits.OnesCount8(uint8(ns)) }

// Small rooms mesh eagerly. Larger rooms expand on demand.

type relayCandidate struct {
	id      string
	order   uint64
	breadth int
}

// Rank by the range of transports each member can bridge, with
// deterministic ties even when separate invitations share an order.
func compareRelayCandidates(a, b relayCandidate) int {
	return cmp.Or(cmp.Compare(b.breadth, a.breadth), cmp.Compare(a.order, b.order), cmp.Compare(a.id, b.id))
}

func (best *relayCandidate) consider(candidate relayCandidate) {
	if compareRelayCandidates(candidate, *best) < 0 {
		*best = candidate
	}
}

func (s *Session) connectRoom(self directory.Record) {
	s.bootstrapSpare = ""
	if len(s.peers) < directory.MeshSize {
		s.connectAll()
		return
	}

	me := relayCandidate{s.id, self.Order, s.networks.breadth()}
	var pool [maxMembers]relayCandidate
	choices := pool[:0]
	earlier, connected := 0, 0
	mixed := false
	for _, p := range s.peers {
		if p.absent || s.networks&p.networks == 0 {
			continue
		}
		mixed = mixed || p.networks != s.networks
		v := relayCandidate{p.ID, p.order, p.networks.breadth()}
		choices = append(choices, v)
		if compareRelayCandidates(v, me) < 0 {
			earlier++
			if !p.OnDemand {
				connected++
			}
		}
	}
	if len(choices) == 0 {
		s.connectAll()
		return
	}

	target := min(3, len(choices))
	if connected >= target {
		return
	}
	slices.SortFunc(choices, compareRelayCandidates)

	// Share each pair of parents across a group of twelve arrivals.
	// A third, more widely distributed branch survives losing both.
	// Keep existing pairs instead of reshuffling when a member leaves.
	const fanout = 12
	first := max(0, earlier-1) / fanout
	reserve := 2 + max(0, earlier-3)/(fanout/3)
	second := first + 1
	if mixed {
		// A TCP-only island may have no way to learn the UDP side's
		// candidates if both initial contacts vanish. Negotiate three
		// independent contacts up front and spread the bridge pairs.
		second = max(second, (earlier+2)/3)
		reserve = second + 1
	}
	for _, i := range [...]int{first, second, reserve} {
		if connected >= target || i >= len(choices) {
			break
		}
		p := s.peers[choices[i].id]
		if !p.OnDemand {
			continue
		}
		// Delay a homogeneous room's third check. If the first pair is
		// blocked, use this branch instead of sending every joiner to #1.
		if s.book == nil && !mixed && connected >= 2 {
			s.bootstrapSpare = p.ID
			return
		}
		s.activate(p)
		connected++
	}
}

func (s *Session) connectAll() {
	for _, p := range s.peers {
		if !p.absent {
			s.activate(p)
		}
	}
}

// Advertised transports do not guarantee ICE will succeed. Stagger extra
// attempts while the room is only partially reachable. Stop as soon as
// the routes recover, even if an earlier pair is still gathering.
func (s *Session) repairConnectivity(now time.Time) {
	if len(s.peers) < directory.MeshSize {
		s.repairAt = time.Time{}
		return
	}
	candidate := s.spareNeighbor(now)
	if candidate == nil {
		s.repairAt = time.Time{}
		return
	}
	if s.repairAt.IsZero() {
		delay := 3 * time.Second
		if candidate.ID == s.bootstrapSpare {
			delay = signalPoll
		}
		s.repairAt = now.Add(delay)
		return
	}
	if !now.Before(s.repairAt) {
		s.activate(candidate)
		s.repairAt = now.Add(2 * signalPoll)
	}
}

func (s *Session) spareNeighbor(now time.Time) *peer {
	active, missing := 0, false
	var best, uncovered relayCandidate
	var standby *peer
	for _, p := range s.peers {
		if p.absent {
			continue
		}
		if p.Plan.Primary != "" {
			if s.book == nil && p.card.Attached {
				return nil
			}
			if p.advert.current(now) {
				active++
			}
			continue
		}
		unreachable := p.ViaID == "" && p.card.Attached
		missing = missing || unreachable
		if !p.OnDemand || s.networks&p.networks == 0 || !p.card.Attached {
			continue
		}
		if s.book == nil && p.ID == s.bootstrapSpare {
			standby = p
			continue
		}
		v := relayCandidate{p.ID, p.order, p.networks.breadth()}
		if unreachable {
			uncovered.consider(v)
		}
		best.consider(v)
	}
	if s.book == nil {
		return cmp.Or(standby, s.peers[best.id])
	}
	// Two live volunteers may cover exactly the same side of a NAT
	// partition. Target missing members first. Once all such pairs
	// were tried, avoid waking unrelated leaves on a healthy mesh.
	if uncovered.id != "" {
		return s.peers[uncovered.id]
	}
	if missing && active < 2 {
		return s.peers[best.id]
	}
	return nil
}
