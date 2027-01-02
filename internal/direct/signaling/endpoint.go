package signaling

import (
	"crypto/subtle"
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
	status, body := Respond(e.Book, raw)
	if status != http.StatusOK {
		w.WriteHeader(status)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(body)
}

// Respond applies the same record validation and status codes to both transports.
func Respond(book *directory.Book, raw []byte) (int, []byte) {
	in, ok := directory.DecodeRequest(raw)
	if !ok {
		return http.StatusBadRequest, nil
	}
	records, accepted := book.Admit(in)
	if !accepted {
		return http.StatusBadRequest, nil
	}
	if records != nil && len(records) == 0 && in.Cursor != 0 {
		return http.StatusGone, nil
	}
	if records == nil {
		return http.StatusConflict, nil
	}
	return http.StatusOK, directory.EncodeResponse(records)
}
