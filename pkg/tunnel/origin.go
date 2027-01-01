package tunnel

import "strings"

// PublicProvider accepts only exact HTTPS origins issued by Microsoft Dev Tunnels.
// Matching the complete suffix also excludes userinfo, ports, paths and queries.
func PublicProvider(origin string) Provider {
	host, secure := strings.CutPrefix(origin, "https://")
	name, suffix, _ := strings.Cut(host, ".")
	if !secure || !dnsLabel(name) {
		return ""
	}
	if suffix == "devtunnels.ms" {
		return ProviderDevTunnel
	}
	if cluster, ok := strings.CutSuffix(suffix, ".devtunnels.ms"); ok && clusterLabel(cluster) {
		return ProviderDevTunnel
	}
	return ""
}

func dnsLabel(s string) bool {
	return len(s) > 0 && len(s) <= 63 && s[0] != '-' && s[len(s)-1] != '-' &&
		strings.Trim(s, "abcdefghijklmnopqrstuvwxyz0123456789-") == ""
}

func clusterLabel(s string) bool {
	return len(s) <= 25 && dnsLabel(s) && s[0] >= 'a'
}
