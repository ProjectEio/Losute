package tunnel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"
)

// GitHubClientID is Microsoft's public GitHub OAuth App client ID used by
// VS Code Dev Tunnels CLI (cli/src/auth.rs) for device-code authentication.
// Unlike the Iv1.* GitHub App ID, this classic OAuth App completes GitHub's
// /login/device confirmation cleanly without 404 redirects and issues durable
// OAuth tokens that work with Dev Tunnels via `github client_id=<id> <token>`.
const GitHubClientID = "01ab8ac9400c4e429b23"

var github = oauth2.Config{
	ClientID: GitHubClientID,
	Scopes:   []string{"read:user", "read:org"},
	Endpoint: oauth2.Endpoint{DeviceAuthURL: "https://github.com/login/device/code", TokenURL: "https://github.com/login/oauth/access_token", AuthStyle: oauth2.AuthStyleInParams},
}
var apiClient = &http.Client{
	Transport:     serviceTransport(),
	Timeout:       15 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// A failed initial TCP connection on mobile can otherwise consume the whole
// authorization timeout. Redial before any HTTP bytes have been sent, without
// replaying a device-code request or changing the system proxy or TLS policy.
func serviceTransport() *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	d := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	tr.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		conn, err := d.DialContext(ctx, network, address)
		var timeout net.Error
		if ctx.Err() == nil && errors.As(err, &timeout) && timeout.Timeout() {
			return d.DialContext(ctx, network, address)
		}
		return conn, err
	}
	return tr
}

type LoginStatus struct {
	Connected       bool
	UserCode, Error string
	ExpiresAt       int64
}

// TokenStore persists an authorized OAuth token across app restarts.
type TokenStore interface {
	Save(accessToken string, expiry time.Time) error
	Clear() error
}

// Account manages the GitHub device-flow session. Never return device codes
// or tokens to the browser; only the short user code and connection state are
// exposed via Status.
type Account struct {
	mu         sync.Mutex
	token      *oauth2.Token
	status     LoginStatus
	cancel     context.CancelFunc
	generation uint64
	store      TokenStore
}

func (a *Account) SetStore(store TokenStore) {
	a.mu.Lock()
	a.store = store
	a.mu.Unlock()
}

func (a *Account) Restore(accessToken string, expiry time.Time) {
	if accessToken == "" {
		return
	}
	token := &oauth2.Token{AccessToken: accessToken, Expiry: expiry}
	if !token.Valid() {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != nil || a.cancel != nil {
		return
	}
	a.token = token
	a.status = LoginStatus{Connected: true}
}

func (a *Account) Status() LoginStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.Connected && !a.token.Valid() {
		a.token = nil
		a.status = LoginStatus{Error: "登录已过期"}
		if a.store != nil {
			_ = a.store.Clear()
		}
	}
	return a.status
}

func (a *Account) access() string {
	if a == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.token.Valid() {
		return ""
	}
	return a.token.AccessToken
}

func (a *Account) invalidate(accessToken string) {
	if a == nil || accessToken == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != nil && a.token.AccessToken == accessToken {
		a.token = nil
		a.status = LoginStatus{Error: errUnauthorized.Error()}
		if a.store != nil {
			_ = a.store.Clear()
		}
	}
}

// Close stops any in-flight login polling on shutdown without erasing a saved token.
func (a *Account) Close() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
		a.generation++
		if !a.status.Connected {
			a.status = LoginStatus{}
		}
	}
	a.mu.Unlock()
}

func (a *Account) Logout() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cancel != nil {
		a.cancel()
		a.cancel = nil
	}
	a.generation++
	a.token = nil
	a.status = LoginStatus{}
	if a.store != nil {
		_ = a.store.Clear()
	}
}

func (a *Account) Login(parent context.Context) error {
	return a.login(parent, github, apiClient)
}
func (a *Account) login(parent context.Context, config oauth2.Config, client *http.Client) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.generation++
	generation := a.generation
	a.cancel = cancel
	a.status = LoginStatus{}
	a.token = nil
	a.mu.Unlock()
	form := url.Values{"client_id": {config.ClientID}}
	if len(config.Scopes) > 0 {
		form.Set("scope", strings.Join(config.Scopes, " "))
	}
	code, status, err := deviceRequest(ctx, client, config.Endpoint.DeviceAuthURL, form)
	if err != nil || status != http.StatusOK || code.Error != "" || code.DeviceCode == "" || code.UserCode == "" ||
		code.VerificationURI != "https://github.com/login/device" || code.Interval < 0 || code.Interval > 900 || code.ExpiresIn < 1 || code.ExpiresIn > 900 {
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		if generation != a.generation {
			return context.Canceled
		}
		a.cancel = nil
		return deviceError("获取验证码", status, code.Error)
	}
	expires := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
	a.mu.Lock()
	if generation != a.generation {
		a.mu.Unlock()
		cancel()
		return context.Canceled
	}
	a.status = LoginStatus{UserCode: code.UserCode, ExpiresAt: expires.UnixMilli()}
	a.mu.Unlock()
	go func() {
		defer cancel()
		poll, stop := context.WithDeadline(ctx, expires)
		defer stop()
		token, err := pollDevice(poll, config, client, code, func(message string) {
			a.mu.Lock()
			defer a.mu.Unlock()
			if generation == a.generation {
				a.status.Error = message
			}
		})
		a.mu.Lock()
		defer a.mu.Unlock()
		if generation != a.generation {
			return
		}
		a.cancel = nil
		if err != nil {
			a.status = LoginStatus{Error: err.Error()}
			return
		}
		a.token = token
		a.status = LoginStatus{Connected: true}
		if a.store != nil {
			_ = a.store.Save(token.AccessToken, token.Expiry)
		}
	}()
	return nil
}

