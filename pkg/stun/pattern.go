package stun

import "net/netip"

// MappingView reports observations, not a prediction of peer reachability
// or filtering policy. It is safe to expose without address information.
type MappingView struct {
	Mode                    string `json:"-"`
	Pattern                 string
	Samples                 int
	Replies, Exits, Changes int
	Delta                   int `json:",omitempty"`
}

// Analyze returns the address-free diagnostics and the latest endpoint in
// query order. A server IP contributes one independent sample even if several
// of its ports reply. A changed round counts once, regardless of reply count.
func (b Bindings) Analyze(servers []netip.AddrPort, previous Bindings) (MappingView, netip.AddrPort) {
	var v MappingView
	var latest netip.AddrPort
	counted := make(map[netip.AddrPort]bool, len(b))
	seen := make(map[netip.Addr]bool, len(b))
	exits := make(map[netip.Addr]bool, len(b))
	ports := make([]int, 0, len(b))
	missing, variable := false, false
	for _, server := range servers {
		dst := serverEndpoint(server)
		mapped, ok := b[dst]
		if !ok {
			if len(ports) != 0 && !seen[dst.Addr()] {
				missing = true
			}
			continue
		}
		// Observe sends one request per endpoint. An alias later in the
		// list must not displace a newer reply from a different server.
		if counted[dst] {
			continue
		}
		counted[dst] = true
		if old, ok := previous[dst]; ok && old != mapped {
			v.Changes = 1
		}
		exits[mapped.Addr()] = true
		variable = variable || latest.IsValid() && latest != mapped
		latest = mapped
		if !seen[dst.Addr()] {
			seen[dst.Addr()] = true
			ports = append(ports, int(mapped.Port()))
		}
	}
	v.Replies, v.Exits, v.Samples = len(b), len(exits), len(ports)
	switch {
	case v.Exits > 1:
		v.Mode, v.Pattern = "rainbow", "multi-exit"
	case v.Samples == 0:
		v.Mode, v.Pattern = "unknown", "unobserved"
	case v.Samples == 1:
		v.Mode, v.Pattern = "single", "single"
	case !variable:
		v.Mode, v.Pattern = "consistent", "stable"
	case missing || v.Samples != v.Replies:
		v.Mode, v.Pattern = "variable-port", "incomplete"
	default:
		v.Mode = "variable-port"
		v.Pattern, v.Delta = pattern(ports)
	}
	return v, latest
}

// Two replies give one difference difference, never a confirmed rule.
// Conflicting evidence and wraparound never produce a predicted step.
func pattern(ports []int) (string, int) {
	step := ports[1] - ports[0]
	linear := step != 0 && step >= -32 && step <= 32
	alternating := len(ports) >= 4 && ports[0] != ports[1]
	for i := 2; i < len(ports); i++ {
		linear = linear && ports[i]-ports[i-1] == step
		alternating = alternating && ports[i] == ports[i-2]
	}
	switch {
	case linear && len(ports) == 2:
		return "difference", step
	case linear:
		return "sequential", step
	case alternating:
		return "alternating", 0
	default:
		return "irregular", 0
	}
}
