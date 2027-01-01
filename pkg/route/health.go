package route

import "time"

// A small heartbeat can survive a payload black hole. Require both actual
// writes and fresh reports from the receiver before taking a path out of
// rotation. A failed test gets a longer cooldown. Idle paths stay available.
type dataHealth struct {
	first, last, until, nextCheck   time.Time
	retryBy                         time.Time
	frameBytes                      int
	writes, empty, failures, checks int
}

func (h *dataHealth) sent(at time.Time, size int) {
	if at.Before(h.until) {
		return // a previously queued write cannot start a new trial
	}
	if h.first.IsZero() || at.Sub(h.last) > time.Second {
		h.first, h.writes, h.empty, h.frameBytes = at, 0, 0, 0
	}
	h.frameBytes = max(h.frameBytes, size)
	h.last = at
	h.writes++
}

func (h *dataHealth) feedback(at time.Time, base Sample, f Report) bool {
	if !base.Up || f.Delivery > 0 {
		*h = dataHealth{}
		return false
	}
	if at.Before(h.until) {
		return true
	}
	if h.first.IsZero() || at.Sub(h.last) > time.Second {
		return false
	}
	h.empty++
	budget := time.Duration((3*base.RTT + 4*base.Jitter) * float64(time.Millisecond))
	wait := max(450*time.Millisecond, budget)
	reports := 3
	fast := h.writes >= 6 && base.RTT > 0 && base.RTT <= 75 && base.Jitter <= 10 && base.Loss < .025
	if fast {
		wait, reports = max(200*time.Millisecond, budget), 2
	} else if base.Loss > .05 || base.Jitter > 20 {
		reports = 5
	}
	if h.writes >= 3 && h.empty >= reports && at.Sub(h.first) >= wait {
		h.until = at.Add(6 * time.Second << min(h.failures, 1))
		h.nextCheck = at.Add(650 * time.Millisecond)
		h.retryBy, h.checks = time.Time{}, 0
		if fast {
			h.nextCheck = at.Add(150 * time.Millisecond)
			h.retryBy = at.Add(15 * time.Second)
		}
		h.failures++
		h.first = time.Time{}
		return true
	}
	return false
}

func (c *Controller) Sent(at time.Time, frameBytes int) { c.health.sent(at, frameBytes) }

// CheckSize upgrades an occasional existing ping to match an unsuccessful
// frame. Only the matching pong may shorten the data-path cooldown.
func (c *Controller) CheckSize(at time.Time) int {
	h := &c.health
	if !at.Before(h.until) || at.Before(h.nextCheck) {
		return 0
	}
	// Two previous full-size checks have gone unanswered. Avoid routing
	// back into a persistent black hole at the first cooldown boundary.
	// A finite deadline still allows retries if only probes are filtered.
	if h.checks >= 2 && h.retryBy.After(h.until) {
		h.until = h.retryBy
	}
	h.checks++
	h.nextCheck = at.Add(time.Second)
	return h.frameBytes
}

func (c *Controller) CheckPassed() { c.health = dataHealth{} }

// Feedback is called exactly once per received report. A missing report
// must never be interpreted as an acknowledgement of zero bytes.
func (c *Controller) Feedback(now time.Time, base Sample, f Report, capBps float64) Sample {
	base.Stalled = c.health.feedback(now, base, f)
	// Protect new packets on a standby while collecting enough evidence
	// to suspend the primary. Wait at least one RTT plus ordinary jitter.
	h := &c.health
	budget := time.Duration((base.RTT + 2*base.Jitter) * float64(time.Millisecond))
	base.unconfirmed = !base.Stalled && h.writes >= 3 && h.empty > 0 && !h.first.IsZero() &&
		now.Sub(h.last) < 250*time.Millisecond && now.Sub(h.first) >= max(60*time.Millisecond, budget)
	return c.Update(base, f, capBps)
}

// A missing window may have contained all acknowledgements for a burst.
// Require new writes before another failure decision. Keep existing cooldowns.
func (c *Controller) MissingFeedback() {
	c.delayed = false
	c.health.first = time.Time{}
	c.health.writes, c.health.empty = 0, 0
}

func (c *Controller) Tick(now time.Time, base Sample) Sample {
	c.MissingFeedback()
	if !base.Up {
		c.health = dataHealth{}
	}
	base.unconfirmed = false
	base.Stalled = now.Before(c.health.until)
	return c.Update(base, Report{}, 0)
}

// Pressure combines observations from distinct transports leaving one
// machine. It does not require knowing the link speed or physical topology.
type Pressure struct {
	latest   time.Time
	queued   int
	highLoss int
	tailDrop bool
	inflated bool
	buffered int
}

func (p *Pressure) Add(at time.Time, v Sample) {
	if !v.Up || v.Stalled || v.Delivery <= 0 {
		return
	}
	if at.After(p.latest) {
		p.latest = at
	}
	// One path with rising RTT warrants caution.
	if v.MinRTT > 0 && v.RTT-v.MinRTT > max(25, 1.5*v.Jitter) {
		p.inflated = true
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
	if p.inflated {
		g.caution = at.Add(4 * time.Second)
	}
	if p.buffered >= 2 {
		g.drain = at.Add(250 * time.Millisecond)
	}
	if p.queued < 2 {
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
	strict := p.tailDrop || p.buffered >= 2 || p.highLoss < p.queued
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

func (g *UplinkGuard) Active(at time.Time) bool   { return at.Before(g.until) }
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
		if !at.Before(g.strictUntil) && p.M > 0 {
			p.M, p.Duplicate = 1, false
		} else {
			p.dropRedundancy()
		}
		p.Brake = true
	}
	return p
}
