package tunnel

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/crypto/ssh"
	"golang.org/x/oauth2"
)

func TestDeviceLogin(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/code":
			if r.FormValue("client_id") != github.ClientID || r.FormValue("scope") != strings.Join(github.Scopes, " ") {
				t.Error("wrong client or scope")
			}
			fmt.Fprint(w, `{"device_code":"private","user_code":"ABCD-EFGH","interval":1,"expires_in":60,"verification_uri":"https://github.com/login/device"}`)
		case "/token":
			if r.FormValue("device_code") != "private" {
				t.Error("device code missing")
			}
			fmt.Fprint(w, `{"access_token":"secret","token_type":"bearer","expires_in":3600}`)
		default:
			t.Error("unexpected URL")
		}
	}))
	defer server.Close()
	cfg := github
	cfg.Endpoint.DeviceAuthURL = server.URL + "/code"
	cfg.Endpoint.TokenURL = server.URL + "/token"
	var a Account
	if err := a.login(t.Context(), cfg, server.Client()); err != nil {
		t.Fatal(err)
	}
	defer a.Logout()
	if a.Status().UserCode != "ABCD-EFGH" {
		t.Fatal(a.Status())
	}
	for end := time.Now().Add(4 * time.Second); !a.Status().Connected && time.Now().Before(end); {
		time.Sleep(20 * time.Millisecond)
	}
	if a.access() != "secret" || a.Status().UserCode != "" {
		t.Fatal(a.Status())
	}
	b, _ := json.Marshal(a.Status())
	if bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("private")) {
		t.Fatal("secret in status")
	}
	a.Logout()
	if a.access() != "" || a.Status().Connected {
		t.Fatal("logout failed")
	}
	a.token = &oauth2.Token{AccessToken: "stale", Expiry: time.Now().Add(-time.Hour)}
	if a.access() != "" {
		t.Fatal("expired session")
	}
}

type memoryStore struct {
	token  string
	expiry time.Time
	saves  int
	clears int
}

func (s *memoryStore) Save(accessToken string, expiry time.Time) error {
	s.token, s.expiry = accessToken, expiry
	s.saves++
	return nil
}

func (s *memoryStore) Clear() error {
	s.token, s.expiry = "", time.Time{}
	s.clears++
	return nil
}

func TestAccountPersistenceAndInvalidation(t *testing.T) {
	store := &memoryStore{}
	var a Account
	a.SetStore(store)
	a.Restore("saved-token", time.Time{})
	if !a.Status().Connected || a.access() != "saved-token" {
		t.Fatalf("restore failed: %+v", a.Status())
	}
	// Close keeps saved login intact across restarts.
	a.Close()
	if !a.Status().Connected || store.clears != 0 {
		t.Fatalf("Close unexpectedly cleared saved login: status=%+v clears=%d", a.Status(), store.clears)
	}
	// 401/403 invalidation clears both memory and store.
	a.invalidate("saved-token")
	if a.Status().Connected || a.access() != "" || store.clears != 1 {
		t.Fatalf("invalidate failed: status=%+v clears=%d", a.Status(), store.clears)
	}
	// Explicit logout clears saved token.
	a.Restore("next-token", time.Time{})
	a.Logout()
	if a.Status().Connected || a.access() != "" || store.clears != 2 {
		t.Fatalf("logout failed: status=%+v clears=%d", a.Status(), store.clears)
	}
}

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDevProvisioning(t *testing.T) {
	for _, bad := range []bool{false, true} {
		var created, deleted, connected bool
		client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			var payload string
			switch {
			case r.Method == "DELETE":
				if !created || !strings.HasPrefix(r.Host, "euw.") {
					t.Error("bad cleanup")
				}
				deleted = true
			case strings.Contains(r.URL.Path, "/endpoints/"):
				if r.Header.Get("Authorization") != "tunnel host-token" || r.URL.Query().Get("connectionMode") != "TunnelRelay" {
					t.Error("bad endpoint request")
				}
				payload = `{"hostRelayUri":"wss://euw-data.rel.tunnels.api.visualstudio.com/connect"}`
				if bad {
					payload = `{"hostRelayUri":"wss://untrusted.invalid/connect"}`
				}
			default:
				if r.Header.Get("Authorization") != "github client_id="+GitHubClientID+" login-token" || r.Method != "PUT" || r.Header.Get("If-None-Match") != "*" || r.URL.Query().Get("tokenScopes") != "host" {
					t.Error("bad management credentials")
				}
				var req struct {
					TunnelID string
					Ports    []struct {
						PortNumber int
						Protocol   string
					}
				}
				if json.NewDecoder(r.Body).Decode(&req) != nil || len(req.Ports) != 1 || req.Ports[0].PortNumber != 4523 || req.Ports[0].Protocol != "http" {
					t.Error("wrong port")
				}
				created = true
				payload = fmt.Sprintf(`{"tunnelId":%q,"clusterId":"euw","accessTokens":{"host":"host-token"},"ports":[{"portNumber":4523,"portForwardingUris":["https://%s-4523-inspect.euw.devtunnels.ms/","https://%s-4523.euw.devtunnels.ms/"]}]}`, req.TunnelID, req.TunnelID, req.TunnelID)
			}
			return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(payload)), Header: http.Header{}}, nil
		})}
		svc := devService{client, func(_ context.Context, uri, host, token string, port int) (func() error, error) {
			if host == "" || token != "host-token" || port != 4523 {
				t.Error("bad host request")
			}
			connected = true
			return func() error { return nil }, nil
		}}
		public, wait, err := svc.publish(t.Context(), "login-token", 4523)
		if bad {
			if err == nil || connected || !deleted {
				t.Fatal("untrusted relay or cleanup")
			}
			continue
		}
		if err != nil || deleted || !strings.HasSuffix(public, "-4523.euw.devtunnels.ms") || !connected {
			t.Fatal(public, err)
		}
		if wait() != nil || !deleted {
			t.Fatal("missing cleanup")
		}
	}
}

