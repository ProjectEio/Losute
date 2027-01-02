package route

import "time"

const peakLifetime = 4 * time.Second

// deliveryPeak tracks the last clean delivery maximum across brief fades.
type deliveryPeak struct {
	rate float64
	at   time.Time
}

func (p *deliveryPeak) observe(now time.Time, rate float64) {
	if p.at.IsZero() || now.Sub(p.at) > peakLifetime || rate >= p.rate {
		p.rate, p.at = rate, now
	}
}

type serviceProbe struct {
	holdReports int
	stepDown    bool
}

// Count only loss common to both reports as erased wire load. A dropping
// policer has no queue and must prove higher net delivery.
func (c *Controller) confirmedService(prev Sample, f Report) float64 {
	supported := min(f.Delivery, prev.Delivery)
	if c.policed {
		return supported
	}
	supported /= max(.5, 1-min(f.Loss, prev.Loss))
	if c.meter.rate > 0 {
		return min(supported, c.meter.rate)
	}
	return supported
}

// An isolated compressed report cannot erase a learned bottleneck.
func (c *Controller) growth(v, prev Sample, f Report, wasLoaded bool) float64 {
	clearQueue := v.Queue < 3 && c.previousQueue < 3
	warmPeak := c.meter.rate > 0 && !c.now.IsZero() && !c.peak.at.IsZero() && c.now.Sub(c.peak.at) < peakLifetime
	if c.service > 0 {
		if gain, limited := c.serviceGain(v, prev, f, clearQueue, warmPeak); limited {
			return gain
		}
	}
	// Short-window peak recovery: after breaking out of a genuine cliff,
	// sine trough, or brief handover (<4s) where rate fell well below recent
	// confirmed peak (>1.5x), accelerate back toward 85% of peak once clear.
	if v.Queue < 3 && wasLoaded && !v.Late && warmPeak && c.peak.rate > c.rate*1.50 {
		return min(1.0, c.peak.rate*.85/c.rate-1)
	}
	if clearQueue && v.Jitter < cleanJitterMS && v.Loss < .02 && prev.Up && prev.Loss < .02 && prev.Jitter < cleanJitterMS && wasLoaded {
		// Once near a measured bottleneck, a full doubling would inject a
		// complete report interval of surplus traffic before any feedback.
		if v.MinRTT > 0 && v.ResponseBudget() > 0 && c.recent[2] > 0 {
			return min(1, float64(MaxQueue)/float64(max(c.meter.period/2, v.ResponseBudget())))
		}
		return 1
	}
	// Low relative-jitter WAN startup: a long-RTT path (e.g. 124ms RTT
	// with 8ms jitter = 6% relative variation) with zero queue and low fresh
	// loss (<5%) should ramp cleanly before hitting its first bottleneck
	// (c.service == 0) rather than crawling for 3.5s at 20%/tick.
	if clearQueue && c.service == 0 && c.meter.rate > 0 && wasLoaded && prev.Up && !v.Late && !prev.Late &&
		v.MinRTT >= 50 && !v.tailDrop && f.Loss < .05 && max(v.Jitter, prev.Jitter) <= v.MinRTT*.12 && f.Queue < 8 {
		return .65
	}
	return c.variableGain(v, prev, f, clearQueue, wasLoaded)
}

