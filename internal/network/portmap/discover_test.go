package portmap

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestDistinctRoutesPreservesPreferredInterface(t *testing.T) {
	primary := RouteEntry{Local: netip.MustParseAddr("192.168.0.2"), Gateway: netip.MustParseAddr("192.168.0.1"), Default: true}
	secondary := RouteEntry{Local: netip.MustParseAddr("10.0.1.2"), Gateway: netip.MustParseAddr("10.0.1.1")}
	input := []RouteEntry{
		{Local: primary.Gateway, Gateway: primary.Gateway},
		{Local: netip.MustParseAddr("2001:db8::1"), Gateway: primary.Gateway},
		primary,
		{Local: netip.MustParseAddr("192.168.0.3"), Gateway: primary.Gateway},
		{Local: secondary.Local, Gateway: netip.MustParseAddr("203.0.113.1")},
		secondary,
	}
	if got := distinctRoutes(input); !slices.Equal(got, []RouteEntry{primary, secondary}) {
		t.Fatalf("unexpected gateway order or local address %v", got)
	}
}

func TestProbePCPPMP(t *testing.T) {
	local := netip.MustParseAddr("127.0.0.1")
	for _, tc := range []struct {
		name    string
		reply   func(req []byte) []byte
		wantPCP bool
		wantPMP bool
	}{
		{
			name: "pcp-announce",
			reply: func(req []byte) []byte {
				if len(req) == 24 && req[0] == 2 && req[1] == 0 {
					res := make([]byte, 24)
					res[0], res[1] = 2, 0x80
					return res
				}
				return nil
			},
			wantPCP: true,
		},
		{
			name: "pcp-downgrade-to-natpmp-public",
			reply: func(req []byte) []byte {
				if len(req) == 24 && req[0] == 2 {
					return []byte{0, 0x80, 0, 1, 0, 0, 0, 1}
				}
				if len(req) == 2 && req[0] == 0 && req[1] == 0 {
					return []byte{0, 0x80, 0, 0, 0, 0, 0, 1, 198, 51, 100, 9}
				}
				return nil
			},
			wantPMP: true,
		},
		{
			name: "natpmp-rejects-cgnat",
			reply: func(req []byte) []byte {
				if len(req) == 24 && req[0] == 2 {
					return []byte{0, 0x80, 0, 1, 0, 0, 0, 1}
				}
				if len(req) == 2 && req[0] == 0 && req[1] == 0 {
					return []byte{0, 0x80, 0, 0, 0, 0, 0, 1, 100, 64, 0, 9}
				}
				return nil
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			defer srv.Close()
			go func() {
				var buf [512]byte
				for {
					_ = srv.SetReadDeadline(time.Now().Add(2 * time.Second))
					n, src, err := srv.ReadFromUDP(buf[:])
					if err != nil {
						return
					}
					if res := tc.reply(buf[:n]); len(res) > 0 {
						_, _ = srv.WriteToUDP(res, src)
					}
				}
			}()
			hasPCP, hasPMP := probePCPPMP(t.Context(), local, srv.LocalAddr().(*net.UDPAddr).AddrPort())
			if hasPCP != tc.wantPCP || hasPMP != tc.wantPMP {
				t.Fatalf("got pcp=%v pmp=%v, want pcp=%v pmp=%v", hasPCP, hasPMP, tc.wantPCP, tc.wantPMP)
			}
		})
	}
}

