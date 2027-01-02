package direct

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"

	"losute/internal/direct/directory"
	"losute/internal/direct/wire"
	"losute/internal/traversal"
)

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
