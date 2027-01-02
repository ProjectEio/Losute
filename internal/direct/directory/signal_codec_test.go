package directory

import (
	"bytes"
	"fmt"
	"math"
	"reflect"
	"testing"
)

func TestSignalSize254(t *testing.T) {
	rows := make(map[string]Record, maxMembers)
	r := Record{
		Seq: math.MaxUint64, Beat: math.MaxUint64, Cursor: math.MaxUint64, Order: math.MaxUint64,
		AvatarSet: true, Body: make([]byte, MaxProfile), Avatar: make([]byte, MaxAvatarEnvelope),
		Letter: make([]byte, MaxLetter),
	}
	for i := 1; i <= maxMembers; i++ {
		r.ID = fmt.Sprintf("%016x", i)
		r.Slot = byte(i)
		rows[r.ID] = r
	}
	raw := EncodeResponse(rows)
	if len(raw) > MaxSignalResponse {
		t.Fatalf("full response %d exceeds %d", len(raw), MaxSignalResponse)
	}
	got, ok := DecodeResponse(raw)
	if !ok || !reflect.DeepEqual(got, rows) {
		t.Fatal("full roster failed to decode")
	}
	request := Record{ID: "ffffffffffffffff", Seq: math.MaxUint64, Cursor: math.MaxUint64,
		Body: r.Body, Avatar: r.Avatar, AvatarSet: true, Mail: make(map[string][]byte)}
	for i := 1; i <= MaxBatch; i++ {
		request.Mail[fmt.Sprintf("%016x", i)] = r.Letter
	}
	batch := EncodeRequest(request)
	if len(batch) > MaxSignalRequest {
		t.Fatalf("candidate batch too large: %d", len(batch))
	}
	if in, ok := DecodeRequest(batch); !ok || !in.ValidRequest() || !reflect.DeepEqual(request, in) {
		t.Fatal("maximum batch failed to decode")
	}
	t.Logf("full response %d/%d bytes, %d letters per request %d/%d bytes", len(raw), MaxSignalResponse, MaxBatch, len(batch), MaxSignalRequest)
	request.Mail["eeeeeeeeeeeeeeee"] = r.Letter
	if _, ok := DecodeRequest(EncodeRequest(request)); ok {
		t.Fatal("oversized batch accepted")
	}
}

func TestDirectoryRecordRoundTrip(t *testing.T) {
	req := Record{
		ID: "0123456789abcdef", Attached: true, AvatarSet: true, Slot: 2, Want: 3,
		Seq: 11, Beat: 9, Cursor: 7, Order: 4,
		Body: []byte("body"), Avatar: []byte("avatar"),
		Mail: map[string][]byte{"fedcba9876543210": []byte("letter")},
	}
	rawReq := EncodeRequest(req)
	gotReq, ok := DecodeRequest(rawReq)
	if !ok || gotReq.ID != req.ID || !gotReq.Attached || !gotReq.AvatarSet || gotReq.Slot != 2 || gotReq.Want != 3 ||
		gotReq.Seq != 11 || gotReq.Beat != 9 || gotReq.Cursor != 7 || gotReq.Order != 4 ||
		!bytes.Equal(gotReq.Body, req.Body) || !bytes.Equal(gotReq.Avatar, req.Avatar) || !bytes.Equal(gotReq.Mail["fedcba9876543210"], req.Mail["fedcba9876543210"]) {
		t.Fatalf("request round trip mismatch: ok=%v got=%+v", ok, gotReq)
	}
	if _, ok := DecodeRequest(append(rawReq, 0)); ok {
		t.Fatal("trailing byte accepted in request")
	}

	resp := map[string]Record{
		req.ID: {ID: req.ID, Cursor: 7, Slot: 2, Order: 4, Full: true, Body: []byte("b"), Letter: []byte("l")},
	}
	rawResp := EncodeResponse(resp)
	gotResp, ok := DecodeResponse(rawResp)
	if !ok || len(gotResp) != 1 || !gotResp[req.ID].Full || !bytes.Equal(gotResp[req.ID].Letter, []byte("l")) {
		t.Fatalf("response round trip mismatch: ok=%v got=%+v", ok, gotResp)
	}
	if _, ok := DecodeResponse([]byte{99}); ok {
		t.Fatal("bad version accepted in response")
	}
}
