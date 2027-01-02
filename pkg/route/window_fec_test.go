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
