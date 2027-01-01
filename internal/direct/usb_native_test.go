//go:build usbtest

package direct

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/stun"
	"losute/pkg/tunnel"
)

// Opt-in live test. USB only serves the invitation directory. No ICE
// listeners are forwarded and there are no UDP, IPv4 or relay candidates.
func TestUSBNativeTCP6(t *testing.T) {
	runUSBNativeTCP(t, ice.NetworkTypeTCP6, "LOSUTE_USB_NATIVE6", "TestUSBNativeTCP6", "native6")
}

// Opt-in live test. USB only serves the invitation directory. Data travels
// exclusively over a native cross-network TCP/IPv4 hole-punched path.
func TestUSBNativeTCP4(t *testing.T) {
	runUSBNativeTCP(t, ice.NetworkTypeTCP4, "LOSUTE_USB_NATIVE4", "TestUSBNativeTCP4", "native4")
}

func runUSBNativeTCP(t *testing.T, network ice.NetworkType, envFlag, testName, label string) {
	opts := Options{Name: "desktop", Access: Mapping, Networks: []ice.NetworkType{network}}
	if network == ice.NetworkTypeTCP4 {
		opts.TCPSTUN = stun.DefaultTCPServers
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	if runtime.GOOS == "android" {
		opts.Name = "phone"
		shareUSBServices(t)
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			t.Fatal("missing test invitation")
		}
		client, err := Join(ctx, opts, strings.TrimSpace(code))
		if err != nil {
			t.Fatal("unable to join the temporary test session")
		}
		defer client.Close()
		checkNativeTCP(t, ctx, client, network.String(), label, true)
		return
	}
	adb, bin := os.Getenv("LOSUTE_USB_ADB"), os.Getenv("LOSUTE_USB_TEST")
	if adb == "" || bin == "" || os.Getenv(envFlag) != "1" {
		t.Skipf("explicit USB signaling and %s=1 required", envFlag)
	}
	shareUSBServices(t)
	host, err := Host(ctx, opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer host.Close()
	port := "tcp:" + strings.TrimPrefix(host.invite.base, "http://127.0.0.1:")
	if err := exec.CommandContext(ctx, adb, "-d", "reverse", "--no-rebind", port, port).Run(); err != nil {
		t.Fatal("cannot register USB directory", err)
	}
	defer func() {
		if err := exec.Command(adb, "-d", "reverse", "--remove", port).Run(); err != nil {
			t.Error("cannot remove test directory", err)
		}
	}()
	cmd := exec.CommandContext(ctx, adb, "-d", "shell", "-T", bin, "-test.run", "^"+testName+"$", "-test.timeout", "58s", "-test.v")
	cmd.Stdin = strings.NewReader(host.Status().Code + "\n")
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
		for _, line := range strings.Split(out.String(), "\n") {
			if _, status, found := strings.Cut(line, label+" "); found {
				t.Log("phone", strings.TrimSpace(status))
			}
		}
		if err != nil || !strings.Contains(out.String(), "--- PASS: "+testName) {
			t.Errorf("%s phone test failed: %v", label, err)
		}
	}()
	checkNativeTCP(t, ctx, host, network.String(), label, false)
}

func checkNativeTCP(t *testing.T, ctx context.Context, s *Session, wantNet, label string, phone bool) {
	t.Helper()
	start := time.Now()
	tick := time.NewTicker(40 * time.Millisecond)
	defer tick.Stop()
	last := ""
	const exchanges = 32
	var next time.Time
	var sent, received int
	var connectedGeneration int
	payload := func(phone bool, n int) string {
		return fmt.Sprintf("reply=%t %d ", phone, n) + strings.Repeat(wantNet, 190)
	}
	for {
		select {
		case <-ctx.Done():
			t.Fatalf("%s deadline after %d received, last state %s", label, received, last)
		case <-tick.C:
		}
		view := s.Status()
		if len(view.Peers) != 1 || len(view.Peers[0].ICE) != 1 {
			continue
		}
		p := view.Peers[0]
		path := p.ICE[0]
		state := fmt.Sprintf("generation=%d state=%s local=%d remote=%d types=%s/%s", path.Generation, path.State, path.Local, path.Remote, path.LocalType, path.RemoteType)
		if state != last {
			last = state
			t.Logf("%s %v %s sent=%d received=%d", label, time.Since(start).Round(time.Millisecond), last, sent, received)
		}
		if p.Plan.Primary != wantNet || p.ViaID != "" || path.State != "connected" {
			continue
		}
		if connectedGeneration == 0 {
			connectedGeneration = path.Generation
			checkMappedServices(t, s, p, label)
		} else if connectedGeneration != path.Generation {
			t.Fatalf("%s path restarted during exchange", label)
		}
		for _, m := range view.Messages {
			if !m.Mine && m.Text == payload(!phone, received) {
				received++
			}
		}
		if phone && sent < received && sent < exchanges || !phone && sent == received && !time.Now().Before(next) {
			if err := s.SendMessage(p.ID, payload(phone, sent)); err == nil {
				sent++
				next = time.Now().Add(250 * time.Millisecond)
			}
		}
		// Desktop waits for the phone test to report receipt of the final
		// message. The phone may leave before the next desktop status poll.
		if (!phone && received == exchanges && sent == exchanges+1) || (phone && received == exchanges+1 && sent == exchanges) {
			t.Logf("%s verified %d incoming messages, sent %d, primary=%s, direct=%t elapsed=%s", label, received, sent, p.Plan.Primary, p.ViaID == "", time.Since(start).Round(time.Millisecond))
			return
		}
	}
}
