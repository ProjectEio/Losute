// Package signaling exchanges directory records over loopback HTTP and
// authenticated invitation channels. Room keys stay with the session.
package signaling

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"time"

	"losute/internal/direct/directory"
	"losute/pkg/tunnel"
)

const Version = "3"
const Path = "/v" + Version + "/ice"

var client = &http.Client{Timeout: 5 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func request(ctx context.Context, base string, provider tunnel.Provider, method string, body io.Reader) (*http.Request, error) {
	if provider != tunnel.ProviderLocal {
		return nil, errors.New("仅限本机测试")
	}
	return http.NewRequestWithContext(ctx, method, base+Path, body)
}

func post(ctx context.Context, base string, provider tunnel.Provider, token string, payload []byte) (*http.Response, error) {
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

// ExchangeLocal posts one record to a loopback invitation endpoint.
func ExchangeLocal(ctx context.Context, base string, provider tunnel.Provider, token string, rec directory.Record) (map[string]directory.Record, error) {
	res, err := post(ctx, base, provider, token, directory.EncodeRequest(rec))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	var body []byte
	if res.StatusCode == http.StatusOK {
		body, err = io.ReadAll(io.LimitReader(res.Body, directory.MaxSignalResponse+1))
		if err != nil {
			return nil, errInvalidReply
		}
	}
	return decodeReply(res.StatusCode, body)
}
