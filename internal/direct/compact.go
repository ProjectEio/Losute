package direct

import (
	"encoding/binary"
	"time"

	"losute/pkg/route"
)

const (
	compactFlag byte = 0x80
	retainFlag  byte = 0x40
	refreshFlag byte = 0x20
	deltaFlag   byte = 0x10
	fullPeriod       = 5 * time.Second
)

// The transports to a neighbor share one sequence space. A delta names
// the exact version it modifies. Never chain across a missed local version.
func (s *Session) appendTable(header []byte, to *peer, now time.Time) []byte {
	s.refreshRoutes(now)
	c := &s.routes
	flags := len(header) - 1
	recent := now.Sub(to.fullAt) < fullPeriod
	if recent && to.lastVersion == c.version {
		header[flags] |= retainFlag
		return binary.BigEndian.AppendUint64(header, to.sentTable)
	}
	base := to.sentTable
	delta := recent && to.lastVersion+1 == c.version && len(c.delta) > 1 && len(c.delta)+8 < len(c.encoded)
	to.lastVersion = c.version
	to.sentTable = binary.BigEndian.Uint64(header[flags-8:])
	if delta {
		header[flags] |= deltaFlag
		return append(binary.BigEndian.AppendUint64(header, base), c.delta...)
	}
	to.fullAt = now
	header[flags] |= compactFlag
	return append(header, c.encoded...)
}

func linkSize(b []byte) int {
	if len(b) < 9 {
		return 0
	}
	switch b[8] &^ refreshFlag {
	case retainFlag:
		return 17
	case compactFlag:
		if len(b) >= 10 && b[9] < maxMembers {
			return 9 + route.TableSize(b[9])
		}
	case deltaFlag:
		if len(b) >= 18 && b[17] > 0 && b[17] < maxMembers {
			return 17 + route.DeltaSize(b[17])
		}
	}
	return 0
}

// A newer table reference can overtake a full update on another transport. A late
// update remains usable only when it exactly matches the reference.
func (s *Session) readLinks(p *peer, b []byte, now time.Time) {
	if len(b) == 0 || len(b) != linkSize(b) {
		return
	}
	seq, flags := binary.BigEndian.Uint64(b), b[8]
	a := &p.advert
	if seq > a.seq {
		if !a.current(now) {
			s.routes.pending = true
		}
		a.seq, a.at = seq, now
		if flags&refreshFlag != 0 {
			p.fullAt = time.Time{}
		}
		if flags&retainFlag != 0 {
			a.expected = binary.BigEndian.Uint64(b[9:])
			if a.matches(a.expected, now) {
				a.tableAt = now
			} else {
				a.refresh = true
			}
			return
		}
		a.expected = seq
	}
	if seq != a.expected || seq <= a.tableSeq {
		return
	}
	switch {
	case flags&compactFlag != 0:
		var tree route.Tree
		if !tree.Decode(b[9:]) {
			a.refresh = true
			return
		}
		if a.tree == nil {
			a.tree = new(route.Tree)
		} else if a.tableSeq != 0 && now.Sub(a.tableAt) <= routeTTL && *a.tree == tree {
			a.tableAt, a.tableSeq, a.refresh = now, seq, false
			return
		}
		*a.tree = tree
	case flags&deltaFlag != 0:
		if !a.matches(binary.BigEndian.Uint64(b[9:]), now) || !a.tree.ApplyDelta(b[17:]) {
			a.refresh = true
			return
		}
	default:
		return
	}
	a.tableAt, a.tableSeq = now, seq
	a.refresh = false
	s.routes.pending = true
	s.expandTable(p)
}

func (a *announcement) matches(seq uint64, now time.Time) bool {
	return seq != 0 && a.tree != nil && a.tableSeq == seq && now.Sub(a.tableAt) <= routeTTL
}

// A table may arrive before the corresponding roster entries. Cache it
// and re-expand only when a previously unknown slot joins the local book.
func (s *Session) expandTable(p *peer) {
	a := &p.advert
	a.missing = targets{}
	clear(a.paths)
	a.paths = a.paths[:0]
	known := func(slot byte) bool {
		if s.lan.bySlot[slot] != nil {
			return true
		}
		a.missing.add(slot)
		return false
	}
	a.tree.Walk(p.slot, s.lan.prefix[3], known, func(slot byte, v route.Vector) {
		a.paths = append(a.paths, learnedPath{dst: s.lan.bySlot[slot], Vector: v})
	})
}
