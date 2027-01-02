package route

import "time"

// competitionState observes the queue response to a drain before
// competing with other senders for a share of the bottleneck.
type competitionState struct {
	active          bool
	clearReports    int
	drainTime       time.Duration
	initialStanding float64
}

// Switch to additive increase and multiplicative decrease only when
// a standing queue persists after reducing our own contribution.
func (c *Controller) stepCompetitive(v, prev Sample, f Report) bool {
	if isTCP(v.Name) || v.MinRTT <= 0 || c.meter.rate <= 0 {
		c.competition = competitionState{}
		return false
	}
	period := c.period()
	if c.competition.active {
		return c.compete(v, prev, f, period)
	}
	if c.service == 0 || f.Standing <= 28 {
		if f.Standing <= 20 {
			c.competition.drainTime, c.competition.initialStanding = 0, 0
		}
		return false
	}
	if c.competition.drainTime == 0 || c.competition.initialStanding == 0 {
		c.competition.initialStanding = f.Standing
	}
	// A shrinking queue is still responding to our own pacing.
	if f.Standing < c.competition.initialStanding*.80 {
		c.competition.drainTime = 0
		c.competition.initialStanding = f.Standing
		return false
	}
	if c.standing > 0 && f.Standing < c.standing-4 {
		return false
	}
	if f.Loss < .05 {
		c.competition.drainTime += period
	}
	threshold := max(ReportInterval+time.Duration(f.Standing*float64(time.Millisecond)), 650*time.Millisecond)
	if c.competition.drainTime > threshold {
		c.competition.active = true
		c.competition.clearReports = 0
		supported := min(c.meter.rate, prev.Delivery, f.Delivery)
		if supported > 0 {
			c.service = max(c.service, supported)
		}
		c.rate = max(InitialRate, c.rate, c.service, c.peak.rate*.65)
		return true
	}
	return false
}

func (c *Controller) compete(v, prev Sample, f Report, period time.Duration) bool {
	if f.Standing < 18 {
		c.competition.clearReports++
		if c.competition.clearReports >= 2 {
			c.competition = competitionState{}
			c.service = max(f.Delivery, c.rate*.92)
			return false
		}
		return true
	}
	c.competition.clearReports = 0
	if f.Loss >= .005 || v.tailDrop {
		c.competition.drainTime = 0
		base := min(c.rate, max(f.Delivery, c.service))
		if base <= 0 {
			base = c.rate
		}
		c.rate = max(InitialRate/2, base*.78)
	} else if c.loaded || c.meter.rate >= .65*c.rate {
		rttSec := max(.025, max(v.RTT, v.MinRTT)/1000)
		periodSec := period.Seconds()
		supported := min(c.meter.rate, prev.Delivery, f.Delivery)
		if supported > 0 {
			c.service = max(c.service, supported)
		}
		// TCP-friendly AIMD equilibrium against 1..4 CUBIC flows:
		// ~3.5 MSS/RTT additive increase paired with beta=0.78 on loss.
		ai := (3.5 * float64(MaxPayload+FrameOverhead)) / rttSec * (periodSec / rttSec)
		ai = max(210000*(periodSec/.15), ai)
		if supported > 0 {
			budget := supported * float64(MaxQueue) / float64(period+v.ResponseBudget())
			ai = max(ai, budget)
		}
		c.rate += min(max(240000, c.rate*.20), ai)
	}
	return true
}
