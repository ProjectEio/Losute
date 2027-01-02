package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"losute/internal/app/settings"
	"losute/internal/direct"
	"losute/internal/network/inventory"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

func TestMobileNetworkLifecycle(t *testing.T) {
	var requests, releases, observations atomic.Int32
	a := app{ctx: t.Context(), configFile: filepath.Join(t.TempDir(), "settings.json"),
		prefs: settings.Preferences{Port: 8787}, mobile: &Mobile{
			NetworkSource: func() (inventory.Inventory, error) {
				observations.Add(1)
				return inventory.FromAndroid([]byte(`{"RoutesKnown":true,"Links":[{"Name":"test-wlan","Default4":true,"Default6":true,"Addresses":["192.168.54.4","2001:db8::5"],"Gateways":["192.168.54.1","fe80::1%wlan0"],"Server4":"192.168.54.9"}]}`))
			},
			Prepare: func(vpn bool) error {
				requests.Add(1)
				if vpn {
					return errors.New("permission denied")
				}
				return nil
			},
			Release: func() { releases.Add(1) },
			OpenVPN: func(context.Context, vnet.Endpoint, int) (vnet.Device, error) {
				t.Fatal("opened VPN after denial")
				return nil, nil
			},
		}}
	request := func(body string) error {
		return a.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body)))
	}
	if err := a.saveSettings(httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"LoopbackOnly":true,"BlockInbound":true}`))); err != nil || a.prefs.LoopbackOnly {
		t.Fatal("test mode exposed", err)
	}
	for _, body := range []string{
		`{"Action":"host","Name":"test","Provider":"local"}`,
		`{"Action":"host","Name":"test","Provider":"later"}`,
		`{"Action":"host","Name":"test","Provider":"server","SignalIP":"192.168.1.2"}`,
		`{"Action":"host","Name":"test","Provider":"server","Seats":4}`,
		`{"Action":"host","Name":"test","Provider":"server","ForwardPort":25565}`,
		`{"Action":"join","Name":"test","Code":"http://192.168.1.1:80#AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`,
		`{"Action":"join","Name":"test","Code":"http://127.0.0.1:80#AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}`,
	} {
		if err := request(body); err == nil {
			t.Fatal("accepted", body)
		}
	}
	if requests.Load() != 0 {
		t.Fatal("requested permission on invalid input")
	}
	const host = `{"Action":"host","Name":"test","Provider":"server"}`
	a.prefs.Wintun = true
	if err := request(host); err == nil || a.currentRoom() != nil || releases.Load() != 1 || observations.Load() != 0 {
		t.Fatal("permission denial", err)
	}
	a.prefs.Wintun = false
	if err := request(host); err != nil {
		t.Fatal(err)
	}
	defer a.leave()
	s := a.currentRoom()
	v := s.Status()
	if observations.Load() != 1 || v.Network.DHCPGateways != 1 || v.Network.IPv4.DHCPServers != 1 ||
		v.Network.IPv6.Gateways != 1 || !v.Network.IPv6.DefaultRoute {
		t.Fatalf("Android route summary missing: %+v", v.Network)
	}
	dashboard := httptest.NewRecorder()
	a.state(dashboard, httptest.NewRequest("GET", "/api/state", nil))
	body := dashboard.Body.String()
	if !strings.Contains(body, `"DHCPGateways":1`) || strings.Contains(body, "test-wlan") || strings.Contains(body, "192.168.54.") || strings.Contains(body, "fe80::") {
		t.Fatal("dashboard did not isolate the local link inventory")
	}
	if v.Access != direct.Mapping || v.Code != "" || v.LAN.IP == "" || v.LAN.Adapter != "127.0.0.1" {
		t.Fatal("invalid mapping state")
	}
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"Seats", "ForwardPort", "LoopbackOnly", "BroadcastPort", "IPPort", "Traffic"} {
		if strings.Contains(string(raw), field) {
			t.Fatal("obsolete setting in dashboard", field)
		}
	}
	for _, body := range []string{
		`{"Action":"map","Rule":{"Protocol":"tcp","Share":true,"Local":43210,"Port":80}}`,
		`{"Action":"map","Rule":{"Local":45678,"Port":80}}`,
		`{"Action":"traffic","Traffic":{"Use":false,"Offer":false}}`,
	} {
		if err := request(body); err == nil {
			t.Fatal("manual service or traffic settings accepted")
		}
	}
	if s.Status().ActiveServices != 0 {
		t.Fatal("expected automatic forwarding")
	}
	d := Dashboard{a: &a}
	d.Disconnect()
	d.Disconnect()
	if requests.Load() != 2 || releases.Load() != 2 || a.currentRoom() != nil || a.cancelRoom != nil {
		t.Fatal("disconnect was not idempotent")
	}
}

func TestInvitationFailureKeepsNetwork(t *testing.T) {
	s, err := direct.Host(t.Context(), direct.Options{Name: "host", Access: direct.Mapping}, tunnel.ProviderServer)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before := s.Status()
	limit := time.Now().Add(2 * time.Second)
	for s.Status().PublicSignal == "opening" && time.Now().Before(limit) {
		time.Sleep(5 * time.Millisecond)
	}
	after := s.Status()
	if after.Code != "" || after.InviteError == "" || after.PublicSignal != "" || after.LAN.IP != before.LAN.IP || after.LAN.Adapter == "" {
		t.Fatal("lost network after invitation failure")
	}
	if err := s.Switch(tunnel.ProviderLocal); err != nil {
		t.Fatal(err)
	}
	v := s.Status()
	if v.Code == "" || v.LAN.IP != before.LAN.IP || v.InviteError != "" {
		t.Fatal("retry did not reuse the same network")
	}
	s.CloseInvite()
	if s.Status().Code != "" {
		t.Fatal("invitation did not close")
	}
}