func TestRelayWebsocket(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/probe" || r.Method != "POST" {
			t.Error("unexpected origin request")
		}
		_, _ = io.WriteString(w, strings.Repeat("x", 72000)+"done")
	}))
	defer origin.Close()
	port := origin.Listener.Addr().(*net.TCPAddr).Port
	result := make(chan error, 1)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") != "tunnel test" || req.Header.Get("X-Tunnels-Host-Process-Id") != "host" {
			t.Error("missing handshake headers")
		}
		ws, err := websocket.Accept(w, req, &websocket.AcceptOptions{Subprotocols: []string{relayProtocol}})
		if err != nil {
			result <- err
			return
		}
		defer ws.CloseNow()
		conn := websocket.NetConn(ctx, ws, websocket.MessageBinary)
		mock := &relay{conn: conn, in: bufio.NewReader(conn), port: uint32(port)}
		result <- mockExchange(mock)
	}))
	defer server.Close()
	old := apiClient
	apiClient = server.Client()
	defer func() { apiClient = old }()
	wait, err := connectRelay(ctx, "wss"+strings.TrimPrefix(server.URL, "https"), "host", "test", port)
	if err != nil {
		t.Fatal(err)
	}
	_ = wait()
	if err = <-result; err != nil {
		t.Fatal(err)
	}
}

func mockExchange(s *relay) error {
	if _, err := s.in.ReadString('\n'); err != nil {
		return err
	}
	if _, err := io.WriteString(s.conn, "SSH-2.0-Mock\r\n"); err != nil {
		return err
	}
	init, err := s.receive()
	if err != nil || init[0] != 20 || s.send(init) != nil {
		return fmt.Errorf("bad init")
	}
	forward, err := s.receive()
	if err != nil || !bytes.Contains(forward, []byte("tcpip-forward")) || !bytes.HasSuffix(forward, []byte("test")) {
		return fmt.Errorf("bad forward")
	}
	if err = s.reply(81); err != nil {
		return err
	}
	open := struct {
		Kind                 string `sshtype:"90"`
		Peer, Window, Packet uint32
		Address              string
		Port                 uint32
		Origin               string
		SourcePort           uint32
		Token                string
		Encrypted            bool
	}{"forwarded-tcpip", 42, 8192, 4096, "localhost", s.port + 1, "localhost", 3000, "", false}
	for _, expected := range []byte{92, 91} {
		if err = s.send(ssh.Marshal(open)); err != nil {
			return err
		}
		msg, err := s.receive()
		if err != nil || msg[0] != expected {
			return fmt.Errorf("expected %d, got %v, %w", expected, msg, err)
		}
		open.Port = s.port
	}
	data := struct {
		Local   uint32 `sshtype:"94"`
		Content string
	}{0, "POST /probe HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"}
	if err = s.send(ssh.Marshal(data)); err != nil {
		return err
	}
	var reply bytes.Buffer
	for {
		msg, err := s.receive()
		if err != nil {
			return err
		}
		switch msg[0] {
		case 94:
			if len(msg) < 9 || len(msg) > 4096+9 {
				return fmt.Errorf("frame length %d", len(msg))
			}
			reply.Write(msg[9:])
			if err = s.reply(93, 0, uint32(len(msg)-9)); err != nil {
				return err
			}
		case 97:
			if !bytes.Contains(reply.Bytes(), []byte("done")) || reply.Len() < 72000 {
				return fmt.Errorf("truncated reply")
			}
			return nil
		}
	}
}
