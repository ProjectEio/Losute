package direct

import (
	"context"
	"testing"

	"github.com/pion/ice/v4"
	"losute/internal/direct/signaling"
	"losute/pkg/tunnel"
)

// Local integration tests use loopback signaling, including when the ICE
// sockets are attached to a virtual WAN or to USB-connected devices.
func Join(ctx context.Context, opts Options, code string) (*Session, error) {
	i, err := ParseInvitation(code, true)
	if err != nil {
		return nil, err
	}
	return i.Join(ctx, opts)
}

func TestFailedPublicationKeepsListener(t *testing.T) {
	// No signed server directory was supplied.
	s, err := Host(t.Context(), Options{Name: "host", Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	before := s.Status().Code
	if err := s.Switch(tunnel.ProviderServer); err == nil {
		t.Fatal("published without a trusted server")
	}
	if s.Status().Code != before || signaling.Check(t.Context(), s.invite.base, tunnel.ProviderLocal).State != "ready" {
		t.Fatal("failed replacement closed the existing listener")
	}
}

func TestPeerInviteOpenCloseReopen(t *testing.T) {
	opts := func(name string) Options {
		return Options{
			Name: name, LoopbackOnly: true,
			Networks: []ice.NetworkType{ice.NetworkTypeUDP4},
		}
	}
	creator, err := Host(t.Context(), opts("creator"), tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer creator.Close()

	member, err := Join(t.Context(), opts("member"), creator.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer member.Close()

	waitFor(t, func() bool {
		return len(creator.Status().Peers) == 1 && len(member.Status().Peers) == 1 &&
			member.Status().Peers[0].Plan.Primary != ""
	})

	// Non-creator opens its own invitation channel and invites a third peer.
	if err := member.Switch(tunnel.ProviderLocal); err != nil {
		t.Fatal(err)
	}
	memberCode := member.Status().Code
	if memberCode == "" {
		t.Fatal("expected member invitation code")
	}

	// Closing the listener also cancels a pending public readiness check.
	probe, cancel := context.WithCancel(creator.inviteCtx)
	defer cancel()
	creator.mu.Lock()
	creator.publicSignal = "checking"
	previous := creator.invite
	creator.mu.Unlock()
	creator.CloseInvite()
	if probe.Err() == nil || creator.Status().PublicSignal != "" {
		t.Fatal("public invitation probe survived closing the invitation")
	}
	if creator.invite.base != previous.base {
		t.Fatal("lost the LAN interface hint for reopening")
	}
	if creator.Status().Code != "" {
		t.Fatal("expected creator code to clear after CloseInvite")
	}

	third, err := Join(t.Context(), opts("third"), memberCode)
	if err != nil {
		t.Fatal(err)
	}
	defer third.Close()

	waitFor(t, func() bool {
		for _, s := range []*Session{creator, member, third} {
			peers := s.Status().Peers
			if len(peers) != 2 {
				return false
			}
			for _, p := range peers {
				if p.Plan.Primary == "" {
					return false
				}
			}
		}
		return true
	})

	// Member closes its invitation channel; all 3 remain connected and can message.
	member.CloseInvite()
	if member.Status().Code != "" {
		t.Fatal("expected member code to clear after CloseInvite")
	}
	// Closing twice is idempotent.
	member.CloseInvite()

	if err := creator.SendMessage("", "still-alive"); err != nil {
		t.Fatal(err)
	}
	for _, s := range []*Session{member, third} {
		waitFor(t, func() bool {
			s.mu.Lock()
			defer s.mu.Unlock()
			return len(s.messages) >= 1
		})
	}

	// Creator can reopen its invitation channel later with the same room key.
	if err := creator.Switch(tunnel.ProviderLocal); err != nil {
		t.Fatal(err)
	}
	if creator.Status().Code == "" || creator.invite.secret != previous.secret {
		t.Fatal("expected reopened creator code")
	}
}

func TestBootstrapCodeStaysPrivate(t *testing.T) {
	opts := Options{Name: "first", LoopbackOnly: true, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	first, err := Host(t.Context(), opts, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	code := first.Status().Code
	// Incompatible transports hold the joining member in bootstrap.
	opts.Name, opts.Networks = "guest", []ice.NetworkType{ice.NetworkTypeTCP4}
	guest, err := Join(t.Context(), opts, code)
	if err != nil {
		t.Fatal(err)
	}
	defer guest.Close()
	if guest.Status().Code != "" {
		t.Fatal("a joining guest exposed someone else's invitation")
	}
	guest.CloseInvite()
	if guest.invite.base+"#"+guest.invite.secret != code {
		t.Fatal("closing an unopened invitation broke bootstrap")
	}
	if err := guest.Switch(tunnel.ProviderLocal); err == nil {
		t.Fatal("published an isolated directory before first contact")
	}
}

func TestPublicInvitationBoundaries(t *testing.T) {

	i, err := newInvitation(false)
	if err != nil {
		t.Fatal(err)
	}
	i.provider = tunnel.ProviderServer
	i.server.ID = "hq1"
	token := i.code()
	if j, err := ParseInvitation(token, false); err != nil || j.secret != i.secret {
		t.Fatal(err)
	}
	for _, code := range []string{"plain text", "http://127.0.0.1:80#" + i.secret, token + "!", token[:len(token)-1], "L2.https://example.org.00000000." + i.secret, "L2.hq1.123." + i.secret} {
		if _, err := ParseInvitation(code, false); err == nil {
			t.Fatal("accepted invalid token")
		}
	}
	for _, base := range []string{"http://127.0.0.1:0", "http://127.0.0.1:65536", "http://localhost:1234", "http://127.0.0.1:1234/"} {
		if _, err := ParseInvitation(base+"#"+i.secret, true); err == nil {
			t.Fatal("invalid local address")
		}
	}
}
