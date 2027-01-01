package direct

import (
	"fmt"
	"net"
	"sync"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"github.com/pion/transport/v5/vnet"
	"losute/pkg/netsim"
	"losute/pkg/stun"
)

// Run unmodified ICE agents against Losute's multi-IP NAT. World models
// a single binding socket per router. Allocate a disjoint address block
// per socket and rebind all sockets belonging to a member together.
type changingNet struct {
	transport.Net
	world    *netsim.World
	id       int
	nat      netsim.NATType
	mu       sync.Mutex
	bindings []string
}

func (n *changingNet) Interfaces() ([]*transport.Interface, error) {
	nic := transport.NewInterface(net.Interface{Index: 1, Name: "nat", Flags: net.FlagUp, MTU: 1500})
	nic.AddAddress(&net.IPNet{IP: net.IPv4(10, byte(n.id), 0, 2), Mask: net.CIDRMask(24, 32)})
	return []*transport.Interface{nic}, nil
}

func (n *changingNet) ListenUDP(network string, addr *net.UDPAddr) (transport.UDPConn, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	index := len(n.bindings)
	ip := fmt.Sprintf("100.64.%d.%d", n.id, 4*index+1)
	n.bindings = append(n.bindings, ip)
	c := n.world.AddNode(netsim.NATConfig{
		Type: n.nat, PublicIP: ip, LocalIP: fmt.Sprintf("10.%d.0.2", n.id),
		LocalPort: 40000 + index, PortBase: 30000 + index,
	})
	return worldUDP{c}, nil
}

func (n *changingNet) rebind() {
	n.mu.Lock()
	defer n.mu.Unlock()
	for _, ip := range n.bindings {
		n.world.ForceNATRebind(ip)
	}
}

type worldUDP struct{ *netsim.VirtualConn }

func (worldUDP) RemoteAddr() net.Addr      { return nil }
func (worldUDP) SetReadBuffer(int) error   { return transport.ErrNotSupported }
func (worldUDP) SetWriteBuffer(int) error  { return transport.ErrNotSupported }
func (worldUDP) Read([]byte) (int, error)  { return 0, transport.ErrNotSupported }
func (worldUDP) Write([]byte) (int, error) { return 0, transport.ErrNotSupported }
func (worldUDP) ReadMsgUDP([]byte, []byte) (int, int, int, *net.UDPAddr, error) {
	return 0, 0, 0, nil, transport.ErrNotSupported
}
func (worldUDP) WriteMsgUDP([]byte, []byte, *net.UDPAddr) (int, int, error) {
	return 0, 0, transport.ErrNotSupported
}
func (c worldUDP) WriteToUDP(b []byte, a *net.UDPAddr) (int, error) { return c.WriteTo(b, a) }
func (c worldUDP) ReadFromUDP(b []byte) (int, *net.UDPAddr, error) {
	n, addr, err := c.ReadFrom(b)
	udp, _ := addr.(*net.UDPAddr)
	return n, udp, err
}

func TestDynamicRainbowICE(t *testing.T) {
	w := netsim.NewWorld(netsim.LinkProfile{BaseDelay: 3 * time.Millisecond})
	t.Cleanup(w.Close)
	var urls []string
	for _, ip := range []string{"192.0.2.1", "192.0.2.2"} {
		sock := w.AddNode(netsim.NATConfig{Type: netsim.NATOpen, LocalIP: ip, PublicIP: ip, LocalPort: 3478})
		go stun.ServeSTUN(sock, nil)
		urls = append(urls, "stun:"+ip+":3478")
	}
	var code string
	add := func(id int, typ netsim.NATType) testNode {
		v, err := vnet.NewNet(&vnet.NetConfig{})
		if err != nil {
			t.Fatal(err)
		}
		return startWithOptions(t, code, Options{Name: fmt.Sprint(id), iceNet: &changingNet{Net: v, world: w, id: id, nat: typ},
			Networks: []ice.NetworkType{ice.NetworkTypeUDP4}, STUN: urls, STUNInterfaces: true})
	}
	a := add(1, netsim.NATRainbow)
	code = a.Status().Code
	b := add(2, netsim.NATFullCone)
	c := add(3, netsim.NATSymmetricRandom)
	ready := func() bool {
		return a.remote(b).Plan.Primary == "udp4" && b.remote(a).Plan.Primary == "udp4" &&
			a.remote(c).ViaID == b.id && c.remote(a).ViaID == b.id
	}
	waitFor(t, ready)
	if a.Status().Network.UDP4.Mode != "rainbow" || b.Status().Network.UDP4.Mode != "consistent" || c.Status().Network.UDP4.Mode != "variable-port" {
		t.Fatalf("wrong mappings: %+v %+v %+v", a.Status().Network.UDP4, b.Status().Network.UDP4, c.Status().Network.UDP4)
	}
	if a.remote(c).Plan.Primary != "" || c.remote(a).Plan.Primary != "" {
		t.Fatal("two destination-dependent filters unexpectedly admitted direct traffic")
	}
	checkDatagram(t, a, b, []byte("direct"))
	checkDatagram(t, a, c, []byte("relayed"))
	address := c.remote(a).IP
	steady := b.remote(c).ICE[0].Generation
	for i := 1; i <= 2; i++ {
		gen := a.remote(b).ICE[0].Generation
		moves := b.remote(a).ICE[0].Migrations
		start := time.Now()
		a.opts.iceNet.(*changingNet).rebind()
		waitFor(t, func() bool {
			return a.Status().Network.UDP4.Changes >= i && ready() && (a.remote(b).ICE[0].Generation > gen || b.remote(a).ICE[0].Migrations > moves)
		})
		t.Logf("rebind %d to direct and relayed routes: %v, mapping=%+v", i, time.Since(start), a.Status().Network.UDP4)
		if c.remote(a).IP != address || b.remote(c).ICE[0].Generation != steady {
			t.Fatal("ICE restart disturbed another transport or virtual address")
		}
		checkDatagram(t, b, a, []byte("fresh"))
		checkDatagram(t, c, a, []byte("relay recovered"))
	}
}
