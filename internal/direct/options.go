package direct

import (
	"context"
	"errors"
	"net/netip"
	"slices"
	"strings"

	"github.com/pion/ice/v4"
	"github.com/pion/transport/v5"
	"losute/internal/discovery"
	"losute/internal/netprobe"
	"losute/internal/portmap"
	"losute/internal/vnet"
	"losute/pkg/tunnel"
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
	DevAccount  *tunnel.Account
	Access      Access
	OpenDevice  func(context.Context, vnet.Endpoint, int) (vnet.Device, error)
	OnPeerEvent func(joined bool, name, ip string)

	Identity [32]byte // Random per instance, used only for the virtual MAC.
	// Optional ICE network adapter for isolated, same-host integration tests.
	iceNet         transport.Net
	STUN           []string // STUN URIs only. No TURN.
	TCPSTUN        []string // Independent endpoints that support plain STUN over TCP.
	Name           string
	Networks       []ice.NetworkType
	NetworkSource  netprobe.Source
	STUNInterfaces bool
	Gateway        string
	UPnPControl    string
	NAT1To1        string
	LoopbackOnly   bool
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
	if o.NAT1To1 != "" {
		local, public, _ := strings.Cut(o.NAT1To1, "=")
		s.staticLocal, _ = netip.ParseAddr(local)
		s.staticPublic, _ = netip.ParseAddr(public)
		if o.LoopbackOnly || !s.staticLocal.Is4() || !s.staticLocal.IsPrivate() || !s.staticPublic.Is4() ||
			!s.staticPublic.IsGlobalUnicast() || s.staticPublic.IsPrivate() {
			return errors.New("一对一映射格式为本机私网 IPv4=外部 IPv4，仅支持保持端口的映射")
		}
	}
	if o.Gateway != "" || o.UPnPControl != "" {
		gw, err := portmap.Parse(o.Gateway, o.UPnPControl)
		if err != nil {
			return err
		}
		if o.LoopbackOnly {
			return errors.New("网关映射不能用于回环模式")
		}
		s.gateway = gw
	}
	udp, err := discovery.Parse(o.STUN)
	if err != nil {
		return err
	}
	tcp := udp
	if !slices.Equal(o.STUN, o.TCPSTUN) {
		tcp, err = discovery.Parse(o.TCPSTUN)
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
