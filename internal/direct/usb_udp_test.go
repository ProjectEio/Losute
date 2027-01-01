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
	"losute/pkg/route"
	"losute/pkg/stun"
	"losute/pkg/tunnel"
)

// A late connection still gets the full message and MTU verification period.
const (
	usbUDPSetup    = 56 * time.Second
	usbUDPTransfer = 20 * time.Second
	usbUDPCleanup  = 4 * time.Second
)

// Only the initial directory crosses USB. No data socket or ICE candidate
// is forwarded. Leave the user's dashboard and existing room untouched.
func TestUSBNativeUDP4(t *testing.T) {
	testUSBNativeUDP(t, ice.NetworkTypeUDP4)
}

func TestUSBNativeUDP6(t *testing.T) {
	testUSBNativeUDP(t, ice.NetworkTypeUDP6)
}

func testUSBNativeUDP(t *testing.T, network ice.NetworkType) {
	t.Helper()
	phone := runtime.GOOS == "android"
	adb, bin := os.Getenv("LOSUTE_USB_ADB"), os.Getenv("LOSUTE_USB_TEST")
	if !phone && (adb == "" || bin == "" || os.Getenv("LOSUTE_USB_"+strings.ToUpper(network.String())) != "1") {
		t.Skip("opt in to native phone test")
	}
	opts := Options{Name: "desktop", Networks: []ice.NetworkType{network}, STUN: stun.DefaultUDPServers, STUNInterfaces: true}
	timeout := usbUDPSetup + usbUDPTransfer + usbUDPCleanup
	if !phone {
		timeout += usbUDPCleanup
	}
	ctx, cancel := context.WithTimeout(t.Context(), timeout)
	defer cancel()
	if phone {
		opts.Name = "phone"
		code, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			t.Fatal("missing invitation")
		}
		s, err := Join(ctx, opts, strings.TrimSpace(code))
		if err != nil {
			t.Fatal(err)
		}
		defer s.Close()
		watchUDP(t, s, true, network.String())
		return
	}
	s, err := Host(ctx, opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	port := "tcp:" + strings.TrimPrefix(s.invite.base, "http://127.0.0.1:")
	if exec.CommandContext(ctx, adb, "-d", "reverse", "--no-rebind", port, port).Run() != nil {
		t.Fatal("reverse directory")
	}
	defer func() {
		if exec.Command(adb, "-d", "reverse", "--remove", port).Run() != nil {
			t.Error("remove reverse")
		}
	}()
	cmd := exec.CommandContext(ctx, adb, "-d", "shell", "-T", bin, "-test.run", "^"+t.Name()+"$", "-test.timeout", (timeout - time.Second).String(), "-test.v")
	cmd.Stdin = strings.NewReader(s.Status().Code + "\n")
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		err := cmd.Wait()
		for _, line := range strings.Split(buf.String(), "\n") {
			if _, tail, ok := strings.Cut(line, "udp-test "); ok {
				t.Log("phone", tail)
			}
		}
		if err != nil || !strings.Contains(buf.String(), "--- PASS: "+t.Name()) {
			t.Errorf("phone failed %v", err)
		}
	}()
	watchUDP(t, s, false, network.String())
}

func usbMessage(network string, phone bool, seq int) string {
	sizes := [...]int{48, 1200, 1350, route.MaxPayload - 1}
	prefix := fmt.Sprintf("%s/%t/%d/", network, phone, seq)
	return prefix + strings.Repeat("x", sizes[seq%len(sizes)]-len(prefix))
}

func watchUDP(t *testing.T, s *Session, phone bool, network string) {
	start := time.Now()
	phase := time.NewTimer(usbUDPSetup)
	defer phase.Stop()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var last string
	const total = 40
	pending := make(map[string]struct{}, total)
	for seq := range total {
		pending[usbMessage(network, !phone, seq)] = struct{}{}
	}
	var sent int
	var since, lastSent time.Time
	hold := 14 * time.Second
	if phone {
		// The desktop keeps the host alive while waiting for the Android
		// subprocess. Let it take its last sample before the phone leaves.
		hold += time.Second
	}
	for {
		select {
		case <-s.ctx.Done():
			t.Fatal("udp-test session stopped", s.ctx.Err())
		case <-phase.C:
			if since.IsZero() {
				t.Fatal("udp-test setup timed out")
			}
			t.Fatalf("udp-test transfer timed out sent=%d received=%d", sent, total-len(pending))
		case now := <-tick.C:
			v := s.Status()
			if len(v.Peers) != 1 || len(v.Peers[0].ICE) != 1 {
				continue
			}
			p := v.Peers[0]
			a := p.ICE[0]
			key := fmt.Sprintf("gen=%d %s candidates=%d/%d %s/%s mtu=%d shard=%d", a.Generation, a.State, a.Local, a.Remote, a.LocalType, a.RemoteType, a.PathMTU, a.ShardBytes)
			if network == "udp4" {
				key += " mapped=" + string(v.Network.UDP4.Pattern)
			}
			if network == "udp4" && a.State == "punching" {
				key += describeUDP4(s)
			}
			if key != last {
				t.Logf("udp-test %.2fs %s", now.Sub(start).Seconds(), key)
				last = key
			}
			if p.Plan.Primary != network {
				continue
			}
			if since.IsZero() {
				since = now
				phase.Reset(usbUDPTransfer)
			}
			if sent < total && now.Sub(lastSent) >= 250*time.Millisecond {
				if s.SendMessage(p.ID, usbMessage(network, phone, sent)) == nil {
					sent++
					lastSent = now
				}
			}
			// Local and remote messages share one rolling history. Track
			// complete payloads across snapshots, including split frames.
			for _, m := range v.Messages {
				if !m.Mine {
					delete(pending, m.Text)
				}
			}
			received := total - len(pending)
			if received == total && sent == total && a.PathMTU > 0 && now.Sub(since) > hold {
				t.Logf("udp-test first=%v messages=%d rtt=%.1fms jitter=%.1fms loss=%.2f drops=%d", since.Sub(start), received, p.Paths[0].RTT, p.Paths[0].Jitter, p.Paths[0].Loss, p.Dropped)
				return
			}
		}
	}
}

func describeUDP4(s *Session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.peers {
		l := p.paths["udp4"]
		exits := make(map[string]bool)
		for _, raw := range l.local.Candidates {
			if c, err := ice.UnmarshalCandidate(raw); err == nil && c.Type() == ice.CandidateTypeServerReflexive {
				exits[c.Address()] = true
			}
		}
		return fmt.Sprintf(" exits=%d matches=%t modes=%d/%d", len(exits), exits[l.local.Punch.Addr.String()], l.local.Punch.Mode, l.remote.Punch.Mode)
	}
	return ""
}
