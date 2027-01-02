package direct

import (
	"slices"
	"time"

	"losute/internal/direct/wire"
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
	var shared wire.Slots
	for _, p := range s.peers {
		s.pick(p)
		if len(links) > 2 && overlaps(p.selected.hops, p.backup.hops) {
			shared.Add(p.slot)
		}
	}
	if shared != (wire.Slots{}) {
		update.independentStandby(shared, s.lan.prefix[3])
	}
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
func (s *Session) invalidateRoutes(removed wire.Slots) {
	for _, p := range s.peers {
		p.advert.paths = slices.DeleteFunc(p.advert.paths, func(v learnedPath) bool {
			if s.lan.bySlot[v.dst.slot] != v.dst {
				return true
			}
			for i := range len(v.Hops) {
				if removed.Has(v.Hops[i]) {
					return true
				}
			}
			return false
		})
		p.fullAt = time.Time{}
		p.advert.tableSeq, p.advert.expected = 0, 0
		p.advert.missing = wire.Slots{}
		p.advert.refresh = p.advert.tree != nil
	}
	s.routes = routeCache{}
}
