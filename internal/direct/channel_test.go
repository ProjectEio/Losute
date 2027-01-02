package direct

import (
	"os"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/update"
	"losute/pkg/tunnel"
)

func TestLiveChannel(t *testing.T) {
	if os.Getenv("LOSUTE_LIVE") == "" {
		t.Skip("opt-in signaling test")
	}
	nodes := update.New(t.TempDir()).Servers()
	o := Options{Name: "host", Servers: nodes, Networks: []ice.NetworkType{ice.NetworkTypeUDP4}}
	a, err := Host(t.Context(), o, tunnel.ProviderServer)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	wait := func(ready func() bool) {
		deadline := time.Now().Add(45 * time.Second)
		for !ready() {
			if time.Now().After(deadline) {
				t.Fatalf("timeout: %s %s", a.Status().InviteError, a.Status().Warning)
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(func() bool { return a.Status().Code != "" })
	token := a.Status().Code
	invite, err := ParseInvitation(token, false, nodes...)
	if err != nil {
		t.Fatal(err)
	}
	o.Name = "guest"
	b, err := invite.Join(t.Context(), o)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	wait(func() bool { return entryReady(a, 1) && entryReady(b, 1) })
	t.Log("Joined with signed directory")
	if next, _ := a.nominate(a.inviteCtx, a.id); next != b.id {
		t.Fatal("no eligible successor")
	}
	wait(func() bool { return b.Status().ServingInvite && !a.Status().ServingInvite })
	t.Log("Rotated to the guest")
	b.Close()
	wait(func() bool { return a.Status().ServingInvite })
	if a.Status().Code != token {
		t.Fatal("lost previous token")
	}
	t.Log("Reopened the same channel")
}
