// Package signaling handles the invitation HTTP transport. It never sees
// a room's secret or interprets the encrypted membership records.
package signaling

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"losute/pkg/tunnel"
)

const Version = "3"
const Path = "/v" + Version + "/ice"

var client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func request(ctx context.Context, base string, provider tunnel.Provider, method string, body io.Reader) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, base+Path, body)
	if err != nil {
		return nil, err
	}
	if provider == tunnel.ProviderDevTunnel {
		req.Header.Set("X-Tunnel-Skip-AntiPhishing-Page", "true")
	}
	return req, nil
}

func Post(ctx context.Context, base string, provider tunnel.Provider, token string, payload []byte) (*http.Response, error) {
	req, err := request(ctx, base, provider, http.MethodPost, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set("Accept", "application/octet-stream")
	req.Header.Set("Authorization", "Bearer "+token)
	res, err := client.Do(req)
	if err == nil {
		return res, nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	switch failure(err) {
	case "dns":
		return nil, errors.New("无法解析邀请入口域名")
	case "timeout":
		return nil, errors.New("连接邀请入口超时")
	default:
		return nil, errors.New("无法连接邀请入口，请检查网络或邀请通道")
	}
}

func failure(err error) string {
	if e, ok := errors.AsType[net.Error](err); ok && e.Timeout() {
		return "timeout"
	}
	if _, ok := errors.AsType[*net.DNSError](err); ok {
		return "dns"
	}
	return "unreachable"
}
