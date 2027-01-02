package route

import (
	"bytes"
	"testing"
	"time"
)

func TestCrossPacketWindowFECRecoversGilbertBurst(t *testing.T) {
	var pacer Pacer
	var dec Decoder
	now := time.Unix(100, 0)
	plan := Plan{
		Primary:   "udp4",
		K:         2,
		M:         2,
		WindowFEC: true,
		Paths: []Sample{{
			Name:       "udp4",
			Up:         true,
			RTT:        20,
			MinRTT:     20,
			Jitter:     6,
			Loss:       0.15,
			Burst:      3,
			Rate:       50e6 / 8,
			ShardBytes: 1414,
		}, {
			Name:       "udp6",
			Up:         true,
			RTT:        24,
			MinRTT:     24,
			Jitter:     6,
			Loss:       0.01,
			Rate:       50e6 / 8,
			ShardBytes: 1414,
		}},
	}

	const total = 18
	originals := make([][]byte, total)
	delivered := make(map[uint64][]byte)
	// Drop a 3-packet consecutive burst (seqs 6, 7, 8)!
	dropped := map[uint64]bool{6: true, 7: true, 8: true}
	var recoveredCount int

	for i := range total {
		seq := uint64(i + 1)
		payload := make([]byte, 200+i*40)
		for j := range payload {
			payload[j] = byte((i*31 + j*7) & 0xff)
		}
		originals[i] = payload
		pkts, err := pacer.Schedule(plan, now.Add(time.Duration(i)*time.Millisecond), seq, payload)
		if err != nil {
			t.Fatalf("seq %d schedule failed: %v", seq, err)
		}
		// Data packet must remain intact (k=1), NOT split into K=2/4 shards!
		if pkts[0].Frame[10] != 1 {
			t.Fatalf("expected intact k=1 data packet under WindowFEC, got k=%d", pkts[0].Frame[10])
		}
		for pi, pkt := range pkts {
			if pi == 0 && dropped[seq] {
				continue // simulate 3-packet consecutive burst loss of data packets
			}
			dgram := dec.Take(pkt.Frame)
			if len(dgram.Data) > 0 {
				if dgram.Seq != 0 {
					delivered[dgram.Seq] = bytes.Clone(dgram.Data)
				} else {
					delivered[seq] = bytes.Clone(dgram.Data)
				}
				recoveredCount += dgram.Recovered
				dgram.Release()
			}
			for {
				extra, ok := dec.DrainRecovered()
				if !ok {
					break
				}
				delivered[extra.Seq] = bytes.Clone(extra.Data)
				recoveredCount += extra.Recovered
				extra.Release()
			}
		}
	}

	if recoveredCount < 3 {
		t.Fatalf("expected >=3 consecutive burst-lost packets recovered, got %d", recoveredCount)
	}
	for i := range total {
		seq := uint64(i + 1)
		if !bytes.Equal(delivered[seq], originals[i]) {
			t.Fatalf("seq %d missing or corrupted after cross-packet burst recovery", seq)
		}
	}
}

func TestWindowRepairHonorsWriterAndRateLimits(t *testing.T) {
	now := time.Unix(200, 0)
	main := Sample{Name: "udp4", Up: true, Rate: 1e6, Loss: .21, ShardBytes: 1200}
	alt := Sample{Name: "udp6", Up: true, Rate: 1e6, ShardBytes: 400}
	plan := Plan{Primary: main.Name, K: 2, M: 2, WindowFEC: true, Ceiling: 1e6, Paths: []Sample{main, alt}}
	for _, slots := range []int{1, 2, 3} {
		var s Pacer
		var batch Batch
		var end time.Time
		for seq := uint64(1); seq <= 2; seq++ {
			packets, err := s.ScheduleInto(&batch, plan, now, seq, make([]byte, 800), func(string) int { return slots })
			if err != nil || len(packets) != 1+(int(seq)-1)*(slots-1) {
				t.Fatalf("slots %d, seq %d: %d frames, %v", slots, seq, len(packets), err)
			}
			for _, pkt := range packets {
				if pkt.Path != main.Name || pkt.At.Before(end) {
					t.Fatalf("invalid path budget: %v at %v before %v", pkt.Path, pkt.At, end)
				}
				end = pkt.At.Add(time.Duration(float64(len(pkt.Frame)+Overhead) / plan.Ceiling * float64(time.Second)))
			}
		}
	}
}

func TestZeroLossWirelessJitterAvoidsDuplication(t *testing.T) {
	var picker Selector
	a := Sample{Name: "udp6", Up: true, RTT: 38, MinRTT: 20, Jitter: 18, Loss: 0, Rate: 4e6, ShardBytes: 1394}
	b := Sample{Name: "udp4", Up: true, RTT: 42, MinRTT: 24, Jitter: 16, Loss: 0, Rate: 4e6, ShardBytes: 1414}
	plan := picker.Choose([]Sample{a, b}, true, true)
	if plan.M != 0 || plan.Duplicate {
		t.Fatalf("zero-loss jittery wireless link triggered wasteful redundancy: %+v", plan)
	}

	// Low loss under typical 5G jitter keeps low-overhead WindowFEC instead of 100% duplication.
	a.Loss = 0.02
	plan = picker.Choose([]Sample{a, b}, true, true)
	if !plan.WindowFEC || plan.Duplicate {
		t.Fatalf("expected WindowFEC under low loss + 18ms cellular jitter, got %+v", plan)
	}

	// A full 1380B virtual-MTU datagram (1362B payload) fits intact in one IPv6 1500B UDP shard (1394B limit).
	var pacer Pacer
	pkts, err := pacer.Schedule(plan, time.Unix(300, 0), 1, make([]byte, 1362))
	if err != nil || len(pkts) != 1 || pkts[0].Frame[10] != 1 {
		t.Fatalf("expected single intact shard for 1380B MTU over IPv6, got %d pkts err=%v", len(pkts), err)
	}
}
