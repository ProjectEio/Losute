package discovery

import (
	"context"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"losute/pkg/stun"
)

// A single local STUN transaction, with a synthetic mapping. The source
// channel lets us assert that all samples came from the very same port.
func tcpService(t *testing.T, host string, mapped netip.AddrPort) (string, <-chan netip.AddrPort) {
	t.Helper()
	network := "tcp4"
	if netip.MustParseAddr(host).Is6() {
		network = "tcp6"
	}
	ln, err := net.ListenTCP(network, &net.TCPAddr{IP: net.ParseIP(host)})
	if err != nil {
		t.Skipf("loopback address unavailable: %v", err)
	}
	source := make(chan netip.AddrPort, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(source)
		c, err := ln.AcceptTCP()
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(2 * time.Second))
		var req [stun.HeaderSize]byte
		if _, err = io.ReadFull(c, req[:]); err != nil {
			return
		}
		tx, err := stun.ParseBindingRequest(req[:])
		if err != nil {
			return
		}
		source <- c.RemoteAddr().(*net.TCPAddr).AddrPort()
		if !mapped.IsValid() {
			return
		}
		reply, err := stun.BuildBindingResponse(tx, net.UDPAddrFromAddrPort(mapped))
		if err != nil {
			return
		}
		_, _ = c.Write(reply)
	}()
	t.Cleanup(func() { _ = ln.Close(); <-done })
	return ln.Addr().String(), source
}

func TestMeasureTCPReusesSourceAndExcludesAliases(t *testing.T) {
	ep := netip.MustParseAddrPort
	a, sa := tcpService(t, "127.0.0.1", ep("198.51.100.2:42000"))
	alias, salias := tcpService(t, "127.0.0.1", ep("198.51.100.2:53000"))
	b, sb := tcpService(t, "127.0.0.2", ep("198.51.100.2:42002"))
	c, sc := tcpService(t, "127.0.0.3", ep("198.51.100.2:42004"))
	p := New(nil, []string{a, alias, b, c})
	result := p.MeasureTCP(t.Context(), false, 1, netip.AddrPort.IsValid)
	if result.Binding == nil {
		t.Fatalf("no binding: %+v", result.View)
	}
	defer result.Binding.Close()
	if result.View.Samples != 3 || result.View.Pattern != "sequential" || result.View.Delta != 2 || result.Latest != ep("198.51.100.2:42004") {
		t.Fatal(result.View, result.Latest)
	}
	for _, ch := range []<-chan netip.AddrPort{sa, salias, sb, sc} {
		select {
		case src := <-ch:
			if src != result.Binding.Local() {
				t.Fatal("source changed", src, result.Binding.Local())
			}
		case <-time.After(time.Second):
			t.Fatal("missing observation")
		}
	}
}

func TestMeasureTCPMissingObservation(t *testing.T) {
	ep := netip.MustParseAddrPort
	first, _ := tcpService(t, "127.0.0.1", ep("198.51.100.2:42000"))
	failed, _ := tcpService(t, "127.0.0.2", netip.AddrPort{})
	last, _ := tcpService(t, "127.0.0.3", ep("198.51.100.2:42002"))
	p := New(nil, []string{first, failed, last})
	result := p.MeasureTCP(t.Context(), false, 1, netip.AddrPort.IsValid)
	if result.Binding == nil {
		t.Fatal(result.View)
	}
	defer result.Binding.Close()
	if result.View.Pattern != "incomplete" || result.View.Delta != 0 || result.View.Replies != 2 || result.Latest != ep("198.51.100.2:42002") {
		t.Fatal(result.View, result.Latest)
	}
}

func TestMeasureTCPIPv6AndCancel(t *testing.T) {
	mapped := netip.MustParseAddrPort("[2001:db8::1]:40001")
	server, source := tcpService(t, "::1", mapped)
	p := New(nil, []string{server})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got := p.MeasureTCP(ctx, true, 1, netip.AddrPort.IsValid); got.Binding != nil || got.View.Replies != 0 {
		t.Fatal("canceled measurement created a binding")
	}
	got := p.MeasureTCP(t.Context(), true, 1, netip.AddrPort.IsValid)
	if got.Binding == nil {
		t.Fatal(got.View)
	}
	defer got.Binding.Close()
	if got.View.Pattern != "single" || got.Latest != mapped || got.Binding.Local() != <-source {
		t.Fatal(got.View, got.Latest)
	}
}
