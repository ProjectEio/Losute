package route

import (
	"sync/atomic"
	"time"

	"losute/pkg/fec"
)

const (
	// MinReportInterval bounds the sampling error of bursts in short windows.
	MinReportInterval = 50 * time.Millisecond
	ReportInterval    = 150 * time.Millisecond
)

type Report struct {
	Delivery, Queue, Jitter, Loss float64
	Standing                      float64 // minimum excess transit time during this report, ms
	RelayCap                      float64 // optional downstream relay bottleneck ceiling, bytes/s (0 = unlimited)
	Burst, Reordered              int
}

// Controller increases the pacing rate only under load and cuts it on
// queue growth. The peer's advertised receive budget is always a hard ceiling.
type Controller struct {
	health              dataHealth
	meter               sendMeter
	rate, previousQueue float64
	smoothed            Sample
	probe               Sample
	// A path that recently built a queue should retain its learned service
	// rate while draining. An idle window is not evidence of extra capacity.
	policed  bool
	service  float64 // observed delivery at a bottleneck, not a negotiated limit
	loaded   bool
	delayed  bool // last loaded report exceeded the path's jitter allowance
	recent   [3]float64
	standing float64
	lastGood time.Time
	resume   float64

	now          time.Time
	peak         deliveryPeak
	competition  competitionState
	calibration  delayCalibration
	serviceProbe serviceProbe

	// Lock-free hint from the pacer when a clean link rejected bursts with ErrBusy.
	constrained atomic.Bool
}

// NoteBusy tells the controller that the pacer rejected a datagram on this path.
// On a zero-queue link with bursty app-limited traffic (e.g. cloud-gaming I-frames),
// this lets the rate climb to absorb bursts without waiting for 150ms average load.
func (c *Controller) NoteBusy() { c.constrained.Store(true) }

// CalibratedMinRTT returns the controller's PROBE_RTT-calibrated minimum RTT (0 if none).
func (c *Controller) CalibratedMinRTT() float64 { return c.calibration.rttFloor }

const (
	InitialRate   = 64000.0
	cleanJitterMS = 6
	queueBudgetMS = float64(MaxQueue / time.Millisecond)
	probeHeadroom = float64(MaxQueue) / float64(ReportInterval)
)

func (c *Controller) Update(base Sample, f Report, capBps float64) Sample {
	prev := c.smoothed
	// If a path comes back, or both delay and jitter collapse, re-probe
	// rather than carrying a rate learned on the old route indefinitely.
	recovered := base.Up && c.probe.Up && base.RTT+15 < c.probe.RTT*.75 && base.Jitter*2 < c.probe.Jitter
	if c.rate == 0 || !base.Up || !prev.Up || recovered {
		c.rate, c.previousQueue, c.service = InitialRate, 0, 0
		if !prev.Up && base.Up && base.Name == prev.Name {
			c.rate = max(c.rate, c.resume)
		}
		c.loaded, c.delayed, c.policed = false, false, false
		c.recent = [3]float64{}
		c.competition = competitionState{}
		c.serviceProbe = serviceProbe{}
		c.calibration = delayCalibration{lastLowDelay: c.now, cooldown: c.calibration.cooldown}
		if recovered {
			c.peak = deliveryPeak{}
			f = Report{}
			prev = Sample{}
		}
	}
	c.probe = base
	rawStanding := f.Standing
	c.calibration.applyFloors(&base, &f)
	wasLoaded, load, appBurstBusy := c.measureLoad(base, f)
	if f.Delivery > 0 {
		c.observeQueue(&base, &f)
		if !c.stepProbeRTT(&base, f, rawStanding) {
			c.adjustRate(&base, prev, f, wasLoaded, load, appBurstBusy)
		}
		c.previousQueue, c.standing = base.Queue, f.Standing
		// Record short-window clean peak delivery (valid for 4s) for rapid cliff/fade recovery.
		if !c.now.IsZero() && base.Queue < 10 && !base.tailDrop && !c.policed && f.Delivery > 1500 {
			c.peak.observe(c.now, f.Delivery)
		}
	} else {
		c.delayed = false
		c.competition.drainTime, c.competition.initialStanding, c.standing = 0, 0, 0
		c.calibration.flatReports = 0
		c.serviceProbe = serviceProbe{}
		base.Queue = f.Queue * .45
	}
	c.rate = max(2000, c.rate)
	base.Reordered, base.Delivery, base.Rate = f.Reordered, f.Delivery, c.rate
	// A negotiated limit constrains output only. Lifting it should not
	// require re-learning the path from an artificially low pacing rate.
	base.limited = capBps > 0
	if base.limited {
		base.Rate = min(base.Rate, capBps)
	}
	if prev.Up && base.Up {
		// Expire only the carried loss. Even one real loss below the
		// repair threshold must still block the noisy-path ramp.
		if carried := prev.Loss * .84; carried >= fec.RepairLossFloor {
			base.Loss = max(base.Loss, carried)
		}
		base.Queue = max(base.Queue, prev.Queue*.82)
		base.Jitter = max(base.Jitter, prev.Jitter*.72)
	}
	c.smoothed = base
	return base
}