func TestParseDeviceDescriptionAndSSRFProtection(t *testing.T) {
	gw := netip.MustParseAddr("192.168.1.1")
	location := "http://192.168.1.1:5000/rootDesc.xml"
	xmlDoc := []byte(`<?xml version="1.0"?>
<root xmlns="urn:schemas-upnp-org:device-1-0">
  <URLBase>http://192.168.1.1:5000</URLBase>
  <device>
    <deviceList>
      <device>
        <deviceList>
          <device>
            <serviceList>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANPPPConnection:1</serviceType>
                <controlURL>/ctl/PPPConn</controlURL>
              </service>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>/ctl/IPConn1</controlURL>
              </service>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:2</serviceType>
                <controlURL>/ctl/IPConn2</controlURL>
              </service>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:2</serviceType>
                <controlURL>http://192.168.1.2:5000/evil</controlURL>
              </service>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>http://203.0.113.9:80/ssrf</controlURL>
              </service>
              <service>
                <serviceType>urn:schemas-upnp-org:service:WANIPConnection:1</serviceType>
                <controlURL>http://evil.example.com/ssrf</controlURL>
              </service>
            </serviceList>
          </device>
        </deviceList>
      </device>
    </deviceList>
  </device>
</root>`)

	svcs, err := parseDeviceDescription(location, gw, xmlDoc, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(svcs) != 3 {
		t.Fatalf("expected 3 validated services, got %+v", svcs)
	}
	want := []UPnPService{
		{ControlURL: "http://192.168.1.1:5000/ctl/IPConn2", ServiceType: wanIP2},
		{ControlURL: "http://192.168.1.1:5000/ctl/IPConn1", ServiceType: wanIP1},
		{ControlURL: "http://192.168.1.1:5000/ctl/PPPConn", ServiceType: wanPPP1},
	}
	for i := range want {
		if svcs[i] != want[i] {
			t.Fatalf("service[%d] = %+v, want %+v", i, svcs[i], want[i])
		}
	}

	// Reject spoofed/non-private/credentialed/redirect-prone SSDP locations.
	for _, bad := range []string{
		"http://localhost/rootDesc.xml",
		"http://127.0.0.1/rootDesc.xml",
		"http://203.0.113.1/rootDesc.xml",
		"http://192.168.1.2:5000/rootDesc.xml",
		"https://192.168.1.1/rootDesc.xml",
		"http://user@192.168.1.1:5000/rootDesc.xml",
		"http://192.168.1.1:5000",
	} {
		if validDeviceURL(bad, gw, false, true) {
			t.Errorf("accepted invalid device URL: %s", bad)
		}
	}
}

func TestSSDPDiscoveryAndAutomaticProtocolFallback(t *testing.T) {
	// 1. Stand up a loopback UPnP HTTP server (device description + IGDv1 SOAP).
	var srvURL string
	upnpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/desc.xml" {
			fmt.Fprintf(w, `<?xml version="1.0"?><root><device><serviceList><service><serviceType>%s</serviceType><controlURL>/ctl/IPConn</controlURL></service></serviceList></device></root>`, wanIP1)
			return
		}
		action := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("SOAPAction"), `"`+wanIP1+"#"), `"`)
		var args string
		switch action {
		case "GetExternalIPAddress":
			args = "<NewExternalIPAddress>198.51.100.25</NewExternalIPAddress>"
		case "AddPortMapping", "DeletePortMapping":
		case "GetSpecificPortMappingEntry":
			args = "<NewInternalClient>127.0.0.1</NewInternalClient><NewInternalPort>46001</NewInternalPort>"
		}
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`, action, wanIP1, args, action)
	}))
	defer upnpSrv.Close()
	srvURL = upnpSrv.URL

	// 2. Stand up a loopback SSDP responder returning the XML descriptor location.
	ssdpSrv, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ssdpSrv.Close()
	go func() {
		var buf [2048]byte
		for {
			_ = ssdpSrv.SetReadDeadline(time.Now().Add(2 * time.Second))
			n, src, err := ssdpSrv.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			if strings.Contains(string(buf[:n]), "M-SEARCH") {
				resp := "HTTP/1.1 200 OK\r\nST: urn:schemas-upnp-org:device:InternetGatewayDevice:1\r\nLOCATION: " + srvURL + "/desc.xml\r\n\r\n"
				_, _ = ssdpSrv.WriteToUDP([]byte(resp), src)
			}
		}
	}()

	loopback := netip.MustParseAddr("127.0.0.1")
	found := ssdpProbe(t.Context(), loopback, []*net.UDPAddr{ssdpSrv.LocalAddr().(*net.UDPAddr)}, true)
	if len(found) != 1 || found[srvURL+"/desc.xml"] != loopback {
		t.Fatalf("unexpected SSDP result: %+v", found)
	}
	svcs, err := fetchUPnPServices(t.Context(), loopback, loopback, srvURL+"/desc.xml", true)
	if err != nil || len(svcs) != 1 || svcs[0].ControlURL != srvURL+"/ctl/IPConn" || svcs[0].ServiceType != wanIP1 {
		t.Fatalf("unexpected UPnP services: %+v err=%v", svcs, err)
	}

	// 3. Stand up a rejecting PCP responder and verify Target.openAt falls back to UPnP IGD1 automatically.
	pcpReject, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer pcpReject.Close()
	go func() {
		var buf [256]byte
		_ = pcpReject.SetReadDeadline(time.Now().Add(2 * time.Second))
		n, src, err := pcpReject.ReadFromUDP(buf[:])
		if err != nil || n < 60 {
			return
		}
		buf[1] = 129
		buf[3] = 2 // NOT_AUTHORIZED
		_, _ = pcpReject.WriteToUDP(buf[:60], src)
	}()

	target := Target{IP: loopback, Local: loopback, HasPCP: true, UPnPServices: svcs}
	lease, err := target.openAt(t.Context(), netip.MustParseAddrPort("127.0.0.1:46001"), false, pcpReject.LocalAddr().(*net.UDPAddr).AddrPort())
	if err != nil {
		t.Fatalf("expected automatic fallback from PCP to UPnP IGD1: %v", err)
	}
	if lease.Method != "UPnP IGD1" || lease.External.String() != "198.51.100.25:46001" {
		t.Fatalf("unexpected lease after fallback: %+v", lease)
	}
}
