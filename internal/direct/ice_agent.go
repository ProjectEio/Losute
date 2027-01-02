package direct

import (
	"net"
	"net/netip"
	"strings"
	"time"

	"github.com/pion/ice/v4"
	"github.com/pion/stun/v4"
	"losute/internal/network/inventory"
	"losute/internal/traversal"
)

// NATModeView reports an address-free NAT mapping classification.
type NATModeView struct {
	Mode    string `json:",omitempty"`
	Pattern string `json:",omitempty"`
	Delta   int16  `json:",omitempty"`
}

// PunchView reports only evidence and the active phase of this ICE generation.
type PunchView struct {
	Local    NATModeView        `json:",omitzero"`
	Remote   NATModeView        `json:",omitzero"`
	Strategy traversal.Strategy `json:",omitempty"`
	Error    string             `json:",omitempty"`
}

// ICEView deliberately omits candidate addresses and credentials.
type ICEView struct {
	Network, State                        string
	Generation, Local, Remote, Migrations int
	Complete                              bool
	LocalType, RemoteType                 string
	SetupMS                               int64
	SentFrames, ReceivedFrames            uint64
	Gateway                               string
	Punch                                 PunchView `json:",omitzero"`
	PathMTU                               int       `json:",omitempty"`
	ShardBytes                            int       `json:",omitempty"`
}

// A channel owns its nominated ICE pair and local socket.
func (s *Session) newAgent(n ice.NetworkType, l *path, gen int) (*ice.Agent, func(), error) {
	cleanup := func() {}
	kinds := []ice.CandidateType{ice.CandidateTypeHost}
	opts := []ice.AgentOption{
		ice.WithNetworkTypes([]ice.NetworkType{n}),
		ice.WithInterfaceFilter(func(name string) bool { return !strings.HasPrefix(name, "Losute-") }),
		ice.WithMulticastDNSMode(ice.MulticastDNSModeDisabled),
		ice.WithSTUNGatherTimeout(2200 * time.Millisecond),
		// Leave the first check interval for host candidates. Allow extra
		// checks when the remote tunnel delivers its snapshot much later.
		ice.WithSrflxAcceptanceMinWait(200 * time.Millisecond),
		ice.WithPrflxAcceptanceMinWait(300 * time.Millisecond),
		ice.WithMaxBindingRequests(16),
	}
	if s.opts.iceNet != nil {
		opts = append(opts, ice.WithNet(s.opts.iceNet))
	} else if n.IsUDP() {
		probes, err := newProbeNet(n.IsIPv6())
		if err != nil {
			return nil, nil, err
		}
		l.probeNet = probes
		opts = append(opts, ice.WithNet(probes))
	}
	if s.opts.LoopbackOnly {
		opts = append(opts, ice.WithIncludeLoopback(), ice.WithIPFilter(func(ip net.IP) bool { return ip.IsLoopback() }))
	} else {
		// Pion forms pairs before OnCandidate and uses the same interfaces
		// for STUN and active TCP. Filter before it opens any of those sockets.
		opts = append(opts, ice.WithIPFilter(hostIPFilter(l.plan.Snapshot)))
	}
	if pool := l.plan.Family(n.IsIPv6()); n.IsUDP() && pool.UDPCount() > 0 {
		kinds = append(kinds, ice.CandidateTypeServerReflexive)
		// Keep the existing socket when the last UDP route rebinds. Pion
		// validates the request with this ICE generation's credentials before
		// invoking the handler. Only accept a new peer-reflexive endpoint when
		// our data probes have already declared the old pair unreachable.
		opts = append(opts, ice.WithUrls(pool.ICEURLs(gen)), ice.WithKeepaliveInterval(550*time.Millisecond),
			ice.WithBindingRequestHandler(func(_ *stun.Message, local, remote ice.Candidate, _ *ice.CandidatePair) bool {
				if remote.Type() != ice.CandidateTypePeerReflexive || remote.NetworkType() != n || remote.Port() < 1024 || !net.ParseIP(remote.Address()).IsGlobalUnicast() {
					return false
				}
				s.mu.Lock()
				defer s.mu.Unlock()
				if l.local.Generation != gen || l.out == nil || l.sample.Up || l.endpoint == remote.ID() {
					return false
				}
				l.endpoint = remote.ID()
				return true
			}))
	}
	if n.IsTCP() {
		addr := ":0"
		if s.opts.LoopbackOnly {
			addr = "127.0.0.1:0"
			if n.IsIPv6() {
				addr = "[::1]:0"
			}
		}
		listener, err := net.Listen(n.String(), addr)
		if err != nil {
			return nil, nil, err
		}
		mux := ice.NewTCPMuxDefault(ice.TCPMuxParams{Listener: listener, ReadBufferSize: 64 << 10, WriteBufferSize: 1 << 20, FirstStunBindTimeout: 5 * time.Second})
		cleanup = func() { _ = mux.Close() }
		opts = append(opts, ice.WithTCPMux(mux))
	}
	opts = append(opts, ice.WithCandidateTypes(kinds))
	agent, err := ice.NewAgentWithOptions(opts...)
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return agent, func() { _ = agent.Close(); cleanup() }, nil
}

func hostIPFilter(snap inventory.Snapshot) func(net.IP) bool {
	return func(ip net.IP) bool {
		addr, ok := netip.AddrFromSlice(ip)
		return ok && snap.AllowHostIP(addr)
	}
}
