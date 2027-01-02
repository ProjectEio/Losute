package signaling

import (
	"crypto/subtle"
	"errors"
	"io"
	"net/http"

	"losute/internal/direct/directory"
)

// Endpoint authenticates local invitation requests before reading the body.
type Endpoint struct {
	Book  *directory.Book
	Token string
}

func (e Endpoint) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead && r.URL.Path == Path {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Losute-ICE", Version)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != Path {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+e.Token)) != 1 {
		http.Error(w, "denied", http.StatusForbidden)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, directory.MaxSignalRequest))
	if err != nil {
		http.Error(w, "bad record", http.StatusBadRequest)
		return
	}
	status, body := respond(e.Book, raw)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// Both transports apply the same record validation and status codes.
func respond(book *directory.Book, raw []byte) (int, []byte) {
	if len(raw) > directory.MaxSignalRequest {
		return http.StatusBadRequest, nil
	}
	in, ok := directory.DecodeRequest(raw)
	if !ok {
		return http.StatusBadRequest, nil
	}
	records, err := book.Admit(in)
	switch {
	case errors.Is(err, directory.ErrExpired):
		return http.StatusGone, nil
	case errors.Is(err, directory.ErrFull):
		return http.StatusConflict, nil
	case err != nil:
		return http.StatusBadRequest, nil
	}
	return http.StatusOK, directory.EncodeResponse(records)
}
