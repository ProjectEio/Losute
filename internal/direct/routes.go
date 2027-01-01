package direct

import (
	"slices"
	"strings"
	"time"

	"losute/pkg/route"
)

// Each usable neighbor contributes one path per destination. The candidate
// and its backup have different first hops and are kept outside the UI view.
type learnedPath struct {
	dst *peer
	route.Vector
}

type forwardingPath struct {
	route.Hop
	hops string
}

type routePair struct{ best, other forwardingPath }

func (r *routePair) add(v forwardingPath, previous string) {
	if v.BetterThan(r.best.Hop, previous) {
		r.best, r.other = v, r.best
		return
	}
	if v.BetterThan(r.other.Hop, previous) {
		r.other = v
	}
}

type routeCache struct {
	tree           route.Tree
	version        uint64
	pending        bool
	encoded, delta []byte
	at             time.Time
}

// Suppress noise in otherwise stable paths. Loss of reachability, a
// permission change or a new parent is always published immediately.
func (c *routeCache) update(next *route.Tree, now time.Time) {
	if c.tree.SameTopology(next) {
		age := now.Sub(c.at)
		if age < 3*interval || age < fullPeriod && !c.tree.MetricsChanged(next) {
			return
		}
	}
	c.encoded = next.AppendTo(c.encoded[:0])
	c.delta = next.AppendDelta(c.delta[:0], &c.tree)
	c.tree = *next
	c.at = now
	c.version++
}

const routeRefresh = 20 * time.Millisecond

// Coalesce concurrent announcements, but apply accepted changes before
// the next data packet or outbound advertisement can use an old branch.
func (s *Session) refreshRoutes(now time.Time) {
	if s.routes.pending || now.Sub(s.lastRoute) >= routeRefresh {
		s.reroute(now)
	}
}

// The two local paths are chosen independently of the exported metrics.
// Keep source prices fixed throughout one decision.
type relaySource struct {
	via     *peer
	first   route.Leg
	penalty float64
}

type routeUpdate struct {
	table   route.Export
	sources [maxMembers]relaySource
	count   int
}

func (s *Session) reroute(now time.Time) {
	s.lastRoute = now
	s.routes.pending = false
	var update routeUpdate
	update.collect(s.peers, now)
	links := update.sources[:update.count]
	for i := range links {
		update.learn(&links[i], s.lan.prefix[3])
	}
	s.routes.update(update.table.Finish(), now)
	var shared targets
	for _, p := range s.peers {
		s.pick(p)
		if len(links) > 2 && overlaps(p.selected.hops, p.backup.hops) {
			shared.add(p.slot)
		}
	}
	if shared != (targets{}) {
		update.independentStandby(shared, s.lan.prefix[3])
	}
}

// A stale announcement cannot introduce new routes. A current direct link
// remains usable even while its next complete routing table is pending.
func (u *routeUpdate) collect(peers map[string]*peer, now time.Time) {
	var load [maxMembers + 1]byte
	total := 0
	for _, p := range peers {
		if hops := p.selected.hops; len(hops) > 0 {
			load[hops[0]]++
			total++
		}
		a := &p.advert
		if p.Plan.Primary == "" || !a.current(now) {
			continue
		}
		first := p.pacer.RelayLeg(p.Plan, now)
		if first.Cost <= 0 {
			continue
		}
		u.table.Direct(p.slot, first, p.Plan.Primary)
		if now.Sub(a.tableAt) > routeTTL {
			continue
		}
		// Slot reuse invalidates the raw table until the next full snapshot.
		if a.tableSeq != 0 {
			u.table.Source(p.slot, a.tree)
		}
		u.sources[u.count] = relaySource{via: p, first: first}
		u.count++
	}
	if u.count == 0 {
		return
	}
	share := (total + u.count - 1) / u.count
	for i := range u.sources[:u.count] {
		link := &u.sources[i]
		link.penalty = route.LoadPenalty(int(load[link.via.slot]), share)
	}
}

func (link *relaySource) path(self byte, v *learnedPath, leg route.Leg) forwardingPath {
	p, dst := link.via, v.dst
	leg.Cost += link.penalty + route.RelayAffinity(self, dst.slot, p.slot)
	if p.ID == dst.ViaID {
		leg.Cost = max(1, leg.Cost-route.HopHysteresis)
	}
	return forwardingPath{Hop: route.Hop{Via: p.ID, Leg: leg}, hops: v.Hops}
}

func (u *routeUpdate) learn(link *relaySource, self byte) {
	for i := range link.via.advert.paths {
		v := &link.via.advert.paths[i]
		dst := v.dst
		leg := link.first.Through(v.Leg)
		u.table.Learn(dst.slot, v.Vector, leg)
		// Only the current hop can receive a discount. All other local
		// adjustments raise the cost, so a leg already behind both
		// choices cannot displace them. Still export it independently.
		standby := &dst.candidates.other
		if standby.Via != "" && leg.Cost > standby.Cost && dst.ViaID != link.via.ID {
			continue
		}
		dst.candidates.add(link.path(self, v, leg), dst.ViaID)
	}
}

// Only rooms with three or more volunteers and overlapping first choices
// need a second pass. Keep the original standby if every path shares a hop.
func (u *routeUpdate) independentStandby(shared targets, self byte) {
	var replaced targets
	for i := range u.sources[:u.count] {
		link := &u.sources[i]
		for j := range link.via.advert.paths {
			v := &link.via.advert.paths[j]
			dst := v.dst
			if !shared.has(dst.slot) {
				continue
			}
			if overlaps(dst.selected.hops, v.Hops) {
				continue
			}
			alt := link.path(self, v, link.first.Through(v.Leg))
			if replaced.has(dst.slot) && !alt.BetterThan(dst.backup.Hop, "") {
				continue
			}
			dst.backup, dst.BackupRTT = alt, alt.RTT
			replaced.add(dst.slot)
		}
	}
}

func overlaps(a, b string) bool {
	if len(b) < len(a) {
		a, b = b, a
	}
	for i := range len(a) {
		if strings.IndexByte(b, a[i]) >= 0 {
			return true
		}
	}
	return false
}

func (s *Session) pick(dst *peer) {
	best, backup := dst.candidates.best, dst.candidates.other
	dst.candidates = routePair{}
	if best.Via != "" && best.Prefer(dst.Plan.Leg(), dst.ViaID).Via == "" {
		backup, best = best, forwardingPath{}
	}
	if dst.selected.hops != best.hops {
		dst.Switches++
	}
	dst.selected, dst.backup = best, backup
	dst.ViaID, dst.ViaRTT, dst.BackupRTT = best.Via, best.RTT, backup.RTT
}

// A new occupant must never inherit the old occupant's transit routes.
// A later full advertisement installs routes for the current roster.
func (s *Session) invalidateRoutes(removed targets) {
	for _, p := range s.peers {
		p.advert.paths = slices.DeleteFunc(p.advert.paths, func(v learnedPath) bool {
			if s.lan.bySlot[v.dst.slot] != v.dst {
				return true
			}
			for i := range len(v.Hops) {
				if removed.has(v.Hops[i]) {
					return true
				}
			}
			return false
		})
		p.fullAt = time.Time{}
		p.advert.tableSeq, p.advert.expected = 0, 0
		p.advert.missing = targets{}
		p.advert.refresh = p.advert.tree != nil
	}
	s.routes = routeCache{}
}
