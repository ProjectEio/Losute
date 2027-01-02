package signaling

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"losute/internal/direct/directory"
	"losute/pkg/tunnel"
)

func TestSignalAdmissionIgnoresInvalidRequests(t *testing.T) {
	h := directory.New("1111111111111111", nil)
	post := func(raw []byte) int {
		req := httptest.NewRequest(http.MethodPost, Path, bytes.NewReader(raw))
		req.Header.Set("Authorization", "Bearer token")
		reply := httptest.NewRecorder()
		Endpoint{Book: h, Token: "token"}.ServeHTTP(reply, req)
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

func TestInvitationTransports(t *testing.T) {
	const host, guest = "1111111111111111", "2222222222222222"
	local := httptest.NewServer(Endpoint{Book: directory.New(host, nil), Token: "test"})
	defer local.Close()
	handle := ChannelHandler(directory.New(host, nil))
	for _, tc := range []struct {
		name   string
		record directory.Record
		want   error
	}{
		{"register", directory.Record{ID: guest, Seq: 1, Body: []byte("hello")}, nil},
		{"forged slot", directory.Record{ID: guest, Slot: 1}, directory.ErrInvalid},
		{"self", directory.Record{ID: host, Seq: 2, Body: []byte("hello")}, directory.ErrInvalid},
		{"leave", directory.Record{ID: guest}, nil},
		{"expired", directory.Record{ID: guest, Cursor: 1, Seq: 3}, directory.ErrExpired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, errA := ExchangeLocal(t.Context(), local.URL, tunnel.ProviderLocal, "test", tc.record)
			b, errB := ChannelReply(handle(directory.EncodeRequest(tc.record)))
			if !errors.Is(errA, tc.want) || !errors.Is(errB, tc.want) || !reflect.DeepEqual(a, b) {
				t.Fatalf("HTTP: %v (%v), channel: %v (%v)", a, errA, b, errB)
			}
		})
	}
	for _, bad := range [][]byte{nil, {0}, {0, http.StatusOK}, {0, http.StatusOK, 0}} {
		if _, err := ChannelReply(bad); !errors.Is(err, errInvalidReply) {
			t.Fatalf("malformed channel reply %x: %v", bad, err)
		}
	}
}
