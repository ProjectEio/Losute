package direct

import (
	"bytes"
	"testing"
	"time"

	"github.com/pion/ice/v4"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

// Neither participant needs a designated server port. Each can originate
// connections to arbitrary services on the other's private address.
func TestGenericIPNetwork(t *testing.T) {
	left, l := newEndpoint("left", ice.NetworkTypeUDP4)
	right, r := newEndpoint("right", ice.NetworkTypeUDP4)
	a, err := Host(t.Context(), l, tunnel.ProviderLocal)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := Join(t.Context(), r, a.Status().Code)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	waitFor(t, func() bool {
		for _, node := range []*Session{a, b} {
			v := node.Status()
			if len(v.Peers) != 1 || v.Peers[0].Plan.Primary == "" {
				return false
			}
		}
		return true
	})
	for _, pair := range [][2]*testDevice{{left, right}, {right, left}} {
		src, dst := pair[0], pair[1]
		for _, segment := range []vnet.Segment{
			{1, 8, 0, 0, 0, 1, 2, 3, 4, 5},
			{1, 0, 0, 0, 0, 1, 2, 3, 4, 5},
			{17, 0xaf, 0x85, 0, 53, 0, 10, 0, 0, 3, 4},
			{17, 0x80, 1, 0xe6, 6, 0, 9, 0, 0, 9},
			{6, 0xaa, 0x23, 1, 0xbb, 0, 0, 0, 0, 0, 0, 0, 0, 5 << 4, 2, 0xff, 0xff, 0, 0, 0, 0},
			{6, 0xff, 1, 0, 22, 0, 0, 0, 0, 0, 0, 0, 0, 5 << 4, 2, 0xff, 0xff, 0, 0, 0, 0},
		} {
			packet := dst.endpoint.Build(make([]byte, roomMTU), src.endpoint.IP[3], false, segment)
			if packet == nil {
				t.Fatal("invalid test segment")
			}
			src.tx <- packet
			select {
			case got := <-dst.rx:
				if !bytes.Equal(packet, got) {
					t.Fatal("changed transport segment")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("timeout on protocol", segment[0])
			}
		}
	}
}
