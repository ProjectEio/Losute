package desktop

import (
	"net/url"
	"os"
	"strings"

	"golang.org/x/sys/windows/registry"
)

// Explorer and a UAC launch do not necessarily inherit a terminal's proxy
// environment. Use the user's static HTTPS proxy for this process only.
// Do not configure HTTP (local services), ICE, or execute PAC scripts.
func UseSystemProxy() {
	if _, explicit := os.LookupEnv("HTTPS_PROXY"); explicit {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Internet Settings`, registry.QUERY_VALUE)
	if err != nil {
		return
	}
	defer func() { _ = k.Close() }()
	if enabled, _, err := k.GetIntegerValue("ProxyEnable"); err != nil || enabled == 0 {
		return
	}
	raw, _, _ := k.GetStringValue("ProxyServer")
	if proxy := httpsProxy(raw); proxy != "" {
		bypass, _, _ := k.GetStringValue("ProxyOverride")
		if bypass != "" {
			list := strings.ReplaceAll(bypass, ";", ",")
			if cur := os.Getenv("NO_PROXY"); cur != "" {
				list = cur + "," + list
			}
			_ = os.Setenv("NO_PROXY", list)
		}
		_ = os.Setenv("HTTPS_PROXY", proxy)
	}
}

func httpsProxy(raw string) string {
	for part := range strings.SplitSeq(raw, ";") {
		value := strings.TrimSpace(part)
		if key, endpoint, ok := strings.Cut(value, "="); ok {
			if !strings.EqualFold(key, "https") {
				continue
			}
			value = strings.TrimSpace(endpoint)
		}
		if !strings.Contains(value, "://") {
			value = "http://" + value
		}
		u, err := url.Parse(value)
		if err == nil && u.Hostname() != "" && u.User == nil && u.Path == "" && u.RawQuery == "" &&
			u.Fragment == "" && (u.Scheme == "http" || u.Scheme == "https" || u.Scheme == "socks5") {
			return u.String()
		}
	}
	return ""
}
