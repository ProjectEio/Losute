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

type AuthProvider string

const (
	AuthGitHub    AuthProvider = "github"
	AuthMicrosoft AuthProvider = "microsoft"
)

// Public OAuth client IDs for Dev Tunnels device-code authentication:
// GitHub uses VS Code's public OAuth App; Microsoft uses the official Dev
// Tunnels CLI public client ID so both personal Microsoft accounts (MSA) and
// organizational Entra ID accounts work on the /common endpoint.
const (
	GitHubClientID     = "01ab8ac9400c4e429b23"
	MicrosoftClientID  = "c0df98ca-23b4-4bce-bb9f-72039b28d3a5"
	devTunnelsAppID    = "46da2f7e-b5ef-422a-88d4-2a7f9de6a0b2"
	GitHubDeviceURL    = "https://github.com/login/device"
	MicrosoftDeviceURL = "https://login.microsoft.com/device"
)

func (p AuthProvider) Valid() bool {
	return p == AuthGitHub || p == AuthMicrosoft
}

func (p AuthProvider) ClientID() string {
	switch p {
	case AuthGitHub:
		return GitHubClientID
	case AuthMicrosoft:
		return MicrosoftClientID
	default:
		return ""
	}
}

func (p AuthProvider) label() string {
	switch p {
	case AuthMicrosoft:
		return "微软账号"
	default:
		return "GitHub"
	}
}

func (p AuthProvider) oauthConfig() oauth2.Config {
	switch p {
	case AuthMicrosoft:
		return microsoft
	default:
		return github
	}
}

func (p AuthProvider) authHeader(token string) string {
	switch p {
	case AuthMicrosoft:
		return "aad " + token
	default:
		return "github client_id=" + GitHubClientID + " " + token
	}
}

func (p AuthProvider) validVerificationURI(uri string) bool {
	switch p {
	case AuthGitHub:
		return uri == GitHubDeviceURL
	case AuthMicrosoft:
		return uri == MicrosoftDeviceURL || uri == "https://microsoft.com/devicelogin" || uri == "https://www.microsoft.com/link"
	default:
		return false
	}
}

var (
	github = oauth2.Config{
		ClientID: GitHubClientID,
		Scopes:   []string{"read:user", "read:org"},
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: "https://github.com/login/device/code",
			TokenURL:      "https://github.com/login/oauth/access_token",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
	microsoft = oauth2.Config{
		ClientID: MicrosoftClientID,
		Scopes:   []string{devTunnelsAppID + "/.default", "offline_access", "profile", "openid"},
		Endpoint: oauth2.Endpoint{
			DeviceAuthURL: "https://login.microsoftonline.com/common/oauth2/v2.0/devicecode",
			TokenURL:      "https://login.microsoftonline.com/common/oauth2/v2.0/token",
			AuthStyle:     oauth2.AuthStyleInParams,
		},
	}
)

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
	Provider        AuthProvider
	UserCode, Error string
	ExpiresAt       int64
}

// SavedToken holds persisted OAuth session fields.
type SavedToken struct {
	Provider     AuthProvider
	AccessToken  string
	RefreshToken string
	Expiry       time.Time
}

// TokenStore persists an authorized OAuth session across app restarts.
type TokenStore interface {
	Save(token SavedToken) error
	Clear() error
}

// Account manages the GitHub or Microsoft device-flow session. Never return
// device codes or tokens to the browser; only the short user code, provider
// and connection state are exposed via Status.
type Account struct {
	mu         sync.Mutex
	refreshMu  sync.Mutex
	provider   AuthProvider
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

func (a *Account) Restore(saved SavedToken) {
	if !saved.Provider.Valid() || saved.AccessToken == "" {
		return
	}
	token := &oauth2.Token{
		AccessToken:  saved.AccessToken,
		RefreshToken: saved.RefreshToken,
		Expiry:       saved.Expiry,
	}
	if !token.Valid() && token.RefreshToken == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != nil || a.cancel != nil {
		return
	}
	a.provider = saved.Provider
	a.token = token
	a.status = LoginStatus{Connected: true, Provider: saved.Provider}
}

func (a *Account) Status() LoginStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.status.Connected && (a.token == nil || (!a.token.Valid() && a.token.RefreshToken == "")) {
		a.provider = ""
		a.token = nil
		a.status = LoginStatus{Error: "登录已过期"}
		if a.store != nil {
			_ = a.store.Clear()
		}
	}
	return a.status
}

