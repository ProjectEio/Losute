package direct

import (
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net/http"

	"losute/internal/direct/signaling"
)

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead && r.URL.Path == signaling.Path {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Losute-ICE", signaling.Version)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != signaling.Path {
		http.NotFound(w, r)
		return
	}
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+h.token)) != 1 {
		http.Error(w, "denied", http.StatusForbidden)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxSignalRequest))
	if err != nil {
		http.Error(w, "bad record", http.StatusBadRequest)
		return
	}
	in, ok := decodeSignalRequest(raw)
	if !ok || in.ID == h.self || !in.valid() {
		http.Error(w, "bad record", http.StatusBadRequest)
		return
	}
	records := h.update(in)
	if records != nil && len(records) == 0 && in.Cursor != 0 {
		http.Error(w, "expired", http.StatusGone)
		return
	}
	if records == nil {
		http.Error(w, "room full", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(encodeSignalResponse(records))
}

var errExpired = errors.New("成员租期已过，重新注册")

func (i Invitation) exchange(ctx context.Context, rec record) (map[string]record, error) {
	res, err := signaling.Post(ctx, i.base, i.provider, i.token, encodeSignalRequest(rec))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode == http.StatusConflict {
		return nil, fmt.Errorf("网络已满，最多 %d 人", maxMembers)
	}
	if res.StatusCode == http.StatusGone {
		return nil, errExpired
	}
	if res.StatusCode == http.StatusNotFound {
		return nil, errors.New("邀请入口返回 HTTP 404，请邀请人确认入口仍在运行，或重新生成邀请码")
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("邀请服务返回 %d，请检查邀请码", res.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, maxSignalResponse+1))
	if err != nil || len(body) > maxSignalResponse {
		return nil, errors.New("无效的邀请响应")
	}
	items, ok := decodeSignalResponse(body)
	if !ok {
		return nil, errors.New("无效的邀请响应")
	}
	return items, nil
}
