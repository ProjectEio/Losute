//go:build usbtest

package direct

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"

	"losute/internal/direct/signaling"
	"losute/internal/loopback"
	"losute/pkg/tunnel"
)

// TestUSBNetwork runs the same test binary on the computer and the phone.
// Signal and ICE TCP use temporary USB-only ADB forwards. This does not
// change the app's invitation policy or require a public service or LAN.
func TestUSBNetwork(t *testing.T) {
	opts := Options{Name: "desktop", Access: Mapping, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeTCP4}}
	if runtime.GOOS == "android" {
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			t.Fatal("reading test invitation", err)
		}
		shareUSBServices(t)
		opts.Name = "phone"
		client, err := Join(t.Context(), opts, strings.TrimSpace(code))
		if err != nil {
			t.Fatal(err)
		}
		defer client.Close()
		checkUSBServices(t, client)
		waitFor(t, func() bool {
			for _, m := range client.Status().Messages {
				if m.Text == "desktop complete" {
					return true
				}
			}
			return false
		})
		return
	}
	adb, test := os.Getenv("LOSUTE_USB_ADB"), os.Getenv("LOSUTE_USB_TEST")
	if adb == "" || test == "" {
		t.Skip("set LOSUTE_USB_ADB and LOSUTE_USB_TEST to run the USB smoke test")
	}
	host, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	shareUSBServices(t)
	// Make each ICE listener reachable before letting the client see it.
	var mu sync.Mutex
	ports := make(map[int]bool)
	defer func() {
		for port := range ports {
			if err := exec.Command(adb, "-d", "reverse", "--remove", "tcp:"+strconv.Itoa(port)).Run(); err != nil {
				t.Error("cannot remove test reverse", port, err)
			}
		}
	}()
	reverse := func(port int) error {
		mu.Lock()
		defer mu.Unlock()
		if ports[port] {
			return nil
		}
		addr := "tcp:" + strconv.Itoa(port)
		cmd := exec.CommandContext(t.Context(), adb, "-d", "reverse", "--no-rebind", addr, addr)
		if out, err := cmd.CombinedOutput(); err != nil {
			return fmt.Errorf("USB reverse %d: %w %s", port, err, out)
		}
		ports[port] = true
		return nil
	}
	signal := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res := httptest.NewRecorder()
		signaling.Endpoint{Book: host.book, Token: host.invite.token}.ServeHTTP(res, r)
		var listeners []int
		host.mu.Lock()
		for _, p := range host.peers {
			if l := p.paths["tcp4"]; l != nil {
				for _, raw := range l.local.Candidates {
					if c, err := ice.UnmarshalCandidate(raw); err == nil && c.TCPType() == ice.TCPTypePassive {
						listeners = append(listeners, c.Port())
					}
				}
			}
		}
		host.mu.Unlock()
		for _, port := range listeners {
			if err := reverse(port); err != nil {
				t.Error(err)
				w.WriteHeader(503)
				return
			}
		}
		for k, v := range res.Header() {
			w.Header()[k] = v
		}
		w.WriteHeader(res.Code)
		_, _ = io.Copy(w, res.Body)
	}))
	defer signal.Close()
	if err := reverse(signal.Listener.Addr().(*net.TCPAddr).Port); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 35*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, adb, "-d", "shell", "-T", test, "-test.run", "^TestUSBNetwork$", "-test.timeout", "30s", "-test.v")
	cmd.Stdin = strings.NewReader(signal.URL + "#" + host.invite.secret + "\n")
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if t.Failed() {
			cancel()
		}
		err := cmd.Wait()
		t.Log(strings.ReplaceAll(out.String(), host.invite.secret, "[redacted]"))
		if err != nil || !strings.Contains(out.String(), "--- PASS: TestUSBNetwork") {
			t.Error("phone test failed", err)
		}
	}()
	checkUSBServices(t, host)
	waitFor(t, func() bool { return host.SendMessage("", "desktop complete") == nil })
}

const usbService = 49041

func shareUSBServices(t *testing.T) {
	t.Helper()
	tcp, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(usbService))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { tcp.Close() })
	udp, err := net.ListenPacket("udp4", "127.0.0.1:"+strconv.Itoa(usbService))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close() })
	go func() {
		conn, err := tcp.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		conn.SetDeadline(time.Now().Add(12 * time.Second))
		_, _ = io.Copy(conn, conn)
	}()
	go func() {
		var buf [1500]byte
		for {
			n, addr, err := udp.ReadFrom(buf[:])
			if err != nil {
				return
			}
			if _, err := udp.WriteTo(buf[:n], addr); err != nil {
				return
			}
		}
	}()
}

func checkUSBServices(t *testing.T, s *Session) {
	t.Helper()
	waitFor(t, func() bool {
		v := s.Status()
		return len(v.Peers) == 1 && v.Peers[0].Plan.Primary == "tcp4"
	})
	checkMappedServices(t, s, s.Status().Peers[0], "USB ICE")
}

func checkMappedServices(t *testing.T, s *Session, peer PeerView, transport string) {
	t.Helper()
	dial := func(protocol string) (net.Conn, error) {
		return dialMember(t, s, peer.IP, protocol, usbService)
	}
	if runtime.GOOS == "android" && transport == "USB ICE" {
		// Exercise the actual wildcard listeners and the virtual member link
		// without requiring Wi-Fi or putting any traffic on the cellular LAN.
		rule := loopback.Share{PeerID: peer.ID, ListenPort: freeLANPort(t), TargetPort: usbService, Protocol: "both"}
		if err := s.OpenPort(rule); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = s.ClosePort(peer.ID, rule.ListenPort) }()
		address := "127.0.0.1:" + strconv.Itoa(int(rule.ListenPort))
		transport += " via Android 0.0.0.0"
		dial = func(protocol string) (net.Conn, error) {
			return net.DialTimeout(protocol+"4", address, 4*time.Second)
		}
	}
	for _, protocol := range []string{"tcp", "udp"} {
		c, err := dial(protocol)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(6 * time.Second))
		for i := 1; i <= 5; i++ {
			payload := bytes.Repeat([]byte{byte(i)}, i*271)
			if _, err := c.Write(payload); err != nil {
				t.Fatal(err)
			}
			got := make([]byte, len(payload))
			if _, err := io.ReadFull(c, got); err != nil || !bytes.Equal(got, payload) {
				t.Fatal(protocol, "echo", i, err)
			}
		}
		t.Logf("%s %s %s → %s → %s OK", transport, protocol, s.opts.Name, peer.Name, s.opts.Name)
	}
}