// Do not pass a raw provider body, device code, token, or proxy URL to the UI.
type deviceReply struct {
	UserCode        string `json:"user_code"`
	DeviceCode      string `json:"device_code"`
	VerificationURI string `json:"verification_uri"`
	Interval        int    `json:"interval"`
	AccessToken     string `json:"access_token"`
	ExpiresIn       int    `json:"expires_in"`
	Error           string `json:"error"`
}

func deviceRequest(ctx context.Context, client *http.Client, endpoint string, form url.Values) (deviceReply, int, error) {
	var result deviceReply
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return result, 0, err
	}
	req.Header.Set("User-Agent", "Losute/1.0")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	res, err := client.Do(req)
	if err != nil {
		return result, 0, err
	}
	defer res.Body.Close()
	err = json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&result)
	return result, res.StatusCode, err
}

// Measure the interval from the end of each request. A ticker can poll too
// soon after a slow response. Retain the same code across temporary outages.
func pollDevice(ctx context.Context, config oauth2.Config, client *http.Client, code deviceReply, report func(string)) (*oauth2.Token, error) {
	form := url.Values{"client_id": {config.ClientID}, "device_code": {code.DeviceCode},
		"grant_type": {"urn:ietf:params:oauth:grant-type:device_code"}}
	interval := code.Interval
	if interval == 0 {
		interval = 5
	}
	delay := interval
	for {
		select {
		case <-ctx.Done():
			return nil, deviceError("", 0, "expired_token")
		case <-time.After(time.Duration(delay)*time.Second + 150*time.Millisecond):
		}
		reply, status, err := deviceRequest(ctx, client, config.Endpoint.TokenURL, form)
		if ctx.Err() != nil {
			return nil, deviceError("", 0, "expired_token")
		}
		// A phone can change networks while its browser is in the foreground.
		// Keep the device grant until expiry and back off without creating
		// another code. Never infer success from the browser redirect.
		switch {
		case status == 429 || reply.Error == "slow_down":
			interval = min(900, max(interval+5, reply.Interval))
			delay = interval
			report("GitHub 要求降低查询频率，正在等待授权结果")
			continue
		case err == nil && (status == 200 || status == 400) && reply.Error == "authorization_pending":
			delay = interval
			report("")
			continue
		case status == 0 || status == 408 || status >= 500 || status == 404 && reply.Error == "":
			delay = max(interval, min(30, delay*2))
			reason := "连接中断"
			if status != 0 {
				reason = fmt.Sprintf("收到 HTTP %d", status)
			}
			report(fmt.Sprintf("查询 GitHub 授权结果时%s，%d 秒后自动重试。请保留当前验证码。", reason, delay))
			continue
		}
		if err != nil || status != 200 || reply.Error != "" || reply.AccessToken == "" {
			return nil, deviceError("确认授权", status, reply.Error)
		}
		token := &oauth2.Token{AccessToken: reply.AccessToken}
		if reply.ExpiresIn > 0 {
			token.Expiry = time.Now().Add(time.Duration(reply.ExpiresIn) * time.Second)
		}
		if !token.Valid() {
			return nil, deviceError("", 0, "expired_token")
		}
		return token, nil
	}
}

func deviceError(stage string, status int, code string) error {
	switch code {
	case "expired_token", "token_expired":
		return errors.New("GitHub 验证码已过期，请重新登录")
	case "access_denied":
		return errors.New("GitHub 授权已被拒绝或取消")
	case "incorrect_device_code":
		return errors.New("GitHub 未接受本次设备码，请先在浏览器登录 GitHub，再获取新码")
	case "incorrect_client_credentials", "device_flow_disabled":
		return errors.New("GitHub 暂不接受 Dev Tunnels 的设备授权")
	}
	switch status {
	case 0:
		return fmt.Errorf("GitHub %s时连接中断，请检查网络或代理", stage)
	case 200:
		return fmt.Errorf("GitHub %s时未返回有效结果，请重新登录", stage)
	case 404:
		return fmt.Errorf("GitHub %s接口返回 HTTP 404，请先在浏览器登录 GitHub，再获取新码", stage)
	case 429:
		return errors.New("GitHub 请求过于频繁（HTTP 429），请稍后再试")
	}
	return fmt.Errorf("GitHub %s失败（HTTP %d）", stage, status)
}
