package update

import (
	"bytes"
	"context"
	"crypto/rsa"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/ProjectEio/LosuteServer/channel"
)

type Status struct {
	Current  string
	Latest   string
	Checking bool
	Offline  bool
}

type Client struct {
	dir               string
	http              *http.Client
	key               *rsa.PublicKey
	mu                sync.Mutex
	latest            *manifest
	checking, offline bool
	downloading       atomic.Bool
	rank              ranking
}

func New(dir string) *Client {
	c := &Client{dir: dir, http: &http.Client{CheckRedirect: redirect}, key: pinnedKey()}
	c.latest, _ = unpack(builtin, c.key)
	path := filepath.Join(dir, "LosuteApplication.zip")
	if st, err := os.Stat(path); err == nil && st.Size() <= maxPackage {
		if data, err := os.ReadFile(path); err == nil {
			if cached, err := unpack(data, c.key); err == nil && cached.newer(c.latest) {
				c.latest = cached
			}
		}
	}
	return c
}
func (c *Client) Servers() []channel.Server {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.latest == nil {
		return nil
	}
	return c.latest.Servers
}

func (c *Client) Status() Status {
	c.mu.Lock()
	defer c.mu.Unlock()
	s := Status{Current: Version, Checking: c.checking, Offline: c.offline}
	if c.latest != nil && versionCode(c.latest.Version) > versionCode(Version) {
		s.Latest = c.latest.Version
	}
	return s
}

func sources(target string, mirrors []string) []string {
	out := []string{target}
	seen := map[string]bool{}
	for _, prefix := range mirrors {
		if !seen[prefix] {
			out = append(out, prefix+"/"+target)
			seen[prefix] = true
		}
	}
	return out
}

type candidate struct {
	parsed *manifest
	data   []byte
}

func (c *Client) read(ctx context.Context, url string) candidate {
	var b bytes.Buffer
	if c.fetch(ctx, url, maxPackage, &b) != nil {
		return candidate{}
	}
	m, _ := unpack(b.Bytes(), c.key)
	return candidate{m, b.Bytes()}
}

func (c *Client) probe(ctx context.Context, old *manifest) (candidate, bool) {
	// Bootstrap origins are compiled in. Only a verified manifest may replace them.
	prefixes := []string{"https://gh-proxy.com", "https://gh-proxy.org"}
	if old != nil {
		prefixes = old.Mirrors
	}
	urls := append([]string{raw}, sources(latest, prefixes)...)
	best := candidate{parsed: old}
	found := false
	probeURLs(ctx, urls, c.read, func(result candidate) bool {
		m := result.parsed
		if m == nil || versionCode(m.Version) < versionCode(Version) {
			return false
		}
		if m.newer(best.parsed) {
			best = result
			found = true
			return true
		} else if best.parsed != nil && m.Version == best.parsed.Version && m.IssuedAt == best.parsed.IssuedAt &&
			m.Assets[androidFile] == best.parsed.Assets[androidFile] && m.Assets[windowsFile] == best.parsed.Assets[windowsFile] {
			found = true
			return true
		}
		return false
	})
	return best, found
}

// Check coalesces repeated foreground events. Never wait for a mirror on the app startup path.
func (c *Client) Check(parent context.Context) {
	c.mu.Lock()
	if c.checking {
		c.mu.Unlock()
		return
	}
	c.checking = true
	old := c.latest
	c.mu.Unlock()
	go c.refresh(parent, old)
}

func (c *Client) refresh(parent context.Context, old *manifest) {
	path := filepath.Join(c.dir, "LosuteApplication.zip")
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	best, ok := c.probe(ctx, old)
	if len(best.data) > 0 {
		save(path, best.data)
	}
	c.mu.Lock()
	c.checking, c.offline, c.latest = false, !ok, best.parsed
	c.mu.Unlock()
}

func save(path string, data []byte) {
	dir := filepath.Dir(path)
	if os.MkdirAll(dir, 0700) != nil {
		return
	}
	f, err := os.CreateTemp(dir, ".update-*")
	if err != nil {
		return
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if f.Close() == nil && err == nil {
		_ = os.Rename(f.Name(), path)
	}
}
