package vnet

import (
	"bytes"
	"context"
	"errors"
	"net"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
	"golang.zx2c4.com/wintun"
)

func TestPackagedDLL(t *testing.T) {
	if os.Getenv("LOSUTE_VERIFY_DLL") != "1" {
		t.Skip("build the test executable next to the release DLL")
	}
	file, err := verifyDLL()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if v := wintun.Version(); v != "0.14.1" {
		t.Fatalf("unexpected version %s", v)
	}
}

func TestWintunLocalRing(t *testing.T) {
	if os.Getenv("LOSUTE_TEST_WINTUN") != "1" || !windows.GetCurrentProcessToken().IsElevated() {
		t.Skip("requires explicit administrator integration run")
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	d, err := Open(ctx, a, 1500)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	socket, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IP(a.IP[:]), Port: 0})
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	port := uint16(socket.LocalAddr().(*net.UDPAddr).Port)
	peer := &net.UDPAddr{IP: net.IP(b.IP[:]), Port: int(port)}
	payload := []byte("Losute")
	if _, err = socket.WriteToUDP(payload, peer); err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 1500)
	timer := time.AfterFunc(3*time.Second, cancel)
	defer timer.Stop()
	for {
		n, err := d.Read(raw)
		if err != nil {
			t.Fatal(err)
		}
		slot, s := a.Parse(raw[:n])
		if slot == 3 && s[0] == udp && bytes.Equal(s[1+udpHeader:], payload) {
			break
		}
	}
	if err = d.Write(a.Build(raw, 3, false, datagram(port, payload))); err != nil {
		t.Fatal(err)
	}
	socket.SetReadDeadline(time.Now().Add(3 * time.Second))
	n, from, err := socket.ReadFromUDP(raw)
	if err != nil || !from.IP.Equal(peer.IP) || !bytes.Equal(raw[:n], payload) {
		t.Fatal("reply", err)
	}
}

func TestReadWaitWakeAndCancel(t *testing.T) {
	ready, err := windows.CreateEvent(nil, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(ready)
	for i := range 64 {
		ctx, cancel := context.WithCancel(t.Context())
		w, err := newReadWait(ctx, ready)
		if err != nil {
			cancel()
			t.Fatal(err)
		}
		if err = windows.SetEvent(ready); err != nil {
			cancel()
			w.close()
			t.Fatal(err)
		}
		if err = w.wait(); err != nil {
			cancel()
			w.close()
			t.Fatal(err)
		}
		switch i % 3 {
		case 0:
			w.close()
			cancel()
		case 1:
			cancel()
			w.close()
		default:
			result := make(chan error, 1)
			go func() { result <- w.wait() }()
			cancel()
			select {
			case err := <-result:
				w.close()
				if !errors.Is(err, context.Canceled) {
					t.Fatal(err)
				}
			case <-time.After(time.Second):
				t.Fatal("blocked after cancel")
			}
		}
	}
}
