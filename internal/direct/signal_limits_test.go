package direct

import (
	"bytes"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"losute/internal/direct/directory"
	"losute/internal/direct/signaling"
	"losute/internal/direct/wire"
	"losute/internal/traversal"
)

func TestSignalSize254(t *testing.T) {
	rows := make(map[string]directory.Record, maxMembers)
	r := directory.Record{
		Seq: math.MaxUint64, Beat: math.MaxUint64, Cursor: math.MaxUint64, Order: math.MaxUint64,
		AvatarSet: true, Body: make([]byte, directory.MaxProfile), Avatar: make([]byte, directory.MaxAvatarEnvelope),
		Letter: make([]byte, directory.MaxLetter),
	}
	for i := 1; i <= maxMembers; i++ {
		r.ID = fmt.Sprintf("%016x", i)
		r.Slot = byte(i)
		rows[r.ID] = r
	}
	raw := directory.EncodeResponse(rows)
	if len(raw) > directory.MaxSignalResponse {
		t.Fatalf("full response %d exceeds %d", len(raw), directory.MaxSignalResponse)
	}
	got, ok := directory.DecodeResponse(raw)
	if !ok || !reflect.DeepEqual(got, rows) {
		t.Fatal("full roster failed to decode")
	}
	request := directory.Record{ID: "ffffffffffffffff", Seq: math.MaxUint64, Cursor: math.MaxUint64,
		Body: r.Body, Avatar: r.Avatar, AvatarSet: true, Mail: make(map[string][]byte)}
	for i := 1; i <= directory.MaxBatch; i++ {
		request.Mail[fmt.Sprintf("%016x", i)] = r.Letter
	}
	batch := directory.EncodeRequest(request)
	if len(batch) > directory.MaxSignalRequest {
		t.Fatalf("candidate batch too large: %d", len(batch))
	}
	if in, ok := directory.DecodeRequest(batch); !ok || !in.ValidRequest() || !reflect.DeepEqual(request, in) {
		t.Fatal("maximum batch failed to decode")
	}
	t.Logf("full response %d/%d bytes, %d letters per request %d/%d bytes", len(raw), directory.MaxSignalResponse, directory.MaxBatch, len(batch), directory.MaxSignalRequest)
	request.Mail["eeeeeeeeeeeeeeee"] = r.Letter
	if _, ok := directory.DecodeRequest(directory.EncodeRequest(request)); ok {
		t.Fatal("oversized batch accepted")
	}
}

func TestSignalDuplicateAndLengthChecks(t *testing.T) {
	const id = "1234567890abcdef"
	r := directory.Record{ID: id, Seq: 1, Body: []byte("self")}
	if _, ok := directory.DecodeResponse(directory.EncodeResponse(map[string]directory.Record{"a": r, "b": r})); ok {
		t.Fatal("duplicate member")
	}
	mail := wire.Encoder(directory.EncodeRequest(directory.Record{ID: id, Mail: map[string][]byte{"aaaaaaaaaaaaaaaa": {1}}}))
	mail[len(mail)-11] = 2 // Duplicate the only ten-byte letter.
	mail = append(mail, mail[len(mail)-10:]...)
	if _, ok := directory.DecodeRequest(mail); ok {
		t.Fatal("duplicate destination")
	}
	one := encodeOffers(map[string]offer{"udp4": {Generation: 1}})
	twice := append([]byte{2}, one[1:]...)
	twice = append(twice, one[1:]...)
	if _, ok := decodeOffers(twice); ok {
		t.Fatal("duplicate transport")
	}
	for _, o := range []offer{
		{User: strings.Repeat("x", 257)}, {Password: strings.Repeat("x", 257)},
		{Candidates: make([]string, maxCandidates+1)}, {Candidates: []string{strings.Repeat("x", 1025)}},
	} {
		if _, ok := decodeOffers(encodeOffers(map[string]offer{"tcp6": o})); ok {
			t.Fatal("oversized ICE description")
		}
	}
	for _, rec := range []directory.Record{
		{ID: id, Body: make([]byte, directory.MaxProfile+1)},
		{ID: id, Avatar: make([]byte, directory.MaxAvatarEnvelope+1)}, {ID: id, Letter: make([]byte, directory.MaxLetter+1)},
	} {
		if _, ok := directory.DecodeRequest(directory.EncodeRequest(rec)); ok {
			t.Fatal("oversized record")
		}
	}
}

func TestSignalAdmissionIgnoresInvalidRequests(t *testing.T) {
	h := directory.New("1111111111111111", nil)
	post := func(raw []byte) int {
		req := httptest.NewRequest(http.MethodPost, signaling.Path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer token")
		reply := httptest.NewRecorder()
		signaling.Endpoint{Book: h, Token: "token"}.ServeHTTP(reply, req)
		return reply.Code
	}
	for _, rec := range []directory.Record{
		{Slot: 1}, {Order: 1}, {Full: true}, {Beat: 1}, {Letter: []byte("reply")},
	} {
		rec.ID, rec.Seq, rec.Body = "2222222222222222", 1, []byte("hello")
		if code := post(directory.EncodeRequest(rec)); code != http.StatusBadRequest {
			t.Fatalf("accepted server-only fields: %d", code)
		}
	}
	status := post(make([]byte, directory.MaxSignalRequest+1))
	count, cursor := h.Size()
	if status != http.StatusBadRequest || cursor != 0 || count != 0 {
		t.Fatal("invalid request altered the directory")
	}
	rec := directory.Record{ID: "2222222222222222", Seq: 1, Body: []byte("hello")}
	status = post(directory.EncodeRequest(rec))
	count, _ = h.Size()
	if status != http.StatusOK || count != 1 {
		t.Fatal("valid registration failed")
	}
}

func checkRoundTrip[T any](t *testing.T, b []byte, decode func([]byte) (T, bool), encode func(T) []byte) {
	t.Helper()
	v, valid := decode(b)
	if !valid {
		return
	}
	got, ok := decode(encode(v))
	if !ok || !reflect.DeepEqual(got, v) {
		t.Fatal("wire round trip changed content")
	}
}

func FuzzSignalWire(f *testing.F) {
	const id = "1234567890abcdef"
	f.Add(encodeHello(hello{Name: "桃", Networks: allTransports}))
	f.Add(encodeOffers(map[string]offer{"udp4": {Generation: 1, Candidates: []string{"first"}}}))
	f.Add(encodeOffers(map[string]offer{"udp4": {Generation: 1, Complete: true, Punch: traversal.Offer{Addr: netip.MustParseAddr("198.51.100.1"), Port: 41000, Mode: traversal.Variable, Delta: 1}}}))
	f.Add(directory.EncodeRequest(directory.Record{ID: id, Mail: map[string][]byte{"aaaaaaaaaaaaaaaa": {1}}, Seq: 3}))
	f.Add(directory.EncodeResponse(map[string]directory.Record{id: {ID: id, Slot: 1, Letter: []byte{42}}}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > directory.MaxSignalRequest {
			return
		}
		checkRoundTrip(t, raw, decodeHello, encodeHello)
		checkRoundTrip(t, raw, decodeOffers, encodeOffers)
		checkRoundTrip(t, raw, directory.DecodeRequest, directory.EncodeRequest)
		checkRoundTrip(t, raw, directory.DecodeResponse, directory.EncodeResponse)
	})
}
