package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"losute/internal/app/settings"
	"losute/internal/direct"
	"losute/pkg/tunnel"
)

func TestTrayResumeWithoutBrowser(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "settings.json")
	prefs := settings.Preferences{LoopbackOnly: true, Port: 8787, Nickname: "desktop"}
	a := &app{ctx: t.Context(), configFile: cfg, prefs: prefs}
	if err := a.enter(roomRequest{Action: "host", Provider: tunnel.ProviderLocal, Name: "desktop"}); err != nil {
		t.Fatal(err)
	}
	a.closeRoom()
	b := &app{ctx: t.Context(), configFile: cfg, prefs: prefs, recent: loadRecent(cfg, true)}
	if b.recent == nil || !b.recent.Active {
		t.Fatal("shutdown forgot the active session")
	}
	b.resumeOnStart()
	for deadline := time.Now().Add(3 * time.Second); b.currentRoom() == nil; {
		if time.Now().After(deadline) {
			t.Fatal("recovery waited for the dashboard")
		}
		time.Sleep(5 * time.Millisecond)
	}
	if err := b.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"leave"}`))); err != nil {
		t.Fatal(err)
	}
	c := &app{ctx: t.Context(), configFile: cfg, prefs: prefs, recent: loadRecent(cfg, true)}
	c.resumeOnStart()
	if c.recent == nil || c.recent.Active || c.resume != nil {
		t.Fatal("explicit leave triggered automatic re-entry")
	}
}

func TestRecoveryAccessAndCancellation(t *testing.T) {
	a := &app{ctx: t.Context(), recent: &savedSession{RecentSession: RecentSession{Active: true, Access: direct.System}}}
	a.resumeOnStart()
	if a.resume != nil || a.recoveryError == "" {
		t.Fatal("automatically switched to reverse proxy")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	a.resume = &recovery{cancel: cancel}
	a.interruptRecovery("leave")
	if ctx.Err() == nil || a.resume != nil {
		t.Fatal("recovery not cancelled")
	}
}

func TestStartupChangesAreTransactional(t *testing.T) {
	a := &app{configFile: filepath.Join(t.TempDir(), "settings.json"), prefs: settings.Defaults()}
	next := a.prefs
	next.AutoStart = true
	var calls []bool
	set := func(on bool) error { calls = append(calls, on); return nil }
	if err := a.persistPreferences(next, set); err != nil {
		t.Fatal(err)
	}
	got, warn := settings.Load(a.configFile)
	if !got.AutoStart || warn != "" || !slices.Equal(calls, []bool{true}) {
		t.Fatal("startup setting not persisted")
	}
	a.prefs = got
	next.AutoStart = false
	if err := a.persistPreferences(next, func(bool) error { return errors.New("denied") }); err == nil {
		t.Fatal("ignored scheduler error")
	}
	if got, _ := settings.Load(a.configFile); !got.AutoStart {
		t.Fatal("failed command overwrote setting")
	}
	a.configFile = t.TempDir()
	if err := a.persistPreferences(next, set); err == nil || !slices.Equal(calls, []bool{true, false, true}) {
		t.Fatal("missing rollback")
	}
	a.mobile = &Mobile{}
	if err := a.persistPreferences(next, set); err == nil || len(calls) != 3 {
		t.Fatal("Android called scheduler")
	}
}

func TestLiveTrayRecovery(t *testing.T) {
	if os.Getenv("LOSUTE_LIVE") == "" {
		t.Skip("opt-in tray restart with a temporary private room")
	}
	dir := t.TempDir()
	file := filepath.Join(dir, "Losute", "settings.json")
	prefs := settings.Preferences{Port: 8787, Nickname: "Desktop", HideAvatar: true}
	if err := storeJSON(file, prefs); err != nil {
		t.Fatal(err)
	}
	start := func() *Dashboard {
		t.Helper()
		d, err := Start(t.Context(), dir, "Desktop", nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { d.a.quit(); _ = d.Wait() })
		return d
	}
	ready := func(d *Dashboard) direct.Status {
		t.Helper()
		for deadline := time.Now().Add(40 * time.Second); time.Now().Before(deadline); {
			if s := d.a.currentRoom(); s != nil && s.Status().ServingInvite {
				return s.Status()
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatal("room not restored")
		return direct.Status{}
	}
	first := start()
	if err := first.a.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"host","Provider":"server","Name":"Desktop"}`))); err != nil {
		t.Fatal(err)
	}
	before := ready(first)
	first.a.quit()
	if err := first.Wait(); err != nil {
		t.Fatal(err)
	}
	second := start()
	after := ready(second)
	if after.Code != before.Code || after.LAN.MAC != before.LAN.MAC || after.LAN.IP != before.LAN.IP || before.ID == after.ID {
		t.Fatal("restart changed the room, address or failed to renew the ephemeral peer ID")
	}
	second.Disconnect()
	if loadRecent(file, false).Active {
		t.Fatal("disconnect did not clear active state")
	}
}
