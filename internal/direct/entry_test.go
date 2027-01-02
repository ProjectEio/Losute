package direct

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"
	"github.com/pion/ice/v4"
	"losute/internal/direct/directory"
	"losute/pkg/tunnel"
)

type testEntry struct {
	invitation    Invitation
	calls, active atomic.Int32
	last          atomic.Pointer[net.Conn]
}

func newTestEntry(t *testing.T) *testEntry {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKIXPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	broker, err := channel.NewBroker(key, 30*time.Second, 16)
	if err != nil {
		t.Fatal(err)
	}
	entry := new(testEntry)
	handler := broker.Handler()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		entry.calls.Add(1)
		entry.active.Add(1)
		defer entry.active.Add(-1)
		handler.ServeHTTP(w, r)
	}))
	server.Config.ConnState = func(c net.Conn, state http.ConnState) {
		if state == http.StateHijacked {
			entry.last.Store(&c)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	inv, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	inv.provider = tunnel.ProviderServer
	inv.server = channel.Server{ID: "test", PublicKey: string(pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der})), Endpoints: []string{"ws" + strings.TrimPrefix(server.URL, "http")}}
	entry.invitation = inv
	return entry
}

func (e *testEntry) join(t *testing.T, name string) *Session {
	t.Helper()
	s, err := e.invitation.Join(t.Context(), Options{Name: name, LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

func entryReady(s *Session, count int) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.book == nil || s.publicSignal != "ready" || len(s.peers) != count {
		return false
	}
	for _, p := range s.peers {
		if !p.eligible() {
			return false
		}
	}
	return true
}

func TestEntryFailoverAndRecovery(t *testing.T) {
	e := newTestEntry(t)
	first := e.join(t, "first")
	waitFor(t, func() bool { return first.Status().ServingInvite })
	second := e.join(t, "second")
	waitFor(t, func() bool { return entryReady(first, 1) && entryReady(second, 1) && e.active.Load() == 1 })
	calls := e.calls.Load()
	time.Sleep(1200 * time.Millisecond)
	if e.calls.Load() != calls || second.Status().Code != first.Status().Code {
		t.Fatal("stable members polled broker or lost the token")
	}
	first.Close()
	waitFor(t, func() bool { return second.Status().ServingInvite && e.active.Load() == 1 })
	third := e.join(t, "third")
	waitFor(t, func() bool { return entryReady(second, 1) && entryReady(third, 1) })
	second.CloseInvite()
	waitFor(t, func() bool { return third.Status().ServingInvite && second.Status().Code == "" && e.active.Load() == 1 })
	if err := second.SendMessage(third.id, "still connected"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(third.Status().Messages) > 0 })
	second.Close()
	third.Close()
	waitFor(t, func() bool { return e.active.Load() == 0 })
	back := e.join(t, "back")
	waitFor(t, func() bool { return back.Status().ServingInvite })
	if back.Status().Code != e.invitation.code() {
		t.Fatal("token changed after last member left")
	}
}

func TestEntryRotation(t *testing.T) {
	if os.Getenv("LOSUTE_LOCAL_BROKER") == "" {
		t.Skip("use a Go workspace including the updated LosuteServer")
	}
	e := newTestEntry(t)
	a := e.join(t, "first")
	waitFor(t, func() bool { return a.Status().ServingInvite })
	b := e.join(t, "second")
	waitFor(t, func() bool { return entryReady(a, 1) && entryReady(b, 1) })
	if id, _ := a.nominate(a.inviteCtx, a.id); id != b.id {
		t.Fatal("wrong successor")
	}
	waitFor(t, func() bool { return b.Status().ServingInvite && !a.Status().ServingInvite && e.active.Load() == 1 })
	c := e.join(t, "third")
	waitFor(t, func() bool { return entryReady(c, 2) && entryReady(b, 2) && entryReady(a, 2) && e.active.Load() == 1 })
	if a.Status().Code != c.Status().Code {
		t.Fatal("lost shared invitation")
	}
}

func TestEntryReunitesDisconnectedReplicas(t *testing.T) {
	e := newTestEntry(t)
	first := e.join(t, "existing")
	waitFor(t, func() bool { return first.Status().ServingInvite })
	// Construct a live member of the same room that has lost all contacts.
	other, err := newSession(t.Context(), Options{Name: "partition", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}})
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	other.invite = e.invitation
	other.book = directory.New(other.id, other.wake)
	if err = other.start(); err != nil {
		t.Fatal(err)
	}
	other.runSession()
	waitFor(t, func() bool { return entryReady(first, 1) && entryReady(other, 1) && e.active.Load() == 1 })
	if !first.Status().ServingInvite || other.Status().ServingInvite {
		t.Fatal("duplicate listener or unexpected handoff")
	}
}

func TestEntryLostDuringBootstrap(t *testing.T) {
	e := newTestEntry(t)
	first := e.join(t, "first")
	waitFor(t, func() bool { return first.Status().ServingInvite })
	second, err := e.invitation.Join(t.Context(), Options{Name: "second", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeTCP4}})
	if err != nil {
		t.Fatal(err)
	}
	defer second.Close()
	if second.Status().ServingInvite {
		t.Fatal("guest registered before confirmed vacancy")
	}
	first.Close()
	waitFor(t, func() bool { return second.Status().ServingInvite && e.active.Load() == 1 })
}

func TestEntryUnexpectedSocketClose(t *testing.T) {
	e := newTestEntry(t)
	a := e.join(t, "listener")
	waitFor(t, func() bool { return a.Status().ServingInvite })
	socket := e.last.Load()
	if socket == nil {
		t.Fatal("listener socket missing")
	}
	b := e.join(t, "standby")
	waitFor(t, func() bool { return entryReady(a, 1) && entryReady(b, 1) && e.active.Load() == 1 })
	before := e.calls.Load()
	start := time.Now()
	if err := (*socket).Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		return e.calls.Load() > before && e.active.Load() == 1 && entryReady(a, 1) && entryReady(b, 1) && a.Status().ServingInvite != b.Status().ServingInvite
	})
	t.Logf("recovered one listener after %v with %d registration attempts", time.Since(start), e.calls.Load()-before)
	if err := a.SendMessage(b.id, "after socket loss"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return len(b.Status().Messages) == 1 })
}
