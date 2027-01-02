package direct

import (
	"bytes"
	"slices"
	"testing"
)

func TestSignalWireRoundTripAndBounds(t *testing.T) {
	h := hello{Name: "alice", MAC: "02:00:00:00:00:01", Networks: udp4 | tcp4, RelayKey: bytes.Repeat([]byte{7}, 32)}
	gotH, ok := decodeHello(encodeHello(h))
	if !ok || gotH.Name != h.Name || gotH.MAC != h.MAC || gotH.Networks != h.Networks || !bytes.Equal(gotH.RelayKey, h.RelayKey) {
		t.Fatalf("hello round trip mismatch: ok=%v got=%+v", ok, gotH)
	}
	if _, ok := decodeHello(encodeHello(h)[:3]); ok {
		t.Fatal("truncated hello accepted")
	}

	offers := map[string]offer{
		"udp4": {Generation: 2, User: "user1", Password: "password-012345678901234567", Candidates: []string{"cand1", "cand2"}, Complete: true},
	}
	rawOffers := encodeOffers(offers)
	gotO, ok := decodeOffers(rawOffers)
	if !ok || len(gotO) != 1 || gotO["udp4"].Generation != 2 || !gotO["udp4"].Complete || !slices.Equal(gotO["udp4"].Candidates, offers["udp4"].Candidates) {
		t.Fatalf("offers round trip mismatch: ok=%v got=%+v", ok, gotO)
	}
	if _, ok := decodeOffers(rawOffers[:len(rawOffers)-1]); ok {
		t.Fatal("truncated offers accepted")
	}
}

func TestHelloRejectsIncompatibleHeartbeat(t *testing.T) {
	data := encodeHello(hello{Name: "peer"})
	if _, ok := decodeHello(data[:len(data)-1]); ok {
		t.Fatal("accepted missing peer revision")
	}
	data[len(data)-1]++
	if _, ok := decodeHello(data); ok {
		t.Fatal("accepted a different peer revision")
	}
}
