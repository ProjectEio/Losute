package tunnel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

const serviceDomain = ".rel.tunnels.api.visualstudio.com"
const apiVersion = "api-version=2023-09-27-preview"

var errUnauthorized = errors.New("未获得 Dev Tunnels 授权，请重新登录")

type devService struct {
	client  *http.Client
	connect func(context.Context, string, string, string, int) (func() error, error)
}
type devTunnel struct {
	TunnelID, ClusterID string
	AccessTokens        map[string]string
	Ports               []struct {
		PortNumber         int
		PortForwardingURIs []string
	}
}
type devEndpoint struct{ HostRelayURI, PortURIFormat string }

func (a *Account) host(ctx context.Context, port int) (string, func() error, error) {
	provider, token, refreshed, err := a.credentials(ctx, false)
	if err != nil {
		return "", nil, err
	}
	svc := devService{apiClient, connectRelay}
	public, wait, err := svc.publish(ctx, provider, token, port)
	if errors.Is(err, errUnauthorized) && !refreshed {
		if provider2, token2, _, rerr := a.credentials(ctx, true); rerr == nil && token2 != "" {
			public, wait, err = svc.publish(ctx, provider2, token2, port)
			token = token2
		}
	}
	if errors.Is(err, errUnauthorized) {
		a.invalidate(token)
	}
	return public, wait, err
}

// Use the SDK's create-only contract. Never follow an arbitrary Location
// header with a GitHub credential or include an API response body in errors.
func (s devService) request(ctx context.Context, method, uri, auth string, body, out any) error {
	var data []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		data = b
	}
	req, err := http.NewRequestWithContext(ctx, method, uri, bytes.NewReader(data))
	if err != nil {
		return errors.New("无效的 Dev Tunnels 地址")
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("User-Agent", "Losute/1.0")
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if method == http.MethodPut && !strings.Contains(uri, "/endpoints/") {
		req.Header.Set("If-None-Match", "*")
	}
	res, err := s.client.Do(req)
	if err != nil {
		return errors.New("无法连接 Dev Tunnels 管理服务")
	}
	defer res.Body.Close()
	if res.StatusCode == 401 || res.StatusCode == 403 {
		return errUnauthorized
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("请求 Dev Tunnels 失败（HTTP %d）", res.StatusCode)
	}
	if out != nil && json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(out) != nil {
		return errors.New("无法读取 Dev Tunnels 返回的数据")
	}
	return nil
}

func (s devService) publish(ctx context.Context, provider AuthProvider, token string, port int) (string, func() error, error) {
	id := "losute-" + uuid.NewString()[:13]
	path := "/tunnels/" + id
	base := "https://global" + serviceDomain + path
	auth := provider.authHeader(token)
	// Only this ephemeral HTTP signaling port accepts anonymous connections.
	data := map[string]any{
		"tunnelId":      id,
		"ports":         []any{map[string]any{"portNumber": port, "protocol": "http"}},
		"accessControl": map[string]any{"entries": []any{map[string]any{"type": "Anonymous", "scopes": []string{"connect"}, "subjects": []string{}}}},
	}
	var t devTunnel
	err := s.request(ctx, http.MethodPut, base+"?"+apiVersion+"&includePorts=true&tokenScopes=host", auth, data, &t)
	if err != nil {
		return "", nil, err
	}
	validCluster := clusterLabel(t.ClusterID)
	if validCluster {
		base = "https://" + t.ClusterID + serviceDomain + path
	}
	remove := func() error {
		clean, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		return s.request(clean, http.MethodDelete, base+"?"+apiVersion, auth, nil, nil)
	}
	failed := true
	defer func() {
		if failed {
			_ = remove()
		}
	}()
	hostToken := t.AccessTokens["host"]
	if t.TunnelID != id || !validCluster || hostToken == "" {
		return "", nil, errors.New("未获得 Dev Tunnels 托管凭据")
	}
	host := uuid.NewString()
	endpoint := host + "-relay"
	var ep devEndpoint
	err = s.request(ctx, http.MethodPut, base+"/endpoints/"+endpoint+"?"+apiVersion+"&connectionMode=TunnelRelay", "tunnel "+hostToken,
		map[string]string{"id": endpoint, "hostId": host, "connectionMode": "TunnelRelay"}, &ep)
	if err != nil {
		return "", nil, err
	}
	relay, err := url.Parse(ep.HostRelayURI)
	if err != nil || relay.Scheme != "wss" || relay.User != nil || relay.Port() != "" && relay.Port() != "443" || !strings.HasSuffix(relay.Hostname(), serviceDomain) {
		return "", nil, errors.New("无效的 Dev Tunnels 托管地址")
	}
	public := t.publicURL(port, ep.PortURIFormat)
	if public == "" {
		return "", nil, errors.New("未获得 Dev Tunnels 邀请地址")
	}
	wait, err := s.connect(ctx, ep.HostRelayURI, host, hostToken, port)
	if err != nil {
		return "", nil, errors.New("无法连接 Dev Tunnels 托管服务")
	}
	failed = false
	return public, func() error { return errors.Join(wait(), remove()) }, nil
}

func (t devTunnel) publicURL(port int, format string) string {
	portStr := strconv.Itoa(port)
	prefix := "https://" + t.TunnelID + "-" + portStr
	direct, regional := prefix+".devtunnels.ms", prefix+"."+t.ClusterID+".devtunnels.ms"
	match := func(raw string) string {
		url := strings.TrimSuffix(raw, "/")
		if (url == direct || url == regional) && PublicProvider(url) == ProviderDevTunnel {
			return url
		}
		return ""
	}
	for _, p := range t.Ports {
		if p.PortNumber == port {
			for _, raw := range p.PortForwardingURIs {
				if url := match(raw); url != "" {
					return url
				}
			}
		}
	}
	return match(strings.ReplaceAll(format, "{port}", portStr))
}
