package direct

import (
	"strings"
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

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
func (u *routeUpdate) independentStandby(shared wire.Slots, self byte) {
	var replaced wire.Slots
	for i := range u.sources[:u.count] {
		link := &u.sources[i]
		for j := range link.via.advert.paths {
			v := &link.via.advert.paths[j]
			dst := v.dst
			if !shared.Has(dst.slot) {
				continue
			}
			if overlaps(dst.selected.hops, v.Hops) {
				continue
			}
			alt := link.path(self, v, link.first.Through(v.Leg))
			if replaced.Has(dst.slot) && !alt.BetterThan(dst.backup.Hop, "") {
				continue
			}
			dst.backup, dst.BackupRTT = alt, alt.RTT
			replaced.Add(dst.slot)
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
