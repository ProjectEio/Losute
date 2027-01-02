// Package route is shared by the simulator and live ICE sessions.
package route

import "time"

// Sample describes an end-to-end direct path, never a route via another member.
type Sample struct {
	limited               bool // peer-imposed per-writer rate limit
	unconfirmed           bool // recent writes have no matching receiver delivery yet
	tailDrop              bool // loss above probe baseline with rising transit time
	Late                  bool `json:"-"` // awaiting a heartbeat beyond the measured RTT and jitter
	Stalled               bool // probes work but data is not arriving
	Name                  string
	ShardBytes            int `json:",omitempty"` // usable data per frame on this direction
	Up                    bool
	RTT, Jitter, Loss     float64 // milliseconds; Loss is a fraction
	MinRTT                float64 `json:"-"`
	Burst                 int     `json:"-"`
	Rate, Delivery, Queue float64 // paced and acknowledged bytes/s, excess delay in ms
	Reordered             int
}

// ResponseBudget is the ordinary round trip plus the variation already
// allowed by the heartbeat. It is not a path failure timeout.
func (v Sample) ResponseBudget() time.Duration {
	return time.Duration((v.RTT + 4*v.Jitter) * float64(time.Millisecond))
}

func (v *Sample) cost(jitterFloor float64) float64 {
	score := v.RTT + 2*v.Jitter + 300*v.Loss + 3*v.Queue + 5*max(0, v.Jitter-jitterFloor)
	if isTCP(v.Name) {
		score += 32
	} // account for head-of-line blocking
	return score
}

type Plan struct {
	Primary, Secondary string
	K, M               int
	Duplicate          bool
	WindowFEC          bool     `json:"-"` // use systematic cross-packet GF(2^8) sliding-window FEC when packet fits MTU
	Brake              bool     `json:"-"`
	stream             bool     // data already paced by end-to-end TCP
	late               []Sample // excluded from new assignments, visible to an existing stream
	draining           bool     // two low-jitter writers observe excess delay
	pacing             parallelBudget
	Cautious           bool            // reduce repair frequency during RTT inflation
	Paths              []Sample        `json:"-"`
	SharedGroup        [maxPaths]uint8 `json:"-"` // non-zero equal group IDs share a physical bottleneck (RFC 8382 SBD)
	Ceiling            float64         `json:"-"` // aggregate peer budget, bytes/s
	Flow               uint32          `json:"-"` // optional 5-tuple flow hash for in-order affinity
}

// SameBottleneck reports whether two paths in the plan were detected as
// traversing the same physical bottleneck.
func (p Plan) SameBottleneck(i, j int) bool {
	return i >= 0 && j >= 0 && i < maxPaths && j < maxPaths &&
		p.SharedGroup[i] != 0 && p.SharedGroup[i] == p.SharedGroup[j]
}