func (a *Account) access() (AuthProvider, string) {
	if a == nil {
		return "", ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.token.Valid() {
		return "", ""
	}
	return a.provider, a.token.AccessToken
}

// credentials returns a usable access token, refreshing silently with the
// stored refresh token when needed (e.g. Microsoft's ~1h access tokens).
func (a *Account) credentials(ctx context.Context, forceRefresh bool) (AuthProvider, string, bool, error) {
	if a == nil {
		return "", "", false, errors.New("请先登录微软或 GitHub 账号")
	}
	a.mu.Lock()
	provider := a.provider
	tok := a.token
	gen := a.generation
	a.mu.Unlock()
	if tok == nil || !provider.Valid() {
		return "", "", false, errors.New("请先登录微软或 GitHub 账号")
	}
	nearExpiry := !tok.Expiry.IsZero() && time.Until(tok.Expiry) < 2*time.Minute
	if !forceRefresh && tok.Valid() && !nearExpiry {
		return provider, tok.AccessToken, false, nil
	}
	if tok.RefreshToken == "" {
		if !forceRefresh && tok.Valid() {
			return provider, tok.AccessToken, false, nil
		}
		a.invalidate(tok.AccessToken)
		return "", "", false, errUnauthorized
	}
	refreshed, err := a.refresh(ctx, provider, tok.AccessToken, forceRefresh, gen, provider.oauthConfig(), apiClient)
	if err != nil {
		return "", "", false, err
	}
	return provider, refreshed, true, nil
}

func (a *Account) refresh(ctx context.Context, provider AuthProvider, priorAccess string, force bool, gen uint64, config oauth2.Config, client *http.Client) (string, error) {
	a.refreshMu.Lock()
	defer a.refreshMu.Unlock()

	a.mu.Lock()
	if gen != a.generation || a.token == nil || a.provider != provider {
		a.mu.Unlock()
		return "", errUnauthorized
	}
	if a.token.Valid() && (a.token.AccessToken != priorAccess || (!force && (a.token.Expiry.IsZero() || time.Until(a.token.Expiry) >= 2*time.Minute))) {
		token := a.token.AccessToken
		a.mu.Unlock()
		return token, nil
	}
	currentRefresh := a.token.RefreshToken
	currentAccess := a.token.AccessToken
	a.mu.Unlock()
	if currentRefresh == "" {
		a.invalidate(currentAccess)
		return "", errUnauthorized
	}

	form := url.Values{
		"client_id":     {config.ClientID},
		"grant_type":    {"refresh_token"},
		"refresh_token": {currentRefresh},
	}
	if len(config.Scopes) > 0 {
		form.Set("scope", strings.Join(config.Scopes, " "))
	}
	reply, status, err := deviceRequest(ctx, client, config.Endpoint.TokenURL, form)
	if err != nil || status != http.StatusOK || reply.Error != "" || reply.AccessToken == "" {
		if reply.Error == "invalid_grant" || reply.Error == "expired_token" || status == http.StatusBadRequest || status == http.StatusUnauthorized {
			a.invalidate(currentAccess)
			return "", errUnauthorized
		}
		return "", fmt.Errorf("刷新%s授权失败，请检查网络或重新登录", provider.label())
	}
	nextRefresh := reply.RefreshToken
	if nextRefresh == "" {
		nextRefresh = currentRefresh
	}
	next := &oauth2.Token{
		AccessToken:  reply.AccessToken,
		RefreshToken: nextRefresh,
	}
	if reply.ExpiresIn > 0 {
		next.Expiry = time.Now().Add(time.Duration(reply.ExpiresIn) * time.Second)
	}
	if !next.Valid() {
		a.invalidate(currentAccess)
		return "", errUnauthorized
	}

	a.mu.Lock()
	defer a.mu.Unlock()
	if gen != a.generation {
		return "", errUnauthorized
	}
	a.token = next
	a.status = LoginStatus{Connected: true, Provider: provider}
	if a.store != nil {
		_ = a.store.Save(SavedToken{
			Provider:     provider,
			AccessToken:  next.AccessToken,
			RefreshToken: next.RefreshToken,
			Expiry:       next.Expiry,
		})
	}
	return next.AccessToken, nil
}

func (a *Account) invalidate(accessToken string) {
	if a == nil || accessToken == "" {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.token != nil && a.token.AccessToken == accessToken {
		a.provider = ""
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
	a.provider = ""
	a.token = nil
	a.status = LoginStatus{}
	if a.store != nil {
		_ = a.store.Clear()
	}
}

func (a *Account) Login(parent context.Context, provider AuthProvider) error {
	if !provider.Valid() {
		return errors.New("请选择微软或 GitHub 账号登录")
	}
	return a.login(parent, provider, provider.oauthConfig(), apiClient)
}

func (a *Account) login(parent context.Context, provider AuthProvider, config oauth2.Config, client *http.Client) error {
	ctx, cancel := context.WithTimeout(parent, 15*time.Minute)
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	a.generation++
	generation := a.generation
	a.cancel = cancel
	a.provider = ""
	a.status = LoginStatus{}
	a.token = nil
	a.mu.Unlock()
	form := url.Values{"client_id": {config.ClientID}}
	if len(config.Scopes) > 0 {
		form.Set("scope", strings.Join(config.Scopes, " "))
	}
	code, status, err := deviceRequest(ctx, client, config.Endpoint.DeviceAuthURL, form)
	if err != nil || status != http.StatusOK || code.Error != "" || code.DeviceCode == "" || code.UserCode == "" ||
		!provider.validVerificationURI(code.VerificationURI) || code.Interval < 0 || code.Interval > 900 || code.ExpiresIn < 1 || code.ExpiresIn > 900 {
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		if generation != a.generation {
			return context.Canceled
		}
		a.cancel = nil
		return deviceError(provider, "获取验证码", status, code.Error)
	}
	expires := time.Now().Add(time.Duration(code.ExpiresIn) * time.Second)
	a.mu.Lock()
	if generation != a.generation {
		a.mu.Unlock()
		cancel()
		return context.Canceled
	}
	a.status = LoginStatus{Provider: provider, UserCode: code.UserCode, ExpiresAt: expires.UnixMilli()}
	a.mu.Unlock()
	go func() {
		defer cancel()
		poll, stop := context.WithDeadline(ctx, expires)
		defer stop()
		token, err := pollDevice(poll, provider, config, client, code, func(message string) {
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
		a.provider = provider
		a.token = token
		a.status = LoginStatus{Connected: true, Provider: provider}
		if a.store != nil {
			_ = a.store.Save(SavedToken{
				Provider:     provider,
				AccessToken:  token.AccessToken,
				RefreshToken: token.RefreshToken,
				Expiry:       token.Expiry,
			})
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
	RefreshToken    string `json:"refresh_token"`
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
func pollDevice(ctx context.Context, provider AuthProvider, config oauth2.Config, client *http.Client, code deviceReply, report func(string)) (*oauth2.Token, error) {
	form := url.Values{
		"client_id":   {config.ClientID},
		"device_code": {code.DeviceCode},
		"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
	}
	interval := code.Interval
	if interval == 0 {
		interval = 5
	}
	delay := interval
	name := provider.label()
	for {
		select {
		case <-ctx.Done():
			return nil, deviceError(provider, "", 0, "expired_token")
		case <-time.After(time.Duration(delay)*time.Second + 150*time.Millisecond):
		}
		reply, status, err := deviceRequest(ctx, client, config.Endpoint.TokenURL, form)
		if ctx.Err() != nil {
			return nil, deviceError(provider, "", 0, "expired_token")
		}
		// A phone can change networks while its browser is in the foreground.
		// Keep the device grant until expiry and back off without creating
		// another code. Never infer success from the browser redirect.
		switch {
		case status == 429 || reply.Error == "slow_down":
			interval = min(900, max(interval+5, reply.Interval))
			delay = interval
			report(name + " 要求降低查询频率，正在等待授权结果")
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
			report(fmt.Sprintf("查询 %s 授权结果时%s，%d 秒后自动重试。请保留当前验证码。", name, reason, delay))
			continue
		}
		if err != nil || status != 200 || reply.Error != "" || reply.AccessToken == "" {
			return nil, deviceError(provider, "确认授权", status, reply.Error)
		}
		token := &oauth2.Token{
			AccessToken:  reply.AccessToken,
			RefreshToken: reply.RefreshToken,
		}
		if reply.ExpiresIn > 0 {
			token.Expiry = time.Now().Add(time.Duration(reply.ExpiresIn) * time.Second)
		}
		if !token.Valid() {
			return nil, deviceError(provider, "", 0, "expired_token")
		}
		return token, nil
	}
}

func deviceError(provider AuthProvider, stage string, status int, code string) error {
	name := provider.label()
	switch code {
	case "expired_token", "token_expired":
		return fmt.Errorf("%s 验证码已过期，请重新登录", name)
	case "access_denied", "authorization_declined":
		return fmt.Errorf("%s 授权已被拒绝或取消", name)
	case "incorrect_device_code", "bad_verification_code":
		return fmt.Errorf("%s 未接受本次设备码，请先在浏览器登录 %s，再获取新码", name, name)
	case "incorrect_client_credentials", "device_flow_disabled":
		return fmt.Errorf("%s 暂不接受 Dev Tunnels 的设备授权", name)
	}
	switch status {
	case 0:
		return fmt.Errorf("%s %s时连接中断，请检查网络或代理", name, stage)
	case 200:
		return fmt.Errorf("%s %s时未返回有效结果，请重新登录", name, stage)
	case 404:
		return fmt.Errorf("%s %s接口返回 HTTP 404，请先在浏览器登录 %s，再获取新码", name, stage, name)
	case 429:
		return fmt.Errorf("%s 请求过于频繁（HTTP 429），请稍后再试", name)
	}
	return fmt.Errorf("%s %s失败（HTTP %d）", name, stage, status)
}
