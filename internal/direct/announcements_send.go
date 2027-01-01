package direct

import (
	"encoding/binary"
	"time"

	"losute/internal/direct/wire"
)

const fullPeriod = 5 * time.Second

func (s *Session) appendLinks(buf []byte, to *peer, now time.Time) []byte {
	s.advertSeq++
	out := binary.BigEndian.AppendUint64(buf, s.advertSeq)
	var flags byte
	if to.advert.refresh {
		flags |= wire.RequestTable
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
		header[flags] |= wire.RetainTable
		return binary.BigEndian.AppendUint64(header, to.sentTable)
	}
	base := to.sentTable
	delta := recent && to.lastVersion+1 == c.version && len(c.delta) > 1 && len(c.delta)+8 < len(c.encoded)
	to.lastVersion = c.version
	to.sentTable = binary.BigEndian.Uint64(header[flags-8:])
	if delta {
		header[flags] |= wire.TableDelta
		return append(binary.BigEndian.AppendUint64(header, base), c.delta...)
	}
	to.fullAt = now
	header[flags] |= wire.FullTable
	return append(header, c.encoded...)
}
