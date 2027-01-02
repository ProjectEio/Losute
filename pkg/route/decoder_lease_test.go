package route

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestDecoderLeaseSurvivesRetirement(t *testing.T) {
	var d Decoder
	payload := bytes.Repeat([]byte{0x6d}, 1399)
	plan := Plan{K: 2, M: 1}
	frames := testFrames(t, plan, 1, payload)
	if first := d.Take(frames[0]); first.Data != nil {
		t.Fatal("incomplete packet")
	}
	pending := d.Take(frames[2])
	defer pending.Release()
	if pending.Recovered != 1 {
		t.Fatal("missing repair", pending.Recovered)
	}
	for i, size := range []int{65, 1200, 601, 1400} {
		data := bytes.Repeat([]byte{byte(i + 1)}, size)
		seq := uint64(i+1)*seenBits + 1
		parts := testFrames(t, plan, seq, data)
		d.Take(parts[0])
		pkt := d.Take(parts[1])
		if !bytes.Equal(pkt.Data, data) {
			t.Fatal("reused stale bytes", i)
		}
		pkt.Release()
		if pkt.Data != nil || pkt.owner != nil {
			t.Fatal("release retained buffer")
		}
	}
	if !bytes.Equal(pending.Data, payload) {
		t.Fatal("writer's pending payload was overwritten")
	}
}

func BenchmarkDecoderFEC(b *testing.B) {
	for _, tc := range []struct {
		name string
		last int
	}{{"ordered", 1}, {"repair", 2}, {"double-repair", 3}} {
		b.Run(tc.name, func(b *testing.B) {
			var d Decoder
			plan := Plan{K: 2, M: 2}
			payload := bytes.Repeat([]byte{0x72}, 1200)
			packets := make([]Packet, 4)
			if err := plan.encode(1, payload, packets); err != nil {
				b.Fatal(err)
			}
			first, last := packets[0].Frame, packets[tc.last].Frame
			if tc.last == 3 {
				first = packets[2].Frame
			}
			b.ReportAllocs()
			b.SetBytes(int64(len(payload)))
			seq := uint64(0)
			for b.Loop() {
				seq++
				binary.BigEndian.PutUint64(first, seq)
				binary.BigEndian.PutUint64(last, seq)
				d.Take(first)
				pkt := d.Take(last)
				if !bytes.Equal(pkt.Data, payload) || pkt.Recovered != tc.last-1 {
					b.Fatal("missing packet")
				}
				pkt.Release()
			}
		})
	}
}
