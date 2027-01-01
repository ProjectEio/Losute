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
	var stolen atomic.Bool
	var deletes atomic.Int32
	router := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		action := strings.TrimSuffix(strings.TrimPrefix(r.Header.Get("SOAPAction"), `"`+wanIP+"#"), `"`)
		var args string
		switch action {
		case "GetExternalIPAddress":
			args = "<NewExternalIPAddress>203.0.113.12</NewExternalIPAddress>"
		case "AddAnyPortMapping", "AddPortMapping":
			if action == "AddAnyPortMapping" {
				args = "<NewReservedPort>45678</NewReservedPort>"
			} else if !strings.Contains(string(body), "<NewExternalPort>45678</NewExternalPort>") {
				t.Error("renewal did not reuse external port")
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
		fmt.Fprintf(w, `<s:Envelope xmlns:s="http://schemas.xmlsoap.org/soap/envelope/"><s:Body><u:%sResponse xmlns:u="%s">%s</u:%sResponse></s:Body></s:Envelope>`, action, wanIP, args, action)
	}))
	defer router.Close()
	l := Lease{internal: netip.MustParseAddrPort("127.0.0.1:45123"), proto: 6, control: router.URL + "/control", nonce: [12]byte{1, 2, 3, 4, 5, 6}}
	for range 2 {
		if err := l.Renew(t.Context()); err != nil || l.External.String() != "203.0.113.12:45678" || l.Lifetime != 120*time.Second {
			t.Fatalf("bad UPnP lease %v %v", l.External, err)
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
}

func TestGatewayOptions(t *testing.T) {
	for _, value := range []string{"http://localhost/control", "http://127.0.0.1/control", "http://203.0.113.1/control", "https://example.org", "http://user@192.168.0.1:5000/control", "http://192.168.1.1:80"} {
		if _, err := Parse("", value); err == nil {
			t.Fatal(value)
		}
	}
	const u = "http://192.168.1.1:5000/ctl/IPConn"
	if _, err := Parse("192.168.1.1", u); err == nil {
		t.Fatal("ambiguous mode accepted")
	}
	if _, err := Parse("", u); err != nil {
		t.Fatal(err)
	}
	if _, err := Parse("10.0.0.1", ""); err != nil {
		t.Fatal(err)
	}
}
