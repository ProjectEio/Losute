package app

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"losute/internal/network/inventory"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

func TestRecentSessionRecoveryAndReconnect(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "Losute", "settings.json")
	newMobile := func() *Mobile {
		return &Mobile{
			NetworkSource: func() (inventory.Inventory, error) { return inventory.Inventory{}, nil },
			Prepare:       func(bool) error { return nil },
			OpenVPN:       func(context.Context, vnet.Endpoint, int) (vnet.Device, error) { return nil, nil },
			Release:       func() {},
		}
	}

	a := &app{ctx: t.Context(), configFile: cfg, prefs: preferences{Port: 8787, LoopbackOnly: true}, windowsName: "Xiaomi 15 Pro", mobile: newMobile()}
	post := func(target *app, body string) error {
		return target.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body)))
	}

	// Entering a room persists an active session snapshot.
	if err := post(a, `{"Action":"host","Name":"Xiaomi 15 Pro","Provider":"local"}`); err != nil {
		t.Fatal(err)
	}
	// In-room reconnect triggers fast re-probe without leaving.
	if err := post(a, `{"Action":"reconnect"}`); err != nil || a.currentRoom() == nil {
		t.Fatalf("in-room reconnect failed: err=%v room=%v", err, a.currentRoom())
	}

	// Simulate an unexpected process kill (room closed without explicit leave):
	// session.json remains Active=true and is loaded on next Start.
	a.currentRoom().Close()
	rec := loadRecent(cfg, true)
	if rec == nil || !rec.Active || rec.Action != "host" || rec.Provider != "local" {
		t.Fatalf("expected active recoverable session, got %+v", rec)
	}

	// New app instance auto-loads Recent and supports one-shot reconnect.
	b := &app{ctx: t.Context(), configFile: cfg, prefs: preferences{Port: 8787, LoopbackOnly: true}, windowsName: "Xiaomi 15 Pro", mobile: newMobile(), recent: rec}
	snap := httptest.NewRecorder()
	b.state(snap, httptest.NewRequest("GET", "/api/state", nil))
	var state struct {
		Profile struct {
			Name, WindowsName string
		}
		Recent *RecentSession
	}
	if err := json.Unmarshal(snap.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if state.Profile.Name != "Xiaomi 15 Pro" || state.Profile.WindowsName != "Xiaomi 15 Pro" {
		t.Fatalf("phone display name not applied: %+v", state.Profile)
	}
	if state.Recent == nil || !state.Recent.Active {
		t.Fatalf("expected active recent session in state, got %+v", state.Recent)
	}

	if err := post(b, `{"Action":"reconnect"}`); err != nil || b.currentRoom() == nil {
		t.Fatalf("session recovery failed: err=%v room=%v", err, b.currentRoom())
	}

	// Explicit leave flips Active=false while retaining quick-reconnect metadata.
	if err := post(b, `{"Action":"leave"}`); err != nil || b.currentRoom() != nil {
		t.Fatalf("leave failed: %v", err)
	}
	recAfterLeave := loadRecent(cfg, true)
	if recAfterLeave == nil || recAfterLeave.Active {
		t.Fatalf("expected inactive recent session after leave, got %+v", recAfterLeave)
	}

	// Forget clears recent session and removes session.json.
	if err := post(b, `{"Action":"forget"}`); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sessionFile(cfg)); !os.IsNotExist(err) {
		t.Fatalf("expected session.json removed, stat err=%v", err)
	}
	if err := post(b, `{"Action":"reconnect"}`); err == nil {
		t.Fatal("expected error reconnecting after forget")
	}
}

func TestPeerJoinLeaveNotifications(t *testing.T) {
	type notice struct{ title, body string }
	var mu sync.Mutex
	var hostEvents, guestEvents []notice
	newApp := func(events *[]notice) *app {
		return &app{
			ctx:   t.Context(),
			prefs: preferences{Port: 8787, LoopbackOnly: true},
			mobile: &Mobile{
				NetworkSource: func() (inventory.Inventory, error) { return inventory.Inventory{}, nil },
				Prepare:       func(bool) error { return nil },
				OpenVPN:       func(context.Context, vnet.Endpoint, int) (vnet.Device, error) { return nil, nil },
				Release:       func() {},
				Notify: func(title, body string) {
					mu.Lock()
					*events = append(*events, notice{title: title, body: body})
					mu.Unlock()
				},
			},
		}
	}
	post := func(target *app, body string) error {
		return target.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body)))
	}

	host := newApp(&hostEvents)
	if err := post(host, `{"Action":"host","Name":"HostPC","Provider":"local"}`); err != nil {
		t.Fatal(err)
	}
	defer host.leave()
	code := host.currentRoom().Status().Code

	guest := newApp(&guestEvents)
	if err := post(guest, `{"Action":"join","Name":"Xiaomi 15 Pro","Code":"`+code+`"}`); err != nil {
		t.Fatal(err)
	}

	waitFor := func(want int) []notice {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			mu.Lock()
			got := append([]notice(nil), hostEvents...)
			mu.Unlock()
			if len(got) >= want {
				return got
			}
			time.Sleep(25 * time.Millisecond)
		}
		mu.Lock()
		defer mu.Unlock()
		t.Fatalf("timed out waiting for %d events, got %+v", want, hostEvents)
		return nil
	}

	joined := waitFor(1)
	if joined[0].title != "成员加入" || !strings.Contains(joined[0].body, "Xiaomi 15 Pro · 10.0.") {
		t.Fatalf("unexpected join notice: %+v", joined[0])
	}

	// Guest should not receive a join burst for pre-existing host on initial room sync.
	mu.Lock()
	initialGuest := len(guestEvents)
	mu.Unlock()
	if initialGuest != 0 {
		t.Fatalf("guest received %d initial join notices", initialGuest)
	}

	guest.leave()
	afterLeave := waitFor(2)
	if afterLeave[1].title != "成员离开" || !strings.Contains(afterLeave[1].body, "Xiaomi 15 Pro · 10.0.") {
		t.Fatalf("unexpected leave notice: %+v", afterLeave[1])
	}
}

