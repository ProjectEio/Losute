package route

import "time"

// Reassign moves an admitted frame to a live writer. Its shared uplink
// reservation was already charged. Only the new writer's debt changes.
func (s *Pacer) Reassign(pkt Packet, next Sample, now time.Time) (Packet, bool) {
	if !next.Up || next.Stalled || now.After(pkt.Deadline) || len(pkt.Frame) > header+next.ShardLimit() {
		return Packet{}, false
	}
	i := s.slot(next.Name, now)
	if i < 0 {
		return Packet{}, false
	}
	at := pkt.At
	if now.After(at) {
		at = now
	}
	if reserved := s.paths[i]; reserved.name == next.Name && reserved.next.After(at) {
		at = reserved.next
	}
	if at.After(pkt.Deadline) {
		return Packet{}, false
	}
	duration := time.Duration(float64(len(pkt.Frame)+Overhead) / next.rate() * float64(time.Second))
	s.paths[i] = reservation{name: next.Name, next: at.Add(duration)}
	pkt.Path, pkt.At = next.Name, at
	return pkt, true
}
