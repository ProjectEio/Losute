package tunnel

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGitHubPendingAndTransient404(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.Header.Get("Accept") != "application/json" || r.FormValue("device_code") != "same-code" ||
			r.FormValue("grant_type") != "urn:ietf:params:oauth:grant-type:device_code" {
			t.Error("unexpected polling request")
		}
		switch requests.Add(1) {
		case 1:
			http.Error(w, "untrusted error page", 404)
		case 2:
			fmt.Fprint(w, `{"error":"authorization_pending"}`)
		default:
			fmt.Fprint(w, `{"access_token":"ok"}`)
		}
	}))
	defer server.Close()
	cfg := github
	cfg.Endpoint.TokenURL = server.URL
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	defer cancel()
	var messages []string
	token, err := pollDevice(ctx, AuthGitHub, cfg, server.Client(), deviceReply{DeviceCode: "same-code", Interval: 1}, func(s string) { messages = append(messages, s) })
	if len(messages) != 2 || !strings.Contains(messages[0], "404") || messages[1] != "" {
		t.Fatal("bad retry messages", messages)
	}
	if err != nil || !token.Valid() || requests.Load() != 3 {
		t.Fatal("transient failure ended device flow", err, requests.Load())
	}
}

func TestCancelledLoginCannotRestoreSession(t *testing.T) {
	started := make(chan struct{})
	allowed := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-allowed
		fmt.Fprint(w, `{"device_code":"internal","user_code":"ABCD-EFGH","expires_in":90,"verification_uri":"https://github.com/login/device"}`)
	}))
	defer server.Close()
	cfg := github
	cfg.Endpoint.DeviceAuthURL = server.URL
	var a Account
	done := make(chan error, 1)
	go func() { done <- a.login(t.Context(), AuthGitHub, cfg, server.Client()) }()
	<-started
	a.Logout()
	close(allowed)
	if err := <-done; err == nil || a.Status() != (LoginStatus{}) {
		t.Fatal("cancelled request restored a login")
	}
	if _, tok := a.access(); tok != "" {
		t.Fatal("cancelled request left access token")
	}
}

func TestProviderMessages(t *testing.T) {
	for _, test := range []struct {
		err      error
		fragment string
	}{
		{deviceError(AuthGitHub, "确认授权", 404, "private"), "确认授权接口返回 HTTP 404"},
		{deviceError(AuthGitHub, "", 400, "access_denied"), "拒绝"},
		{deviceError(AuthMicrosoft, "", 400, "authorization_declined"), "微软账号"},
		{deviceError(AuthMicrosoft, "", 400, "expired_token"), "过期"},
		{deviceError(AuthGitHub, "", 400, "incorrect_device_code"), "设备码"},
		{deviceError(AuthMicrosoft, "", 400, "bad_verification_code"), "微软账号"},
	} {
		if !strings.Contains(test.err.Error(), test.fragment) || strings.Contains(test.err.Error(), "private") {
			t.Error("unsafe or misleading message", test.err)
		}
	}
}

// The live diagnostic never prints or authorizes the disposable code.
func TestGitHubPendingLive(t *testing.T) {
	if os.Getenv("LOSUTE_LIVE_GITHUB") != "1" {
		t.Skip("requires internet")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	form := url.Values{"client_id": {github.ClientID}, "scope": {strings.Join(github.Scopes, " ")}}
	code, status, err := deviceRequest(ctx, apiClient, github.Endpoint.DeviceAuthURL, form)
	if status != 200 || err != nil || code.DeviceCode == "" || code.UserCode == "" || code.VerificationURI != GitHubDeviceURL {
		t.Fatalf("code request: HTTP %d, %T", status, err)
	}
	t.Log("code request accepted")
	pending := 0
	token, _ := pollDevice(ctx, AuthGitHub, github, apiClient, code, func(message string) {
		if message == "" {
			pending++
			t.Log("authorization pending")
			if pending == 2 {
				cancel()
			}
		} else {
			t.Log(message)
		}
	})
	if pending != 2 || token != nil {
		t.Errorf("expected pending responses, got %d", pending)
	}
}
