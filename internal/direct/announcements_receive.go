package direct

import (
	"time"

	"losute/internal/direct/wire"
	"losute/pkg/route"
)

const routeTTL = 8 * interval

// All transports for a peer update the same sequenced routing table.
type announcement struct {
	tableAt            time.Time
	tableSeq, expected uint64
	refresh            bool
	missing            wire.Slots
	seq                uint64
	at                 time.Time
	paths              []learnedPath
	tree               *route.Tree
}

func (a *announcement) current(now time.Time) bool {
	return !a.at.IsZero() && now.Sub(a.at) <= routeTTL
}

// An announcement can overtake the table it references on another path.
// Only the newest announcement updates liveness and requests a full reply.
func (s *Session) readLinks(p *peer, frame []byte, now time.Time) {
	update, ok := wire.DecodeLinks(frame)
	if !ok {
		return
	}
	a := &p.advert
	if update.Seq > a.seq {
		if !a.current(now) {
			s.routes.pending = true
		}
		if update.Refresh {
			p.fullAt = time.Time{}
		}
		a.observe(update, now)
	}
	if a.applyTable(update, now) {
		s.routes.pending = true
		s.expandTable(p)
	}
}

func (a *announcement) observe(update wire.LinkUpdate, now time.Time) {
	a.seq, a.at = update.Seq, now
	if update.Kind != wire.RetainTable {
		a.expected = update.Seq
		return
	}
	a.expected = update.Base
	if a.matches(update.Base, now) {
		a.tableAt = now
	} else {
		a.refresh = true
	}
}

// applyTable reports whether the expanded paths must be rebuilt. A valid
// duplicate snapshot advances the revision without invalidating the cache.
func (a *announcement) applyTable(update wire.LinkUpdate, now time.Time) bool {
	if update.Seq != a.expected || update.Seq <= a.tableSeq {
		return false
	}
	var changed bool
	switch update.Kind {
	case wire.FullTable:
		var tree route.Tree
		if !tree.Decode(update.Payload) {
			a.refresh = true
			return false
		}
		changed = a.replaceTable(&tree, now)
	case wire.TableDelta:
		if !a.matches(update.Base, now) || !a.tree.ApplyDelta(update.Payload) {
			a.refresh = true
			return false
		}
		changed = true
	default:
		return false // References carry no table data.
	}
	a.tableAt, a.tableSeq, a.refresh = now, update.Seq, false
	return changed
}

func (a *announcement) replaceTable(tree *route.Tree, now time.Time) bool {
	if a.tableFresh(now) && *a.tree == *tree {
		return false
	}
	if a.tree == nil {
		a.tree = new(route.Tree)
	}
	*a.tree = *tree
	return true
}

func (a *announcement) tableFresh(now time.Time) bool {
	return a.tableSeq != 0 && a.tree != nil && now.Sub(a.tableAt) <= routeTTL
}

func (a *announcement) matches(seq uint64, now time.Time) bool {
	return a.tableSeq == seq && a.tableFresh(now)
}

// A table may arrive before the corresponding roster entries. Cache it
// and re-expand only when a previously unknown slot joins the local book.
func (s *Session) expandTable(p *peer) {
	a := &p.advert
	a.missing = wire.Slots{}
	previous := a.paths
	a.paths = a.paths[:0]
	known := func(slot byte) bool {
		if s.lan.bySlot[slot] != nil {
			return true
		}
		a.missing.Add(slot)
		return false
	}
	a.tree.Walk(p.slot, s.lan.prefix[3], known, func(slot byte, v route.Vector) {
		a.paths = append(a.paths, learnedPath{dst: s.lan.bySlot[slot], Vector: v})
	})
	// Release departed peers without clearing paths we just overwrote.
	if len(a.paths) < len(previous) {
		clear(previous[len(a.paths):])
	}
}
