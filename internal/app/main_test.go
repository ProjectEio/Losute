package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"losute/internal/app/settings"
)

func TestControlBoundaries(t *testing.T) {
	a := app{ctx: t.Context()}
	handler := a.handler("current-session")
	for _, tt := range []struct {
		target, header, body string
		want                 int
	}{
		{"http://127.0.0.1:8787/api/state", "", "", 403},
		{"http://127.0.0.1:8787/api/state", "1", "", 403},
		{"http://127.0.0.1:8787/api/quit", "previous-session", "{}", 403},
		{"http://not-local.test:8787/api/state", "current-session", "", 403},
		{"http://127.0.0.1:8787/api/state", "current-session", "", 200},
		{"http://127.0.0.1:8787/api/lab", "current-session", "{}", 405},
		{"http://127.0.0.1:8787/api/compare", "current-session", "{}", 405},
		{"http://127.0.0.1:8787/api/room", "current-session", `{"Action":"host","Name":"test","Provider":"unknown"}`, 400},
	} {
		method := "GET"
		if tt.body != "" {
			method = "POST"
		}
		r := httptest.NewRequest(method, tt.target, strings.NewReader(tt.body))
		r.Header.Set("X-Losute", tt.header)
		r.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tt.want {
			t.Errorf("%s got %d want %d", tt.target, w.Code, tt.want)
		}
	}
}

func TestSignalHasNoDashboard(t *testing.T) {
	a := app{ctx: t.Context(), prefs: settings.Preferences{LoopbackOnly: true}}
	r := httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"host","Provider":"local","Name":"owner"}`))
	if err := a.roomAction(r); err != nil {
		t.Fatal(err)
	}
	defer a.room.Close()
	req := httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"traffic","Traffic":{"Use":false,"Offer":false,"LimitKbps":128}}`))
	if err := a.roomAction(req); err == nil {
		t.Fatal("member forwarding must not be configurable")
	}
	base, _, _ := strings.Cut(a.room.Status().Code, "#")
	resp, err := http.Get(base + "/api/state")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 404 {
		t.Fatal("admin API on signal server")
	}
}

func TestDashboardState(t *testing.T) {
	a := app{ctx: t.Context(), prefs: settings.Defaults()}
	w := httptest.NewRecorder()
	a.state(w, httptest.NewRequest("GET", "/api/state", nil))
	var state map[string]json.RawMessage
	if err := json.Unmarshal(w.Body.Bytes(), &state); err != nil {
		t.Fatal(err)
	}
	if string(state["AutoOpen"]) != "true" || string(state["Room"]) != "null" || state["Lab"] != nil || state["NATs"] != nil {
		t.Fatal(w.Body.String())
	}
}

func BenchmarkDashboardSnapshot(b *testing.B) {
	a := app{ctx: b.Context(), prefs: settings.Defaults()}
	req := httptest.NewRequest("GET", "http://localhost:8787/api/state", nil)
	w := httptest.NewRecorder()
	b.ReportAllocs()
	for b.Loop() {
		w.Body.Reset()
		a.state(w, req)
	}
	if !json.Valid(w.Body.Bytes()) {
		b.Fatal("invalid dashboard response")
	}
}
