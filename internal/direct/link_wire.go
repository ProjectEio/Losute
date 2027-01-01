package direct

import (
	"encoding/binary"
	"time"

	"losute/pkg/route"
)

const (
	linkHeader         = 8 + 1          // sequence and flags
	linkReference      = linkHeader + 8 // retained table or delta base
	compactFlag   byte = 0x80
	retainFlag    byte = 0x40
	refreshFlag   byte = 0x20
	deltaFlag     byte = 0x10
	fullPeriod         = 5 * time.Second
)

func (s *Session) appendLinks(buf []byte, to *peer, now time.Time) []byte {
	s.advertSeq++
	out := binary.BigEndian.AppendUint64(buf, s.advertSeq)
	var flags byte
	if to.advert.refresh {
		flags |= refreshFlag
	}
	return s.appendTable(append(out, flags), to, now)
}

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
	if len(b) < linkHeader {
		return 0
	}
	switch b[linkHeader-1] &^ refreshFlag {
	case retainFlag:
		return linkReference
	case compactFlag:
		if len(b) > linkHeader && b[linkHeader] < maxMembers {
			return linkHeader + route.TableSize(b[linkHeader])
		}
	case deltaFlag:
		if len(b) > linkReference && b[linkReference] > 0 && b[linkReference] < maxMembers {
			return linkReference + route.DeltaSize(b[linkReference])
		}
	}
	return 0
}

// The payload borrows the frame and is consumed before the next read.
type linkUpdate struct {
	seq, base uint64
	kind      byte
	refresh   bool
	payload   []byte
}

func decodeLinks(frame []byte) (linkUpdate, bool) {
	if len(frame) == 0 || len(frame) != linkSize(frame) {
		return linkUpdate{}, false
	}
	flags := frame[linkHeader-1]
	update := linkUpdate{
		seq:     binary.BigEndian.Uint64(frame),
		kind:    flags &^ refreshFlag,
		refresh: flags&refreshFlag != 0,
		payload: frame[linkHeader:],
	}
	if update.kind == retainFlag || update.kind == deltaFlag {
		update.base = binary.BigEndian.Uint64(update.payload)
		update.payload = frame[linkReference:]
	}
	return update, true
}
