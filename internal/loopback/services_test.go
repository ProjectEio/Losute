package loopback

import (
	"context"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestUDPDeadlineThrottle(t *testing.T) {
	var deadline udpDeadline
	now := time.Unix(1000, 0)
	if !deadline.due(now) {
		t.Fatal("first renewal should be due")
	}
	if deadline.due(now.Add(udpRenewInterval - time.Nanosecond)) {
		t.Fatal("renewed before interval elapsed")
	}
	if !deadline.due(now.Add(udpRenewInterval)) {
		t.Fatal("renewal not due after interval")
	}
	// A backwards wall-clock jump must renew instead of stalling forever.
	if !deadline.due(now) {
		t.Fatal("renewal not due after clock jump")
	}
}

func TestUDPDeadlineConcurrent(t *testing.T) {
	var deadline udpDeadline
	now := time.Unix(2000, 0)
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range 16 {
		wg.Go(func() {
			<-start
			if deadline.due(now) {
				wins.Add(1)
			}
		})
	}
	close(start)
	wg.Wait()
	if got := wins.Load(); got != 1 {
		t.Fatalf("concurrent due wins = %d, want 1", got)
	}
}

func tcpPair(t *testing.T) (client, server net.Conn) {
	t.Helper()
	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := ln.AcceptTCP()
		if err != nil {
			accepted <- nil
			return
		}
		accepted <- conn
	}()
	client, err = net.DialTCP("tcp4", nil, ln.Addr().(*net.TCPAddr))
	if err != nil {
		t.Fatal(err)
	}
	if server = <-accepted; server == nil {
		client.Close()
		t.Fatal("accept failed")
	}
	return client, server
}

func TestPipeHalfClose(t *testing.T) {
	client, proxyA := tcpPair(t)
	defer client.Close()
	defer proxyA.Close()
	proxyB, service := tcpPair(t)
	defer proxyB.Close()
	defer service.Close()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		pipe(ctx, proxyA, proxyB)
	}()

	if _, err := client.Write([]byte("request")); err != nil {
		t.Fatal(err)
	}
	if err := client.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
	if err := service.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(service)
	if err != nil || string(got) != "request" {
		t.Fatalf("service read = %q, %v", got, err)
	}
	if _, err := service.Write([]byte("reply")); err != nil {
		t.Fatal(err)
	}
	service.Close()
	if err := client.SetReadDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	reply, err := io.ReadAll(client)
	if err != nil || string(reply) != "reply" {
		t.Fatalf("client read = %q, %v", reply, err)
	}
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("pipe did not finish after half-close")
	}
}
