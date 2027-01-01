package route

import (
	"bytes"
	"math/bits"
	"math/rand"
	"testing"
)

// For every supported K,M combination verify all survivor sets. Extra
// duplicates may never satisfy the K-distinct-shard requirement.
func TestAllFrameSurvivorSets(t *testing.T) {
	rng := rand.New(rand.NewSource(732))
	var seq uint64
	var d Decoder
	for k := 1; k <= maxShards; k++ {
		for m := 0; m <= maxShards; m++ {
			p := Plan{Primary: "udp6", K: k, M: m}
			for survivors := range 1 << (k + m) {
				seq++
				size := [...]int{1, 2, 17, 319, 320, MaxPayload, maxWirePayload}[int(seq)%7]
				data := make([]byte, min(size, k*defaultShardBytes))
				rng.Read(data)
				frames := testFrames(t, p, seq, data)
				deliveries, seen, missing := 0, 0, k
				for _, i := range rng.Perm(k + m) {
					if survivors&(1<<i) == 0 {
						continue
					}
					seen++
					if i < k {
						missing--
					}
					for rep := range 2 {
						got, repaired := d.Push(frames[i])
						if got == nil {
							continue
						}
						if seen != k || rep != 0 || repaired != missing || !bytes.Equal(got, data) {
							t.Fatalf("k=%d m=%d mask=%b shard=%d seen=%d repaired=%d", k, m, survivors, i, seen, repaired)
						}
						deliveries++
					}
				}
				if deliveries > 1 || (deliveries == 1) != (bits.OnesCount(uint(survivors)) >= k) {
					t.Fatalf("k=%d m=%d mask=%b deliveries=%d", k, m, survivors, deliveries)
				}
			}
		}
	}
	t.Logf("layouts=%d survivor_sets=%d", maxShards*(maxShards+1), seq)
}

func TestInterleavedFrameWindow(t *testing.T) {
	var d Decoder
	var old [][]byte
	// A half-received old group can finish just inside the 256-packet
	// reorder window. Once evicted, it cannot displace the next group.
	for i := range 258 {
		seq := uint64(i + 1)
		p := Plan{Primary: "udp6", K: 2, M: 1}
		data := []byte{byte(seq), byte(seq >> 8), 13}
		frames := testFrames(t, p, seq, data)
		d.Push(frames[0])
		if i == 0 {
			old = frames
			continue
		}
		if i == 255 {
			if got, repairs := d.Push(old[2]); !bytes.Equal(got, []byte{1, 0, 13}) || repairs != 1 {
				t.Fatal("window ended early")
			}
		}
		if i == 256 {
			for _, f := range old {
				if got, _ := d.Push(f); got != nil {
					t.Fatal("evicted group delivered again")
				}
			}
		}
		if got, _ := d.Push(frames[1]); !bytes.Equal(got, data) {
			t.Fatalf("interleaving corrupted seq=%d", seq)
		}
	}
}
