package netsim

import (
	"math"
	"math/rand"
	"sync"
	"time"
)

// LinkProfile defines realistic network impairments for a directed path (A -> B).
type LinkProfile struct {
	BaseDelay                  time.Duration // one-way base latency
	Jitter                     time.Duration // uniform range centered at zero
	WaveAmp                    time.Duration // sinusoidal latency fluctuation amplitude
	WavePeriod                 time.Duration // sinusoidal wave period
	SpikeProb                  float64       // probability of sudden latency spike
	SpikeDelay                 time.Duration // extra delay on spike
	RandomLoss                 float64       // independent Bernoulli packet loss [0,1]
	BurstEnterProb             float64       // Gilbert-Elliott: probability Good -> Bad state
	BurstStayProb              float64       // Gilbert-Elliott: probability Bad -> Bad state
	BurstLossProb              float64       // packet drop probability while in Bad state (default 0.95)
	ReorderProb                float64       // explicit packet reordering probability
	ReorderExtraDelay          time.Duration // extra delay for reordered packet
	DuplicateProb              float64       // network duplicate probability
	BandwidthBps               float64       // if >0, simulates bottleneck link queue + tail drop (bytes/sec)
	MaxQueueDelay              time.Duration // default 120 ms including serialization
	BlockUDP                   bool          // applies to both IPv4 and IPv6
	PayloadBlackhole           bool
	OutagePeriod, OutageLength time.Duration
	Down                       bool // complete link outage
}

// linkState tracks stateful Markov burst loss & bottleneck queuing per directed link.
type linkState struct {
	mu           sync.Mutex
	profile      LinkProfile
	inBurst      bool
	queueEndTime time.Time
	startTime    time.Time
	rng          *rand.Rand
}

func newLinkState(p LinkProfile, seed int64) *linkState {
	return &linkState{
		profile:   p,
		startTime: time.Now(),
		rng:       rand.New(rand.NewSource(seed)),
	}
}

func (ls *linkState) setProfile(p LinkProfile) {
	ls.mu.Lock()
	ls.profile = p
	ls.mu.Unlock()
}

type impairOutcome struct {
	dropped       bool
	dropReason    string
	delay         time.Duration
	duplicate     bool
	dupExtraDelay time.Duration
}

func (ls *linkState) evaluate(pktBytes int, isUDP bool) impairOutcome {
	return ls.evaluateAt(pktBytes, isUDP, time.Now())
}

func (ls *linkState) evaluateAt(pktBytes int, isUDP bool, now time.Time) impairOutcome {
	ls.mu.Lock()
	defer ls.mu.Unlock()

	// Preserve the draw order for seeded scenarios. Dropped packets do
	// not consume bandwidth, and a full queue rejects the next arrival.
	if reason := ls.lossReason(pktBytes, isUDP, now); reason != "" {
		return impairOutcome{dropped: true, dropReason: reason}
	}
	queueDelay, ok := ls.enqueue(pktBytes, now)
	if !ok {
		return impairOutcome{dropped: true, dropReason: "congestion"}
	}
	out := impairOutcome{delay: ls.propagationDelay(queueDelay, now)}
	if prob := ls.profile.DuplicateProb; prob > 0 && ls.rng.Float64() < prob {
		out.duplicate = true
		out.dupExtraDelay = time.Duration(2+ls.rng.Intn(8)) * time.Millisecond
	}
	return out
}

func (ls *linkState) lossReason(size int, udp bool, now time.Time) string {
	p := &ls.profile
	switch {
	case p.Down:
		return "down"
	case p.PayloadBlackhole && size > 40:
		return "payload"
	case p.OutagePeriod > 0 && now.Sub(ls.startTime)%p.OutagePeriod < p.OutageLength:
		return "outage"
	case udp && p.BlockUDP:
		return "udp_blocked"
	case p.BurstEnterProb > 0 && ls.burstLoss():
		return "burst"
	case p.RandomLoss > 0 && ls.rng.Float64() < p.RandomLoss:
		return "loss"
	}
	return ""
}

// Gilbert–Elliott transitions use one draw per packet, followed by a
// separate loss decision only in the bad state.
func (ls *linkState) burstLoss() bool {
	p := &ls.profile
	prob := p.BurstEnterProb
	if ls.inBurst {
		prob = p.BurstStayProb
	}
	ls.inBurst = ls.rng.Float64() < prob
	loss := p.BurstLossProb
	if loss <= 0 {
		loss = 0.95
	}
	return ls.inBurst && ls.rng.Float64() < loss
}

func (ls *linkState) enqueue(size int, now time.Time) (time.Duration, bool) {
	p := &ls.profile
	if p.BandwidthBps <= 0 {
		return 0, true
	}
	if ls.queueEndTime.Before(now) {
		ls.queueEndTime = now
	}
	tx := time.Duration(float64(size) / p.BandwidthBps * float64(time.Second))
	delay := ls.queueEndTime.Sub(now) + tx
	limit := p.MaxQueueDelay
	if limit <= 0 {
		limit = 120 * time.Millisecond
	}
	if delay > limit {
		return 0, false
	}
	ls.queueEndTime = ls.queueEndTime.Add(tx)
	return delay, true
}

func (ls *linkState) propagationDelay(queueDelay time.Duration, now time.Time) time.Duration {
	p := &ls.profile
	delay := p.BaseDelay + queueDelay
	if p.WaveAmp > 0 && p.WavePeriod > 0 {
		elapsed := now.Sub(ls.startTime).Seconds()
		phase := 2 * math.Pi * elapsed / p.WavePeriod.Seconds()
		// Oscillate between 0 and +WaveAmp so latency never goes negative.
		wave := time.Duration(float64(p.WaveAmp) * 0.5 * (1.0 + math.Sin(phase)))
		delay += wave
	}
	if p.Jitter > 0 {
		// Centered random jitter in [-Jitter/2, +Jitter/2]
		j := time.Duration((ls.rng.Float64() - 0.5) * float64(p.Jitter))
		delay += j
	}
	if p.SpikeProb > 0 && ls.rng.Float64() < p.SpikeProb {
		delay += p.SpikeDelay
	}
	if p.ReorderProb > 0 && ls.rng.Float64() < p.ReorderProb {
		extra := p.ReorderExtraDelay
		if extra <= 0 {
			extra = 15 * time.Millisecond
		}
		delay += extra
	}
	return max(delay, time.Millisecond)
}