func (c *Controller) serviceGain(v, prev Sample, f Report, clearQueue, warmPeak bool) (float64, bool) {
	recovering := warmPeak && !c.policed && c.peak.rate > c.service*1.5 && v.Queue < 4
	if c.rate < c.service {
		// On volatile links (peak > 1.5*trough) restore immediately once
		// queue drains; on steady links require two clear ticks so in-flight
		// drain packets never re-bloat bufferbloat FIFOs.
		if recovering {
			return c.service/c.rate - 1, true
		}
		if clearQueue && c.meter.rate > 0 {
			return min(.75, c.service/c.rate-1), true
		}
		return min(probeHeadroom, c.service/c.rate-1), true
	}
	// High-volatility fast breakout: if this link recently delivered
	// >=1.5x the trough c.service (<4s ago) and is not a dropping policer,
	// probe boldly as soon as the queue clears (v.Queue < 4).
	if recovering {
		if c.confirmedService(prev, f) > c.service*1.04 || f.Delivery > c.service*1.12 {
			c.service, c.policed = 0, false
			c.serviceProbe = serviceProbe{}
		} else {
			target := min(c.peak.rate*.65, c.service*1.65)
			return max(0, target/c.rate-1), true
		}
	} else {
		if !clearQueue {
			if c.rate > c.service*1.04 && v.Queue >= 4 {
				c.serviceProbe.stepDown = true
			}
			return 0, true
		}
		// One probe outstanding. Over two reports and a return trip,
		// surplus bytes must fit in the existing queue budget. Use
		// ReportInterval (not 50ms period) so steady-state links don't
		// overshoot by +21% every probe and bloat bufferbloat FIFOs.
		horizon := 2*ReportInterval + v.ResponseBudget()
		frac := min(probeHeadroom, max(.10, float64(MaxQueue)/float64(horizon)))
		margin := c.service * frac
		// Account for one straddling packet (quantum) so short 50ms windows
		// never falsely clear c.service on a constant-capacity bottleneck.
		breakout := max(margin/2, c.meter.quantum())
		if c.confirmedService(prev, f) <= c.service+breakout {
			if c.rate >= c.service+margin*.85 {
				c.serviceProbe.holdReports++
				if c.serviceProbe.holdReports >= 2 && v.Queue >= 2 {
					c.serviceProbe.stepDown = true
				}
			}
			return max(0, (c.service+margin)/c.rate-1), true
		}
		c.service, c.policed = 0, false
		c.serviceProbe = serviceProbe{}
	}
	return 0, false
}

func (c *Controller) variableGain(v, prev Sample, f Report, clearQueue, wasLoaded bool) float64 {
	const normalGrowth = .08
	impaired := v.Loss > 0 || prev.Loss > 0 || f.Reordered != 0 || prev.Reordered != 0
	// Isolated loss cannot justify an aggressive probe. Repeated evidence
	// of service under load distinguishes sustained loss from a transient.
	steady := c.recent[2] > 0 && (c.meter.rate > 0 || prev.Loss > 0 && f.Loss > 0)
	if !clearQueue || !wasLoaded || !prev.Up || v.Late || prev.Late || v.MinRTT <= 0 || impaired && !steady {
		return normalGrowth
	}
	// Limit acceleration to the fraction of a probe's response budget
	// accounted for by propagation. More variation leaves less headroom.
	jitter := max(v.Jitter, prev.Jitter)
	noiseCap := max(cleanJitterMS, min(jitter, v.MinRTT))
	// On live jittery wireless paths with zero adjusted queue (v.Queue == 0),
	// raw transit variation inside 1.6*jitter is noise, not congestion.
	if c.meter.rate > 0 && v.Queue == 0 && c.previousQueue == 0 {
		noiseCap = max(noiseCap, 1.6*jitter)
	}
	if f.Queue > noiseCap {
		return normalGrowth
	}
	// At saturation, a single extra report's worth of writes must fit
	// inside the pacer's existing latency budget.
	brisk := c.meter.rate > 0 && v.Queue == 0 && c.previousQueue == 0 && !isTCP(v.Name) && (jitter >= 12 || c.rate < 500000)
	headroom := probeHeadroom
	v.Jitter, v.RTT = jitter, max(v.RTT, v.MinRTT)
	// Consecutive full writes without a standing queue can probe once
	// per response horizon, even with random erasures on the path.
	if c.recent[2] > 0 && f.Queue < cleanJitterMS && denseSample(c.meter.rate) {
		if f.Loss == 0 && f.Reordered == 0 && f.Jitter < cleanJitterMS && !isTCP(v.Name) {
			// A drained forward path can still have a high RTT deviation
			// from the old queue. Use fresh transit variation for this probe.
			v.Jitter = f.Jitter
		}
		headroom = float64(MaxQueue) / float64(max(MinReportInterval, v.ResponseBudget()))
	} else if brisk {
		// On live high-jitter mobile/HSR paths or early startup (<4 Mbps) with
		// zero adjusted queue, allow brisk ramp up to 0.35/tick without
		// overshooting high-bandwidth low-jitter links near saturation.
		headroom = max(headroom, .35)
	}
	fraction := v.MinRTT * float64(time.Millisecond) / float64(v.ResponseBudget())
	if brisk {
		return max(normalGrowth, min(headroom, max(probeHeadroom, fraction)))
	}
	return max(normalGrowth, min(headroom, fraction))
}