func TestJoinRecoveryKeepsCodeOutOfDashboard(t *testing.T) {
	post := func(a *app, body string) {
		t.Helper()
		if err := a.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body))); err != nil {
			t.Fatal(err)
		}
	}
	prefs := preferences{LoopbackOnly: true, Port: 8787}
	host := &app{ctx: t.Context(), prefs: prefs}
	post(host, `{"Action":"host","Provider":"local","Name":"host"}`)
	defer host.leave()
	code := host.room.Status().Code
	cfg := filepath.Join(t.TempDir(), "settings.json")
	guest := &app{ctx: t.Context(), prefs: prefs, configFile: cfg}
	post(guest, `{"Action":"join","Name":"guest","Code":"`+code+`"}`)
	defer guest.leave()
	post(guest, `{"Action":"leave"}`)
	restored := &app{ctx: t.Context(), prefs: prefs, configFile: cfg, recent: loadRecent(cfg, true)}
	if restored.recent == nil || restored.recent.Code != code || restored.recent.Active {
		t.Fatal("saved join did not round trip")
	}
	state := httptest.NewRecorder()
	restored.state(state, httptest.NewRequest("GET", "/api/state", nil))
	if body := state.Body.String(); strings.Contains(body, code) || !strings.Contains(body, `"Action":"join"`) {
		t.Fatal("dashboard must contain summary only")
	}
	post(restored, `{"Action":"reconnect","Name":"guest"}`)
	defer restored.leave()
	if restored.room == nil || restored.room.Status().LAN.Subnet != host.room.Status().LAN.Subnet {
		t.Fatal("reconnect did not use the saved invitation")
	}
}

func TestAuthPersistsAcrossRestartAndClearsOnLogout(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "Losute", "settings.json")
	store := fileAuthStore{file: authFile(cfg)}
	if err := store.Save(tunnel.SavedToken{
		Provider:     tunnel.AuthMicrosoft,
		AccessToken:  "ms_persisted_token",
		RefreshToken: "ms_refresh_token",
		Expiry:       time.Now().Add(-time.Minute),
	}); err != nil {
		t.Fatal(err)
	}

	// Start restores saved login state (including expired Microsoft token with refresh token)
	// without exposing any secret to the UI or settings.json.
	d, err := Start(t.Context(), dir, "Tester", nil)
	if err != nil {
		t.Fatal(err)
	}
	if st := d.a.account.Status(); !st.Connected || st.Provider != tunnel.AuthMicrosoft {
		t.Fatalf("expected restored Microsoft login on Start: %+v", st)
	}
	snap := httptest.NewRecorder()
	d.a.state(snap, httptest.NewRequest("GET", "/api/state", nil))
	if body := snap.Body.String(); strings.Contains(body, "ms_persisted_token") || strings.Contains(body, "ms_refresh_token") || !strings.Contains(body, `"Connected":true`) || !strings.Contains(body, `"Provider":"microsoft"`) {
		t.Fatalf("unexpected state snapshot: %s", body)
	}

	// Shutting down preserves auth.json for the next launch.
	d.a.quit()
	if err := d.Wait(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(authFile(cfg)); err != nil {
		t.Fatalf("auth.json removed on normal shutdown: %v", err)
	}

	// Next Start restores it again; explicit Logout removes auth.json.
	d2, err := Start(t.Context(), dir, "Tester", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		d2.a.quit()
		_ = d2.Wait()
	}()
	if st := d2.a.account.Status(); !st.Connected || st.Provider != tunnel.AuthMicrosoft {
		t.Fatalf("expected login to persist across restart: %+v", st)
	}
	d2.a.account.Logout()
	if d2.a.account.Status().Connected {
		t.Fatal("expected disconnected after logout")
	}
	if _, err := os.Stat(authFile(cfg)); !os.IsNotExist(err) {
		t.Fatalf("expected auth.json deleted on logout, stat err=%v", err)
	}

	// Legacy GitHub auth.json without Provider field migrates cleanly.
	if err := storeJSON(authFile(cfg), map[string]any{
		"ClientID":    tunnel.GitHubClientID,
		"AccessToken": "gho_legacy_token",
	}); err != nil {
		t.Fatal(err)
	}
	d3, err := Start(t.Context(), dir, "Tester", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		d3.a.quit()
		_ = d3.Wait()
	}()
	if st := d3.a.account.Status(); !st.Connected || st.Provider != tunnel.AuthGitHub {
		t.Fatalf("expected legacy GitHub auth migration: %+v", st)
	}
}
