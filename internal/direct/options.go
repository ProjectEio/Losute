package direct

import (
	"context"
	"errors"
	"slices"

	"github.com/ProjectEio/LosuteServer/channel"
	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"losute/internal/network/inventory"
	"losute/internal/network/portmap"
	"losute/internal/network/stunpool"
	"losute/internal/vnet"
)

// Access selects how a local application reaches the virtual subnet.
// The empty mode is reserved for protocol-only nodes and transport tests.
type Access string

const (
	System  Access = "system"
	Mapping Access = "mapping"
)

type Options struct {
	Avatar      []byte
	Servers     []channel.Server
	Reopen      string
	Access      Access
	OpenDevice  func(context.Context, vnet.Endpoint, int) (vnet.Device, error)
	OnPeerEvent func(joined bool, name, ip string)

	Identity [32]byte // Random per instance, used only for the virtual MAC.
	// Optional ICE network adapter and gateway discovery hook for isolated tests.
	iceNet          transport.Net
	discoverGateway func(context.Context, []portmap.RouteEntry) (portmap.Target, error)
	STUN            []string // STUN URIs only. No TURN.
	TCPSTUN         []string // Independent endpoints that support plain STUN over TCP.
	Name            string
	Networks        []ice.NetworkType
	NetworkSource   inventory.Source
	STUNInterfaces  bool
	LoopbackOnly    bool
}

// ValidateNetwork checks the same inputs as a live session without creating
// sockets, keys, gateway mappings or a virtual interface.
func ValidateNetwork(o Options) error { return new(networkState).configureNetwork(o) }

func (s *networkState) configureNetwork(o Options) error {
	for _, n := range o.Networks {
		bit := transportBit(n)
		if bit == 0 || s.networks&bit != 0 {
			return errors.New("传输类型无效或重复")
		}
		s.networks |= bit
	}
	udp, err := stunpool.Parse(o.STUN)
	if err != nil {
		return err
	}
	tcp := udp
	if !slices.Equal(o.STUN, o.TCPSTUN) {
		tcp, err = stunpool.Parse(o.TCPSTUN)
		if err != nil {
			return err
		}
	}
	if o.LoopbackOnly {
		return nil
	}
	if s.networks&(udp4|udp6) != 0 {
		s.urls = udp
	}
	if o.iceNet == nil && s.networks&(tcp4|tcp6) != 0 {
		s.tcpServers = tcp
	}
	if len(s.tcpServers) > 0 {
		s.tcpSlots = make(chan struct{}, 2)
	}
	if len(s.urls) > 0 && s.networks&udp4 != 0 {
		s.recheck = make(notice, 1)
	}
	if len(s.urls) > 0 && s.networks&udp6 != 0 {
		s.recheck6 = make(notice, 1)
	}
	return nil
}
