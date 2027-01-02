package route

import "losute/pkg/fec"

func (p *Plan) dropRedundancy() {
	p.K, p.M, p.Duplicate, p.WindowFEC = 1, 0, false, false
}

// ProtectNext races a single datagram over the standby. The writer still
// enforces its queue deadline and the shared uplink budget.
func (p *Plan) ProtectNext() {
	if p.Secondary != "" && p.M == 0 && !p.Brake && !p.Cautious && !p.draining {
		p.Duplicate = true
	}
}

func (p *Plan) protect() {
	main := p.Paths[0]
	if isTCP(main.Name) {
		// Racing a second transport can mask TCP head-of-line blocking.
		p.Duplicate = len(p.Paths) > 1 && main.Queue < 20 &&
			(main.Loss > .005 || main.Jitter > 5 || main.Queue > 8 || p.Paths[1].Jitter > 8)
		return
	}
	if main.Queue > 24 || main.Rate > 0 && main.Rate < 16000 && main.Jitter < 9 {
		p.Brake = true
		return
	}
	loss, burst := main.Loss, main.Burst
	if len(p.Paths) > 1 && !isTCP(p.Secondary) {
		loss = .8*loss + .2*p.Paths[1].Loss
		burst = max(burst, p.Paths[1].Burst)
	}
	d := fec.Decide(fec.LinkStats{
		LossRate: loss, MaxBurstLoss: burst, AvailablePaths: len(p.Paths),
		CurrentRTTMs: main.RTT, MinRTTMs: main.MinRTT, JitterMs: main.Jitter,
	})
	if d.CongestionBraked && main.Queue > 10 {
		p.Brake = true
		return
	}
	if d.ParityShards > 0 {
		p.K, p.M, p.Duplicate = d.DataShards, d.ParityShards, d.DuplicateAcrossMP
		if loss < .10 && burst < 3 {
			p.K, p.M = 2, min(2, p.M)
		}
		if main.Queue < 8 {
			p.WindowFEC = true
		}
	}
	// The earliest copy wins when stripe delays diverge. Cross-packet WindowFEC
	// keeps every datagram intact on its own path, so low-loss RTT skew does not
	// need to fall back to 100% per-packet duplication.
	if p.raceShards(loss) && (!p.WindowFEC || loss >= .04 || burst >= 2 || main.Jitter > 10) {
		p.K, p.M, p.WindowFEC = 1, 1, false
		p.Duplicate = len(p.Paths) >= 3 && main.Jitter > 12 && loss >= .08 && p.Paths[2].Queue < 10
	}
}

func (p Plan) raceShards(loss float64) bool {
	if len(p.Paths) < 2 {
		return false
	}
	a, b := p.Paths[0], p.Paths[1]
	if loss == 0 && a.Jitter <= 6 && b.Jitter <= 10 {
		return false
	}
	return p.M > 1 || p.Duplicate || a.Jitter > 6 || b.Jitter > 8 ||
		b.RTT > a.RTT+22 || a.RTT > a.MinRTT+12 || b.Queue > 15
}
