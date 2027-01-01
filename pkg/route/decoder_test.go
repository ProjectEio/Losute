package route

import "testing"

func TestInvalidFramesPreservePartialBlock(t *testing.T) {
	var d Decoder
	frames := testFrames(t, Plan{K: 2, M: 1}, 1, []byte("first packet"))
	conflict := testFrames(t, Plan{K: 1}, 1, []byte("other packet"))[0]
	future := 1 + uint64(len(d.window))
	malformed := testFrames(t, Plan{K: 1}, future, []byte("bad"))[0]
	malformed[10] = 0 // Invalid K must not move the window past the pending packet.

	for _, frame := range [][]byte{frames[0], frames[0], conflict, malformed} {
		if got, _ := d.Push(frame); got != nil {
			t.Fatalf("unexpected early delivery %q", got)
		}
	}
	if got, repairs := d.Push(frames[1]); string(got) != "first packet" || repairs != 0 {
		t.Fatalf("lost pending packet, got %q with %d repairs", got, repairs)
	}
}

func TestWindowReusePreservesDeliveredBytes(t *testing.T) {
	var d Decoder
	deliver := func(seq uint64, payload string) []byte {
		t.Helper()
		frames := testFrames(t, Plan{K: 2, M: 1}, seq, []byte(payload))
		d.Push(frames[1])
		got, repairs := d.Push(frames[2])
		if string(got) != payload || repairs != 1 {
			t.Fatalf("packet %d got %q with %d repairs", seq, got, repairs)
		}
		return got
	}
	first := deliver(1, "first")
	deliver(1+uint64(len(d.window)), "later")
	if string(first) != "first" {
		t.Fatalf("reusing a window slot overwrote a delivered packet with %q", first)
	}
}

func TestDecoderWideMultipathReorder(t *testing.T) {
	var d Decoder
	slow := testFrames(t, Plan{K: 1}, 10, []byte("slow-path"))[0]
	// Advance 600 single-shard frames past seq 10 (> 256 block window, < 2048 seenBits).
	for seq := uint64(11); seq <= 610; seq++ {
		f := testFrames(t, Plan{K: 1}, seq, []byte("fast"))[0]
		if got, _ := d.Push(f); string(got) != "fast" {
			t.Fatalf("fast seq %d failed", seq)
		}
	}
	if got, _ := d.Push(slow); string(got) != "slow-path" {
		t.Fatalf("slow-path packet evicted prematurely: got %q", got)
	}
	if got, _ := d.Push(slow); got != nil {
		t.Fatalf("duplicate slow-path packet accepted: %q", got)
	}
	// Advance past seenBits; seq 10 must now be rejected as expired.
	expired := testFrames(t, Plan{K: 1}, 11, []byte("expired"))[0]
	far := testFrames(t, Plan{K: 1}, 11+seenBits, []byte("far"))[0]
	if got, _ := d.Push(far); string(got) != "far" {
		t.Fatal("far packet failed")
	}
	if got, _ := d.Push(expired); got != nil {
		t.Fatal("expired packet outside seenBits accepted")
	}
}
