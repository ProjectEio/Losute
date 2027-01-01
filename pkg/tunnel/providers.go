package tunnel

import (
	"context"
	"errors"
	"fmt"
)

type Provider string

const (
	ProviderLocal     Provider = "local"
	ProviderDevTunnel Provider = "devtunnel"
)

func (p Provider) Public() bool {
	return p == ProviderDevTunnel
}

// Open publishes one local signaling listener. The session owns cancellation
// and calls wait to drain any resources acquired by the provider.
func Open(ctx context.Context, provider Provider, port int, account *Account) (string, func() error, error) {
	switch provider {
	case ProviderLocal:
		return origin(port), nil, nil
	case ProviderDevTunnel:
		return account.host(ctx, port)
	default:
		return "", nil, errors.New("请选择可用的邀请方式")
	}
}

func origin(port int) string { return fmt.Sprintf("http://127.0.0.1:%d", port) }
