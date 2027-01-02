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

	"losute/internal/direct/signaling"
	"losute/internal/direct/wire"
	"losute/internal/traversal"
)

func TestSignalSize254(t *testing.T) {
	rows := make(map[string]record, maxMembers)
	r := record{
		Seq: math.MaxUint64, Beat: math.MaxUint64, Cursor: math.MaxUint64, Order: math.MaxUint64,
		AvatarSet: true, Body: make([]byte, maxProfile), Avatar: make([]byte, maxAvatarEnvelope),
		Letter: make([]byte, maxLetter),
	}
	for i := 1; i <= maxMembers; i++ {
		r.ID = fmt.Sprintf("%016x", i)
		r.Slot = byte(i)
		rows[r.ID] = r
	}
	raw := encodeSignalResponse(rows)
	if len(raw) > maxSignalResponse {
		t.Fatalf("full response %d exceeds %d", len(raw), maxSignalResponse)
	}
	got, ok := decodeSignalResponse(raw)
	if !ok || !reflect.DeepEqual(got, rows) {
		t.Fatal("full roster failed to decode")
	}
	request := record{ID: "ffffffffffffffff", Seq: math.MaxUint64, Cursor: math.MaxUint64,
		Body: r.Body, Avatar: r.Avatar, AvatarSet: true, Mail: make(map[string][]byte)}
	for i := 1; i <= maxBatch; i++ {
		request.Mail[fmt.Sprintf("%016x", i)] = r.Letter
	}
	batch := encodeSignalRequest(request)
	if len(batch) > maxSignalRequest {
		t.Fatalf("candidate batch too large: %d", len(batch))
	}
	if in, ok := decodeSignalRequest(batch); !ok || !in.valid() || !reflect.DeepEqual(request, in) {
		t.Fatal("maximum batch failed to decode")
	}
	t.Logf("full response %d/%d bytes, %d letters per request %d/%d bytes", len(raw), maxSignalResponse, maxBatch, len(batch), maxSignalRequest)
	request.Mail["eeeeeeeeeeeeeeee"] = r.Letter
	if _, ok := decodeSignalRequest(encodeSignalRequest(request)); ok {
		t.Fatal("oversized batch accepted")
	}
}

func TestSignalDuplicateAndLengthChecks(t *testing.T) {
	const id = "1234567890abcdef"
	r := record{ID: id, Seq: 1, Body: []byte("self")}
	if _, ok := decodeSignalResponse(encodeSignalResponse(map[string]record{"a": r, "b": r})); ok {
		t.Fatal("duplicate member")
	}
	versions := wire.Encoder{2}
	for i := range 2 {
		versions.ID(id)
		versions.Number(uint64(i + 1))
	}
	var delta meshDelta
	if delta.decode(versions, true) {
		t.Fatal("duplicate inventory entry")
	}
	mail := wire.Encoder(encodeSignalRequest(record{ID: id, Mail: map[string][]byte{"aaaaaaaaaaaaaaaa": {1}}}))
	mail[len(mail)-11] = 2 // Duplicate the only ten-byte letter.
	mail = append(mail, mail[len(mail)-10:]...)
	if _, ok := decodeSignalRequest(mail); ok {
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
	for _, rec := range []record{
		{ID: id, Body: make([]byte, maxProfile+1)},
		{ID: id, Avatar: make([]byte, maxAvatarEnvelope+1)}, {ID: id, Letter: make([]byte, maxLetter+1)},
	} {
		if _, ok := decodeSignalRequest(encodeSignalRequest(rec)); ok {
			t.Fatal("oversized record")
		}
	}
}

func TestSignalAdmissionIgnoresInvalidRequests(t *testing.T) {
	h := newBook("1111111111111111", "token", nil)
	post := func(raw []byte) int {
		req := httptest.NewRequest(http.MethodPost, signaling.Path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer token")
		reply := httptest.NewRecorder()
		h.ServeHTTP(reply, req)
		return reply.Code
	}
	for _, rec := range []record{
		{Slot: 1}, {Order: 1}, {Full: true}, {Beat: 1}, {Letter: []byte("reply")},
	} {
		rec.ID, rec.Seq, rec.Body = "2222222222222222", 1, []byte("hello")
		if code := post(encodeSignalRequest(rec)); code != http.StatusBadRequest {
			t.Fatalf("accepted server-only fields: %d", code)
		}
	}
	if post(make([]byte, maxSignalRequest+1)) != http.StatusBadRequest || h.revision != 0 || len(h.records) != 0 {
		t.Fatal("invalid request altered the directory")
	}
	rec := record{ID: "2222222222222222", Seq: 1, Body: []byte("hello")}
	if post(encodeSignalRequest(rec)) != http.StatusOK || len(h.records) != 1 {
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
	f.Add(encodeSignalRequest(record{ID: id, Mail: map[string][]byte{"aaaaaaaaaaaaaaaa": {1}}, Seq: 3}))
	f.Add(encodeSignalResponse(map[string]record{id: {ID: id, Slot: 1, Letter: []byte{42}}}))
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, raw []byte) {
		if len(raw) > maxSignalRequest {
			return
		}
		checkRoundTrip(t, raw, decodeHello, encodeHello)
		checkRoundTrip(t, raw, decodeOffers, encodeOffers)
		checkRoundTrip(t, raw, decodeSignalRequest, encodeSignalRequest)
		checkRoundTrip(t, raw, decodeSignalResponse, encodeSignalResponse)
	})
}
