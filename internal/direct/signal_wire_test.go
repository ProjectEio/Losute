package direct

import (
	"bytes"
	"slices"
	"testing"

	"losute/internal/direct/directory"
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

	req := directory.Record{
		ID: "0123456789abcdef", Attached: true, AvatarSet: true, Slot: 2, Want: 3,
		Seq: 11, Beat: 9, Cursor: 7, Order: 4,
		Body: []byte("body"), Avatar: []byte("avatar"),
		Mail: map[string][]byte{"fedcba9876543210": []byte("letter")},
	}
	rawReq := directory.EncodeRequest(req)
	gotReq, ok := directory.DecodeRequest(rawReq)
	if !ok || gotReq.ID != req.ID || !gotReq.Attached || !gotReq.AvatarSet || gotReq.Slot != 2 || gotReq.Want != 3 ||
		gotReq.Seq != 11 || gotReq.Beat != 9 || gotReq.Cursor != 7 || gotReq.Order != 4 ||
		!bytes.Equal(gotReq.Body, req.Body) || !bytes.Equal(gotReq.Avatar, req.Avatar) || !bytes.Equal(gotReq.Mail["fedcba9876543210"], req.Mail["fedcba9876543210"]) {
		t.Fatalf("request round trip mismatch: ok=%v got=%+v", ok, gotReq)
	}
	if _, ok := directory.DecodeRequest(append(rawReq, 0)); ok {
		t.Fatal("trailing byte accepted in request")
	}

	resp := map[string]directory.Record{
		req.ID: {ID: req.ID, Cursor: 7, Slot: 2, Order: 4, Full: true, Body: []byte("b"), Letter: []byte("l")},
	}
	rawResp := directory.EncodeResponse(resp)
	gotResp, ok := directory.DecodeResponse(rawResp)
	if !ok || len(gotResp) != 1 || !gotResp[req.ID].Full || !bytes.Equal(gotResp[req.ID].Letter, []byte("l")) {
		t.Fatalf("response round trip mismatch: ok=%v got=%+v", ok, gotResp)
	}
	if _, ok := directory.DecodeResponse([]byte{99}); ok {
		t.Fatal("bad version accepted in response")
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
