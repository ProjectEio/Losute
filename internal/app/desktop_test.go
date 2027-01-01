package app

import (
	"context"
	"encoding/json"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func BenchmarkPreferenceToggle(b *testing.B) {
	p := defaults()
	update := []byte(`{"AutoOpen":false}`)
	b.ReportAllocs()
	for b.Loop() {
		next := p
		if err := json.Unmarshal(update, &next); err != nil {
			b.Fatal(err)
		}
		if err := next.validate(); err != nil {
			b.Fatal(err)
		}
		data, err := json.Marshal(next)
		if err != nil {
			b.Fatal(err)
		}
		b.ReportMetric(float64(len(data)), "bytes/settings")
	}
}

func TestTCPSTUNFollowsNetworkPreferences(t *testing.T) {
	p := defaults()
	if o := p.options(); len(o.TCPSTUN) < 2 || o.TCPSTUN[0] == o.STUN[0] {
		t.Fatal("no dedicated default TCP discovery endpoints")
	}
	p.STUN = []string{"stun:example.org:3478"}
	if o := p.options(); len(o.TCPSTUN) != 1 || o.TCPSTUN[0] != p.STUN[0] {
		t.Fatal("custom STUN policy ignored")
	}
	p.STUN = nil
	if len(p.options().TCPSTUN) != 0 {
		t.Fatal("empty STUN list enabled external TCP discovery")
	}
	p = defaults()
	p.LoopbackOnly = true
	if len(p.options().TCPSTUN) != 0 {
		t.Fatal("loopback fixture enabled external TCP discovery")
	}
}

func TestServerListPersistence(t *testing.T) {
	file := filepath.Join(t.TempDir(), "settings.json")
	p := defaults()
	original := p.STUN[0]
	roundTrip := func() (preferences, string) {
		t.Helper()
		if err := storeJSON(file, p); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		got, warning := loadSettings(file)
		if warning != "" {
			t.Fatal(warning)
		}
		return got, string(data)
	}
	got, data := roundTrip()
	if strings.Contains(data, `"STUN":`) || len(got.options().TCPSTUN) == 0 {
		t.Fatal("built-in pool embedded or disabled")
	}
	if err := json.Unmarshal([]byte(`{"STUN":[" stun:example.org ", "stun:EXAMPLE.ORG:3478", ""]}`), &p); err != nil {
		t.Fatal(err)
	}
	if len(p.STUN) != 1 || defaults().STUN[0] != original {
		t.Fatal("STUN normalization changed the default pool")
	}
	if err := json.Unmarshal([]byte(`{"STUN":["stun:other.org", "turn:forbidden.test"]}`), &p); err == nil || p.STUN[0] != "stun:example.org:3478" {
		t.Fatal("invalid list partially committed")
	}
	for _, raw := range []string{`{"STUN":[]}`, `{"STUN":null}`} {
		if err := json.Unmarshal([]byte(raw), &p); err != nil {
			t.Fatal(err)
		}
		got, data = roundTrip()
		if !strings.Contains(data, `"STUN":[]`) || len(got.options().STUN)+len(got.options().TCPSTUN) != 0 {
			t.Fatal("disabled discovery did not survive restart")
		}
	}
}

func TestPreferencesPersistAndRecover(t *testing.T) {
	file := filepath.Join(t.TempDir(), "Losute", "settings.json")
	p, warning := loadSettings(file)
	if warning != "" || p.Port != 8787 || !p.AutoOpen || !p.STUNInterfaces || p.HideAvatar || p.Wintun != (runtime.GOOS == "windows") {
		t.Fatal(p, warning)
	}
	a := app{configFile: file, prefs: p, settingsWarning: "previous failure"}
	save := func(body string) error {
		return a.saveSettings(httptest.NewRequest("POST", "/api/settings", strings.NewReader(body)))
	}
	for range 2 {
		if err := save(`{"Port":8999,"STUN":[" stun:example.org:3478 ","stun:example.org:3478",""],"LoopbackOnly":true,"Code":"secret","Token":"private"}`); err != nil {
			t.Fatal(err)
		}
	}
	if err := save(`{"AutoOpen":false,"Wintun":false}`); err != nil {
		t.Fatal(err)
	}
	if err := save(`{"HideAvatar":true}`); err != nil {
		t.Fatal(err)
	}
	if err := save(`{"Port":13,"STUN":["https://example.org"]}`); err == nil {
		t.Fatal("invalid STUN accepted")
	}
	if err := save(`{"Port":65536}`); err == nil {
		t.Fatal("invalid port accepted")
	}
	d, err := os.ReadFile(file)
	if err != nil || strings.Contains(string(d), "secret") || strings.Contains(string(d), "private") {
		t.Fatal("unsafe settings")
	}
	p, warning = loadSettings(file)
	if warning != "" || a.settingsWarning != "" || p.Port != 8999 || a.prefs.Port != 8999 || p.AutoOpen || p.Wintun || !p.HideAvatar || len(p.STUN) != 1 || p.STUN[0] != "stun:example.org:3478" || p.LoopbackOnly || len(p.options().STUN) != 1 {
		t.Fatal(p, warning)
	}
	if err = os.WriteFile(file, []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	if p, warning = loadSettings(file); warning == "" || p.Port != 8787 {
		t.Fatal("missing recovery")
	}
}
func TestSettingsOnlyPublishAfterSave(t *testing.T) {
	p := defaults()
	p.LoopbackOnly, p.Wintun = true, false
	p.Nickname = "original"
	a := app{ctx: t.Context(), configFile: filepath.Join(t.TempDir(), "blocked"), prefs: p}
	if err := os.Mkdir(a.configFile, 0700); err != nil {
		t.Fatal(err)
	}
	if err := a.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"host","Provider":"local","Name":"original"}`))); err != nil {
		t.Fatal(err)
	}
	defer a.leave()
	save := func() error {
		return a.saveSettings(httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"Nickname":"changed","HideAvatar":true}`)))
	}
	// Renaming a settings file over an existing directory must fail.
	if save() == nil || a.room.Status().Name != "original" || a.prefs.Nickname != "original" || a.profileVersion != 0 {
		t.Fatal("a rejected edit changed the running profile")
	}
	a.configFile = filepath.Join(a.configFile, "settings.json")
	if err := save(); err != nil {
		t.Fatal(err)
	}
	if a.room.Status().Name != "changed" || a.prefs.Nickname != "changed" || a.profileVersion != 1 {
		t.Fatal("saved profile was not published")
	}
}

func TestDashboardFallbackAndExit(t *testing.T) {
	ln, err := listenDashboard(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	next, err := listenDashboard(ln.Addr().(*net.TCPAddr).Port)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if next.Addr().String() == ln.Addr().String() || !next.Addr().(*net.TCPAddr).IP.IsLoopback() {
		t.Fatal(next.Addr())
	}
	ctx, quit := context.WithCancel(t.Context())
	defer quit()
	a := app{ctx: ctx, quit: quit}
	handler := a.handler("session")
	for _, allow := range []bool{false, true} {
		r := httptest.NewRequest("POST", "http://localhost:8787/api/quit", strings.NewReader("{}"))
		r.Header.Set("Content-Type", "application/json")
		if allow {
			r.Header.Set("X-Losute", "session")
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if allow != (w.Code == 204) || allow != (ctx.Err() != nil) {
			t.Fatal(w.Code, ctx.Err())
		}
	}
}
