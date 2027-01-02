package route

import "time"

// Pressure combines observations from distinct transports leaving one
// machine. It does not require knowing the link speed or physical topology.
type Pressure struct {
	latest         time.Time
	active, queued int
	highLoss       int
	tailDrop       bool
	inflated       int
	buffered       int
}

func (p *Pressure) Add(at time.Time, v Sample) {
	if !v.Up || v.Stalled || v.Delivery <= 0 {
		return
	}
	p.active++
	if at.After(p.latest) {
		p.latest = at
	}
	// One path with rising RTT warrants caution.
	if v.MinRTT > 0 && v.RTT-v.MinRTT > max(25, 1.5*v.Jitter) {
		p.inflated++
	}
	// On quiet links the first few milliseconds of persistent queueing
	// are already meaningful. Require stronger evidence on jittery links.
	early := v.Queue >= 8 && (v.Loss > .15 || v.Jitter < 10)
	if v.tailDrop || v.Queue >= 16 || early {
		p.queued++
		if v.Loss >= .15 {
			p.highLoss++
		}
		if v.Queue >= 12 && v.Jitter < 10 {
			p.buffered++
		}
		p.tailDrop = p.tailDrop || v.tailDrop
	}
}

// A busy sender can refresh its budget many times per report. Date each
// observation by delivery feedback so those refreshes cannot extend a
// brake or count as separate clean windows.
type UplinkGuard struct {
	last, clearSince   time.Time
	until, strictUntil time.Time
	caution, drain     time.Time
}

func (g *UplinkGuard) Observe(p Pressure) {
	at := p.latest
	if at.IsZero() {
		g.clearSince = time.Time{}
		return
	}
	if at.Before(g.last) {
		return
	}
	g.last = at
	// A minority of independent destinations cannot establish a
	// machine-wide bottleneck. Require a majority of active observations.
	quorum := max(2, p.active/2+1)
	if p.inflated > 0 && p.inflated*2 >= p.active {
		g.caution = at.Add(4 * time.Second)
	}
	if p.buffered >= quorum {
		g.drain = at.Add(250 * time.Millisecond)
	}
	if p.queued < quorum {
		g.recover(at, p.queued == 0)
		return
	}
	g.clearSince = time.Time{}
	hold := 750 * time.Millisecond
	if p.tailDrop {
		hold *= 2
	}
	end := at.Add(hold)
	if end.After(g.until) {
		g.until = end
	}
	// Keep one parity shard only when all busy paths are lossy and
	// neither tail drops nor a common low-jitter queue explain the loss.
	strict := p.tailDrop || p.buffered >= quorum || p.highLoss < p.queued
	if strict && end.After(g.strictUntil) {
		g.strictUntil = end
	}
}

func (g *UplinkGuard) recover(at time.Time, clear bool) {
	if !clear || !g.Active(at) {
		g.clearSince = time.Time{}
		return
	}
	if g.clearSince.IsZero() {
		g.clearSince = at
		return
	}
	if at.Sub(g.clearSince) >= 150*time.Millisecond {
		g.until, g.strictUntil = time.Time{}, time.Time{}
	}
}

func (g *UplinkGuard) Active(at time.Time) bool { return at.Before(g.until) }

func (g *UplinkGuard) Cautious(at time.Time) bool { return at.Before(g.caution) }

// Shed speculative copies before applying the normal per-path pacer.
// No fixed ceiling is imposed on application data.
func (g *UplinkGuard) Apply(at time.Time, p Plan) Plan {
	if p.Primary == "" {
		return p
	}
	if g.Cautious(at) {
		p.Cautious = true
		if p.M > 0 {
			p.Duplicate = false
		}
	}
	p.draining = at.Before(g.drain)
	if g.Active(at) {
		if !at.Before(g.strictUntil) && p.M > 0 && p.K > 1 {
			p.M, p.Duplicate, p.WindowFEC = 1, false, false
		} else {
			p.dropRedundancy()
		}
		p.Brake = true
	}
	return p
}
