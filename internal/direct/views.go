package direct

import (
	"losute/internal/loopback"
	"losute/pkg/route"
)

// HopView describes the link arriving at ID. A relayed path includes the
// destination, so its length is also the number of links traversed.
type HopView struct {
	ID, Network string
	RTT         float64
}

type PeerView struct {
	HasAvatar                           bool
	AvatarVersion                       uint64
	IP, MAC                             string
	OnDemand                            bool
	ICE                                 []ICEView
	ViaID                               string
	Hops, Backup                        []HopView
	ViaRTT, BackupRTT                   float64
	RelayedSent, RelayedReceived        int
	ID, Name                            string
	Dropped                             int
	Paths                               []route.Sample
	Plan                                route.Plan
	Sent, Received, Recovered, Switches int
}
type Message struct {
	ID                         uint64
	From, FromIP, Text, Target string
	Time                       int64
	Mine                       bool
}
type Status struct {
	Shares                            []loopback.Share `json:",omitempty"`
	LocalIPs                          []string         `json:",omitempty"`
	Network                           NetworkView
	LAN                               LANView
	UplinkGuard                       bool
	Forwarded, ForwardDrops           int
	ForwardBytes                      int64
	ID, Name, Code, Provider, Warning string
	InviteExpiresAt                   int64 `json:",omitempty"`
	PublicSignal, InviteError         string
	SignalHTTP                        int `json:",omitempty"`
	Access                            Access
	ActiveServices                    int
	Peers                             []PeerView
	Messages                          []Message
}
