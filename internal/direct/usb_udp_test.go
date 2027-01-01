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
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/pkg/stun"
	"losute/pkg/tunnel"
)

// Only the initial directory crosses USB. No data socket or ICE candidate
// is forwarded. Leave the user's dashboard and existing room untouched.
func TestUSBNativeUDP4(t *testing.T) {
	phone := runtime.GOOS == "android"
	adb, bin := os.Getenv("LOSUTE_USB_ADB"), os.Getenv("LOSUTE_USB_TEST")
	if !phone && (adb == "" || bin == "" || os.Getenv("LOSUTE_USB_UDP4") != "1") {
		t.Skip("opt in to UDP4 phone test")
	}
	opts := Options{Name: "desktop", Networks: []ice.NetworkType{ice.NetworkTypeUDP4}, STUN: stun.DefaultUDPServers, STUNInterfaces: true}
	timeout := 60 * time.Second
	if phone {
		timeout -= 4 * time.Second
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
		watchUDP4(t, s, true)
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
	cmd := exec.CommandContext(ctx, adb, "-d", "shell", "-T", bin, "-test.run", "^TestUSBNativeUDP4$", "-test.timeout", "59s", "-test.v")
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
		if err != nil || !strings.Contains(buf.String(), "--- PASS: TestUSBNativeUDP4") {
			t.Errorf("phone failed %v", err)
		}
	}()
	watchUDP4(t, s, false)
}

func watchUDP4(t *testing.T, s *Session, phone bool) {
	start := time.Now()
	tick := time.NewTicker(100 * time.Millisecond)
	defer tick.Stop()
	var last string
	var sent, received int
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
			t.Fatal("test timed out")
		case now := <-tick.C:
			v := s.Status()
			if len(v.Peers) != 1 || len(v.Peers[0].ICE) != 1 {
				continue
			}
			p := v.Peers[0]
			a := p.ICE[0]
			key := fmt.Sprintf("gen=%d %s candidates=%d/%d mapped=%s %s/%s", a.Generation, a.State, a.Local, a.Remote, v.Network.UDP4.Pattern, a.LocalType, a.RemoteType)
			if a.State == "punching" {
				key += describeUDP4(s)
			}
			if key != last {
				t.Logf("udp-test %.2fs %s", now.Sub(start).Seconds(), key)
				last = key
			}
			if p.Plan.Primary != "udp4" {
				continue
			}
			if since.IsZero() {
				since = now
			}
			if sent < 40 && now.Sub(lastSent) >= 250*time.Millisecond {
				if s.SendMessage("", fmt.Sprintf("udp4/%t/%d", phone, sent)) == nil {
					sent++
					lastSent = now
				}
			}
			received = 0
			for _, m := range v.Messages {
				if strings.HasPrefix(m.Text, "udp4/"+strconv.FormatBool(!phone)+"/") {
					received++
				}
			}
			if received == 40 && sent == 40 && now.Sub(since) > hold {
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
