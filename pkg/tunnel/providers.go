package tunnel

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"github.com/luank3/flared"
)

type Provider string

const (
	ProviderLocal       Provider = "local"
	ProviderDevTunnel   Provider = "devtunnel"
	ProviderCloudflared Provider = "cloudflared"
)

func (p Provider) Public() bool {
	return p == ProviderCloudflared || p == ProviderDevTunnel
}

// Open publishes one local signaling listener. The session owns cancellation
// and calls wait to drain any resources acquired by the provider.
func Open(ctx context.Context, provider Provider, port int, account *Account) (string, func() error, error) {
	switch provider {
	case ProviderLocal:
		return origin(port), nil, nil
	case ProviderDevTunnel:
		return account.host(ctx, port)
	case ProviderCloudflared:
		return quickTunnel(ctx, port)
	default:
		return "", nil, errors.New("请选择可用的邀请方式")
	}
}

func origin(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }

// flared includes an upstream response in some errors. Extract only a known
// status or stage, never the raw message, generated URL or credentials.
func quickError(err error) error {
	_, tail, _ := strings.Cut(err.Error(), "status ")
	status, _, _ := strings.Cut(tail, ":")
	status = strings.TrimSuffix(status, ")")
	if code, _ := strconv.Atoi(status); len(status) == 3 && code >= 100 && code < 600 {
		switch code {
		case 429:
			return errors.New("申请 Cloudflare 邀请过于频繁（HTTP 429），请稍后重试或改用 Dev Tunnels")
		case 403:
			return errors.New("邀请申请被 Cloudflare 拒绝（HTTP 403），请检查网络或改用 Dev Tunnels")
		default:
			return fmt.Errorf("申请 Cloudflare 邀请时收到异常响应（HTTP %d）", code)
		}
	}
	var dns *net.DNSError
	switch {
	case errors.As(err, &dns):
		return errors.New("无法解析 Cloudflare 服务地址，请检查 DNS 或代理")
	case strings.Contains(err.Error(), "Cloudflare edge"):
		return errors.New("未连上 Cloudflare 边缘节点，请检查出站 UDP / TCP 7844 或改用 Dev Tunnels")
	case errors.Is(err, context.DeadlineExceeded):
		return errors.New("申请 Cloudflare 邀请超时，请检查网络或代理")
	case errors.Is(err, context.Canceled):
		return errors.New("已取消 Cloudflare 邀请")
	}
	return errors.New("无法申请 Cloudflare 邀请，请检查网络、代理或改用 Dev Tunnels")
}

func quickTunnel(ctx context.Context, port int) (string, func() error, error) {
	t, err := flared.Start(ctx, flared.Options{OriginURL: origin(port), Protocol: "auto", Timeout: 28 * time.Second})
	if err != nil {
		return "", nil, quickError(err)
	}
	if PublicProvider(t.URL()) != ProviderCloudflared {
		return "", t.Wait, errors.New("无效的 Cloudflare 域名")
	}
	return t.URL(), t.Wait, nil
}
