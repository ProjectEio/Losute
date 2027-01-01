package direct

import (
	"bytes"
	"context"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"time"

	"losute/pkg/tunnel"
)

func (h *hub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodHead && r.URL.Path == invitePath {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Losute-ICE", signalVersion)
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Method != http.MethodPost || r.URL.Path != invitePath {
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

var client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

var errExpired = errors.New("成员租期已过，重新注册")

func (i Invitation) exchange(ctx context.Context, rec record) (map[string]record, error) {
	payload := encodeSignalRequest(rec)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, i.base+invitePath, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+i.token)
	if i.provider == tunnel.ProviderDevTunnel {
		req.Header.Set("X-Tunnel-Skip-AntiPhishing-Page", "true")
	}
	res, err := client.Do(req)
	if err != nil {
		var dns *net.DNSError
		if errors.As(err, &dns) {
			return nil, errors.New("无法解析邀请入口，新建入口可能需要约一分钟才能连通")
		}
		return nil, errors.New("暂时无法连接邀请人，请等待对方的入口验证完成后重试")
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
