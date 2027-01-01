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
	dropReason    string // "down", "loss", "burst", "congestion"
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

	p := ls.profile
	if p.Down {
		return impairOutcome{dropped: true, dropReason: "down"}
	}
	if p.PayloadBlackhole && pktBytes > 40 {
		return impairOutcome{dropped: true, dropReason: "payload"}
	}
	if p.OutagePeriod > 0 && now.Sub(ls.startTime)%p.OutagePeriod < p.OutageLength {
		return impairOutcome{dropped: true, dropReason: "outage"}
	}
	if isUDP && p.BlockUDP {
		return impairOutcome{dropped: true, dropReason: "udp_blocked"}
	}

	// 1. Gilbert-Elliott 2-state burst loss Markov chain.
	if p.BurstEnterProb > 0 {
		if ls.inBurst {
			if ls.rng.Float64() >= p.BurstStayProb {
				ls.inBurst = false
			}
		} else {
			if ls.rng.Float64() < p.BurstEnterProb {
				ls.inBurst = true
			}
		}
		if ls.inBurst {
			blp := p.BurstLossProb
			if blp <= 0 {
				blp = 0.95
			}
			if ls.rng.Float64() < blp {
				return impairOutcome{dropped: true, dropReason: "burst"}
			}
		}
	}

	// 2. Random independent packet loss.
	if p.RandomLoss > 0 && ls.rng.Float64() < p.RandomLoss {
		return impairOutcome{dropped: true, dropReason: "loss"}
	}

	// 3. Bottleneck bandwidth queuing & congestion tail-drop (inflates RTT before dropping!).
	var queueDelay time.Duration
	if p.BandwidthBps > 0 {
		if ls.queueEndTime.Before(now) {
			ls.queueEndTime = now
		}
		txTime := time.Duration(float64(pktBytes) / p.BandwidthBps * float64(time.Second))
		projectedQueue := ls.queueEndTime.Sub(now) + txTime
		maxQ := p.MaxQueueDelay
		if maxQ <= 0 {
			maxQ = 120 * time.Millisecond
		}
		if projectedQueue > maxQ {
			return impairOutcome{dropped: true, dropReason: "congestion"}
		}
		ls.queueEndTime = ls.queueEndTime.Add(txTime)
		queueDelay = projectedQueue
	}

	// 4. Compute delay: base + sinusoidal wave + jitter + spike + reorder + queue.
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
	if delay < time.Millisecond {
		delay = time.Millisecond
	}

	out := impairOutcome{delay: delay}
	if p.DuplicateProb > 0 && ls.rng.Float64() < p.DuplicateProb {
		out.duplicate = true
		out.dupExtraDelay = time.Duration(2+ls.rng.Intn(8)) * time.Millisecond
	}
	return out
}
