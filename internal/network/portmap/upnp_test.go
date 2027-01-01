package portmap

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUPnPLease(t *testing.T) {
	for _, tc := range []struct {
		name           string
		service        string
		method         string
		wantFirstPort  uint16
		wantSecondPort uint16
	}{
		{name: "IGDv2", service: wanIP2, method: "UPnP IGD2", wantFirstPort: 45678, wantSecondPort: 45678},
		{name: "IGDv1", service: wanIP1, method: "UPnP IGD1", wantFirstPort: 45123, wantSecondPort: 45123},
		{name: "WANPPPConnection", service: wanPPP1, method: "UPnP PPP", wantFirstPort: 45123, wantSecondPort: 45123},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var stolen atomic.Bool
			var deletes atomic.Int32
			router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				action := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("SOAPAction"), `"`+tc.service+"#"), `"`)
				var args string
				switch action {
				case "GetExternalIPAddress":
					args = "<NewExternalIPAddress>203.0.113.12</NewExternalIPAddress>"
				case "AddAnyPortMapping":
					if tc.service != wanIP2 {
						t.Errorf("unexpected AddAnyPortMapping for %s", tc.service)
					}
					args = fmt.Sprintf("<NewReservedPort>%d</NewReservedPort>", tc.wantFirstPort)
					for _, check := range []string{"<NewLeaseDuration>120</NewLeaseDuration>", "<NewInternalPort>45123</NewInternalPort>", "<NewProtocol>TCP</NewProtocol>", "<NewPortMappingDescription>Losute-010203040506</NewPortMappingDescription>"} {
						if !strings.Contains(string(body), check) {
							t.Error("missing", check)
						}
					}
				case "AddPortMapping":
					wantExt := fmt.Sprintf("<NewExternalPort>%d</NewExternalPort>", tc.wantSecondPort)
					if !strings.Contains(string(body), wantExt) {
						t.Errorf("unexpected external port in body: %s", body)
					}
					for _, check := range []string{"<NewLeaseDuration>120</NewLeaseDuration>", "<NewInternalPort>45123</NewInternalPort>", "<NewProtocol>TCP</NewProtocol>", "<NewPortMappingDescription>Losute-010203040506</NewPortMappingDescription>"} {
						if !strings.Contains(string(body), check) {
							t.Error("missing", check)
						}
					}
				case "GetSpecificPortMappingEntry":
					args = "<NewInternalClient>127.0.0.1</NewInternalClient><NewInternalPort>45123</NewInternalPort><NewPortMappingDescription>Losute-010203040506</NewPortMappingDescription>"
					if stolen.Load() {
						args = strings.Replace(args, "Losute", "Other", 1)
					}
				case "DeletePortMapping":
					deletes.Add(1)
				default:
					t.Error("unexpected action", action)
				}
				fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`, action, tc.service, args, action)
			}))
			defer router.Close()

			l := Lease{
				Method:   upnpMethodName(tc.service),
				protocol: ProtocolUPnP,
				internal: netip.MustParseAddrPort("127.0.0.1:45123"),
				proto:    6,
				control:  router.URL + "/control",
				service:  tc.service,
				nonce:    [12]byte{1, 2, 3, 4, 5, 6},
			}
			for range 2 {
				want := fmt.Sprintf("203.0.113.12:%d", tc.wantFirstPort)
				if err := l.Renew(t.Context()); err != nil || l.External.String() != want || l.Lifetime != 120*time.Second || l.Method != tc.method {
					t.Fatalf("bad UPnP lease %v %v %v", l.External, l.Method, err)
				}
			}
			stolen.Store(true)
			if l.Close() == nil || deletes.Load() != 0 {
				t.Fatal("deleted a reassigned port")
			}
			stolen.Store(false)
			if l.Close() != nil || deletes.Load() != 1 {
				t.Fatal("failed to release port")
			}
		})
	}
}

func TestUPnPIGDv2DoesNotSilentlyFallback(t *testing.T) {
	var actions []string
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		action := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("SOAPAction"), `"`+wanIP2+"#"), `"`)
		actions = append(actions, action)
		if action == "GetExternalIPAddress" {
			fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="%s"><NewExternalIPAddress>203.0.113.12</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`, wanIP2)
			return
		}
		http.Error(w, "unsupported", http.StatusInternalServerError)
	}))
	defer router.Close()

	l := Lease{
		Method:   "UPnP IGD2",
		protocol: ProtocolUPnP,
		internal: netip.MustParseAddrPort("127.0.0.1:45123"),
		proto:    17,
		control:  router.URL + "/control",
		service:  wanIP2,
	}
	if err := l.Renew(t.Context()); err == nil {
		t.Fatal("expected error when IGDv2 AddAnyPortMapping fails")
	}
	if len(actions) != 2 || actions[0] != "GetExternalIPAddress" || actions[1] != "AddAnyPortMapping" {
		t.Fatalf("unexpected fallback actions: %v", actions)
	}
}

func TestUPnPRejectsCGNATAndPrivateExternalIP(t *testing.T) {
	for _, extIP := range []string{"100.64.10.2", "192.168.1.2", "10.0.0.5"} {
		router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:GetExternalIPAddressResponse xmlns:u="%s"><NewExternalIPAddress>%s</NewExternalIPAddress></u:GetExternalIPAddressResponse></s:Body></s:Envelope>`, wanIP1, extIP)
		}))
		l := Lease{
			Method:   "UPnP IGD1",
			protocol: ProtocolUPnP,
			internal: netip.MustParseAddrPort("127.0.0.1:45123"),
			proto:    17,
			control:  router.URL + "/control",
			service:  wanIP1,
		}
		if err := l.Renew(t.Context()); err == nil {
			t.Errorf("accepted non-public external IP %s", extIP)
		}
		router.Close()
	}
}
