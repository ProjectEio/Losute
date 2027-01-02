package route

import "time"

// ChannelDemand observes accepted application packets until the first
// companion is requested. A single flow with a working alternate is already
// protected. A second concurrent flow can benefit from independent writers.
type ChannelDemand struct {
	last uint32
	at   time.Time
}

func (d *ChannelDemand) Observe(p Plan, now time.Time) bool {
	if p.Flow == 0 || p.Primary == "" {
		return false
	}
	concurrent := d.last != 0 && d.last != p.Flow && now.Sub(d.at) < p.affinityWindow()
	d.last, d.at = p.Flow, now
	return p.Secondary == "" || concurrent
}

// ExpandChannels runs at feedback cadence under the same lock as Schedule.
// Grow by one writer only after every existing writer in this family has
// proved delivery. A pending or filtered path still counts towards width.
func (s *Pacer) ExpandChannels(p Plan, network string, width int, now time.Time) bool {
	if s.flows == nil || width < 2 || width > MaxChannels || p.Brake || p.draining || p.Ceiling > 0 {
		return false
	}
	var channels [MaxChannels]Sample
	var delivered float64
	for i, v := range p.Paths {
		name, index := ParseChannel(v.Name)
		if name != network {
			continue
		}
		if index < 1 || index > width || !p.eligible(v) || v.unconfirmed || p.shared(i) {
			return false
		}
		// Correlation takes several reports. Do not add another sender
		// while queue or RTT growth already exceeds ordinary variation.
		if v.Queue >= cleanJitterMS || v.MinRTT > 0 && v.RTT-v.MinRTT > max(v.Jitter, cleanJitterMS) {
			return false
		}
		channels[index-1] = v
		delivered += v.Delivery
	}
	for _, v := range channels[:width] {
		if !v.Up {
			return false
		}
	}
	// If the initial budget of the existing sockets covers the entire
	// workload, do not spend more ports on low-rate streams.
	if delivered < InitialRate*float64(width) {
		return false
	}
	return s.splitLoad(channels[:width], now)
}

func (p *Plan) shared(i int) bool {
	for j := range p.Paths {
		if j != i && p.SameBottleneck(i, j) {
			return true
		}
	}
	return false
}

// Count only continuous flows, ignoring short bursts and stale bindings.
// An idle writer receives one whole flow from the busiest writer, preferring
// the longest inter-packet gap. Never move the last flow off a writer.
func (s *Pacer) splitLoad(channels []Sample, now time.Time) bool {
	type load struct {
		count  int
		oldest *flowlet
	}
	var loads [MaxChannels]load
	lifetime := affinityWindow(channels)
	for i := range s.flows {
		for j := range s.flows[i] {
			f := &s.flows[i][j]
			if f.id == 0 || now.Sub(f.last) >= lifetime || now.Sub(f.since) < ReportInterval {
				continue
			}
			for k := range channels {
				if channels[k].Name == f.path {
					l := &loads[k]
					l.count++
					if l.oldest == nil || f.last.Before(l.oldest.last) {
						l.oldest = f
					}
					break
				}
			}
		}
	}
	var source load
	idle := ""
	for i, v := range channels {
		if loads[i].count > source.count {
			source = loads[i]
		}
		if loads[i].count == 0 {
			idle = v.Name
		} else if v.Delivery <= 0 {
			return false
		}
	}
	if source.count < 2 {
		return false
	}
	if idle != "" {
		source.oldest.path = idle
		source.oldest.spill = time.Time{}
		// A cold writer is paced at its initial rate. Allow one complete
		// feedback interval before a spill can undo the transfer.
		source.oldest.trialUntil = now.Add(2 * ReportInterval)
		return false
	}
	return len(channels) < MaxChannels
}
