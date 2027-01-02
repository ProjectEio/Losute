package route

import (
	"math"
	"time"
)

const calibrationInterval = 8 * time.Second

// delayCalibration keeps propagation measurements separate from pacing
// decisions. A probe temporarily saves the pre-drain rate and delay.
type delayCalibration struct {
	standingFloor, rttFloor                               float64
	lastLowDelay                                          time.Time
	previousStanding                                      float64
	flatReports                                           int
	remaining                                             int
	priorRate, minimumRTT, minimumStanding, priorStanding float64
	cooldown                                              time.Time
}

func (d *delayCalibration) applyFloors(base *Sample, f *Report) {
	// Apply PROBE_RTT-calibrated propagation floors, snapping back down
	// immediately if the network returns to a lower-latency route.
	if d.rttFloor > 0 {
		if base.RTT > 0 && base.RTT < d.rttFloor {
			d.rttFloor = base.RTT
		}
		if d.rttFloor > base.MinRTT {
			base.MinRTT = d.rttFloor
		}
	}
	if f.Delivery > 0 && d.standingFloor > 0 {
		if f.Standing < d.standingFloor {
			d.standingFloor = f.Standing
		}
		f.Standing = max(0, f.Standing-d.standingFloor)
		f.Queue = max(0, f.Queue-d.standingFloor)
	}
}

// stepProbeRTT performs causal PROBE_RTT floor calibration under continuous traffic.
// It distinguishes permanent asymmetric/symmetric propagation steps from real self-queues
// or oscillating CUBIC queues by briefly pacing down and verifying flat standing delay.
func (c *Controller) stepProbeRTT(base *Sample, f Report, rawStanding float64) bool {
	if c.now.IsZero() || c.meter.rate <= 0 || isTCP(base.Name) || !base.Up || base.MinRTT <= 0 {
		return false
	}
	if c.calibration.remaining > 0 {
		c.finishProbeRTT(base, f, rawStanding)
		return true
	}

	if c.calibration.lastLowDelay.IsZero() || (f.Standing < 8 && base.RTT-base.MinRTT < max(15, 2*base.Jitter)) {
		c.calibration.lastLowDelay = c.now
	}
	// Detect a stable increase in standing delay after a handover,
	// distinct from CUBIC queues which either drop packets or oscillate across ticks.
	if !c.competition.active && f.Delivery > 1500 && f.Standing > 12 && f.Loss == 0 &&
		f.Queue-f.Standing < 4 && base.RTT-base.MinRTT >= f.Standing*.75 {
		if c.calibration.flatReports == 0 || math.Abs(rawStanding-c.calibration.previousStanding) < 1.5 {
			c.calibration.flatReports++
		} else {
			c.calibration.flatReports = 1
		}
	} else {
		c.calibration.flatReports = 0
	}
	c.calibration.previousStanding = rawStanding

	if c.competition.active || f.Delivery <= 1500 || !c.now.After(c.calibration.cooldown) {
		return false
	}
	// Trigger fast causal PROBE_RTT on flat asymmetric step, or periodic 8s PROBE_RTT on symmetric RTT shift.
	asymStep := c.calibration.flatReports >= 4
	symStep := c.now.Sub(c.calibration.lastLowDelay) >= calibrationInterval &&
		base.RTT-base.MinRTT > max(15, 2*base.Jitter) && base.Queue < 6
	if !asymStep && !symStep {
		return false
	}
	if asymStep {
		c.calibration.remaining = 3
	} else {
		c.calibration.remaining = 2
	}
	c.calibration.priorRate = max(c.rate, max(c.service, c.peak.rate*.85))
	c.calibration.priorStanding = rawStanding
	c.calibration.minimumRTT = base.RTT
	c.calibration.minimumStanding = rawStanding
	c.rate = max(InitialRate/2, c.calibration.priorRate*.45)
	return true
}

func (c *Controller) finishProbeRTT(base *Sample, f Report, rawStanding float64) {
	if base.RTT > 0 && (c.calibration.minimumRTT == 0 || base.RTT < c.calibration.minimumRTT) {
		c.calibration.minimumRTT = base.RTT
	}
	if rawStanding < c.calibration.minimumStanding {
		c.calibration.minimumStanding = rawStanding
	}
	c.calibration.remaining--
	if c.calibration.remaining > 0 {
		c.rate = max(InitialRate/2, min(c.rate, c.calibration.priorRate*.45))
		return
	}
	c.calibration.cooldown = c.now.Add(calibrationInterval)
	c.calibration.flatReports = 0
	// Asymmetric propagation step: standing delay stayed flat with zero loss
	// despite cutting our send rate by >50% across multiple ticks.
	if c.calibration.minimumStanding > c.calibration.standingFloor+8 &&
		c.calibration.minimumStanding >= c.calibration.priorStanding-3.5 &&
		f.Loss == 0 && f.Queue-f.Standing < 6 {
		c.calibration.standingFloor = c.calibration.minimumStanding
		if c.calibration.minimumRTT > base.MinRTT {
			c.calibration.rttFloor = c.calibration.minimumRTT
			base.MinRTT = c.calibration.rttFloor
		}
		base.Queue = 0
		c.service, c.policed = 0, false
		c.competition.drainTime, c.competition.initialStanding = 0, 0
		c.rate = max(InitialRate, max(c.calibration.priorRate, c.peak.rate*.85))
		c.calibration.lastLowDelay = c.now
		return
	}
	// Symmetric propagation step: RTT stayed elevated while forward queue remained clear.
	if c.calibration.minimumRTT > base.MinRTT+12 && base.Queue < 4 && f.Loss == 0 {
		c.calibration.rttFloor = c.calibration.minimumRTT
		base.MinRTT = c.calibration.rttFloor
		c.rate = max(c.rate, c.calibration.priorRate*.92)
		c.calibration.lastLowDelay = c.now
		return
	}
	// Delay shrank during the probe — it was real queue; restore smoothly.
	c.rate = max(c.rate, c.calibration.priorRate*.85)
}
