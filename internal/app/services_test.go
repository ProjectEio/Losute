package app

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/direct"
	"losute/internal/loopback"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

// A real HTTP client on a peer reaches both of Losute's own loopback
// services at the original ports. Their application authentication still
// applies. No manual rules and no public endpoints are involved.
func TestAllServicesOnVirtualIP(t *testing.T) {
	o := direct.Options{Name: "host", Access: direct.Mapping, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	host, err := direct.Host(t.Context(), o, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	a := app{ctx: t.Context(), room: host}
	panel := httptest.NewServer(a.handler("local-session"))
	defer panel.Close()
	var nic *loopback.Device
	o.Name, o.Access = "client", direct.System
	o.OpenDevice = func(ctx context.Context, ep vnet.Endpoint, mtu int) (vnet.Device, error) {
		d, err := loopback.Open(ctx, ep, mtu)
		if err == nil {
			nic = d.(*loopback.Device)
		}
		return d, err
	}
	code, err := direct.ParseInvitation(host.Status().Code, true)
	if err != nil {
		t.Fatal(err)
	}
	client, err := code.Join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	for end := time.Now().Add(8 * time.Second); ; {
		v := client.Status()
		w := host.Status()
		if len(v.Peers) == 1 && len(w.Peers) == 1 && v.Peers[0].Plan.Primary != "" && w.Peers[0].Plan.Primary != "" {
			break
		}
		if time.Now().After(end) {
			t.Fatal("ICE timeout")
		}
		time.Sleep(30 * time.Millisecond)
	}
	tr := &http.Transport{DialContext: func(ctx context.Context, _, addr string) (net.Conn, error) {
		remote, err := netip.ParseAddrPort(addr)
		if err != nil {
			return nil, err
		}
		return nic.Dial(ctx, "tcp", remote)
	}}
	defer tr.CloseIdleConnections()
	h := &http.Client{Transport: tr, Timeout: 5 * time.Second}
	invite, err := url.Parse(host.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	admin := strconv.Itoa(panel.Listener.Addr().(*net.TCPAddr).Port)
	ip := host.Status().LAN.IP
	for _, tc := range []struct {
		method, port, path, key string
		want                    int
	}{
		{"HEAD", invite.Port(), "/v3/ice", "", 204},
		{"POST", invite.Port(), "/v3/ice", "", 403},
		{"GET", admin, "/api/state", "", 403},
		{"GET", admin, "/api/state", "local-session", 200},
	} {
		req, err := http.NewRequest(tc.method, "http://"+net.JoinHostPort(ip, tc.port)+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if tc.key != "" {
			req.Header.Set("X-Losute", tc.key)
		}
		res, err := h.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != tc.want {
			t.Errorf("%s %s got %d want %d", tc.method, tc.path, res.StatusCode, tc.want)
		}
	}
}

func TestMobilePortAction(t *testing.T) {
	opts := direct.Options{Name: "phone", Access: direct.Mapping, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	session, err := direct.Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	opts.Name = "target"
	invitation, err := direct.ParseInvitation(session.Status().Code, true)
	if err != nil {
		t.Fatal(err)
	}
	target, err := invitation.Join(t.Context(), opts)
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	end := time.Now().Add(5 * time.Second)
	for len(session.Status().Peers) == 0 {
		if time.Now().After(end) {
			t.Fatal("member missing")
		}
		time.Sleep(20 * time.Millisecond)
	}
	a := app{ctx: t.Context(), room: session}
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4zero})
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	post := func(action string) error {
		body := fmt.Sprintf(`{"Action":%q,"PeerID":%q,"ListenPort":%d,"TargetPort":8080,"Protocol":"tcp"}`, action, target.Status().ID, port)
		return a.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body)))
	}
	if post("open_port") == nil {
		t.Fatal("desktop accepted Android-only listener")
	}
	a.mobile = &Mobile{}
	if err := post("open_port"); err != nil || len(session.Status().Shares) != 1 {
		t.Fatal("open", err)
	}
	if err := post("close_port"); err != nil || len(session.Status().Shares) != 0 {
		t.Fatal("close", err)
	}
}
