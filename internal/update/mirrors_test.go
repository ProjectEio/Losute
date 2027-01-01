package update

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"slices"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalogueHasNoMirrorCountLimit(t *testing.T) {
	m, err := unpack(builtin, pinnedKey())
	if err != nil {
		t.Fatal(err)
	}
	for i := range 2000 {
		m.Mirrors = append(m.Mirrors, fmt.Sprintf("https://m%d.example", i))
	}
	if !m.valid() {
		t.Fatal("rejected large signed directory")
	}
	urls := sources(latest, append(m.Mirrors, m.Mirrors...))
	if len(urls) != len(m.Mirrors)+1 {
		t.Fatal("duplicate mirrors")
	}
	var active, peak atomic.Int64
	var seen int
	probeURLs(t.Context(), urls, func(_ context.Context, s string) string {
		n := active.Add(1)
		defer active.Add(-1)
		for old := peak.Load(); n > old; old = peak.Load() {
			if peak.CompareAndSwap(old, n) {
				break
			}
		}
		return s
	}, func(s string) bool { seen++; return false })
	if seen != len(urls) || peak.Load() > parallelProbes {
		t.Fatal(seen, peak.Load())
	}
}

func TestRankByRangeAndInvalidate(t *testing.T) {
	c := New(t.TempDir())
	m := c.latest
	m.Mirrors = []string{"https://slow.example", "https://fast.example", "https://html.example"}
	const total = 102400
	var calls atomic.Int64
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Range") != "bytes=0-32767" {
			t.Error("probe was not a range request")
		}
		calls.Add(1)
		body := make([]byte, sampleBytes)
		copy(body, "PK\x03\x04")
		switch r.URL.Host {
		case "slow.example":
			time.Sleep(35 * time.Millisecond)
		case "fast.example":
		default:
			copy(body, "HTML")
		}
		res := response(body)
		res.Header = http.Header{"Content-Range": []string{"bytes 0-32767/102400"}}
		res.StatusCode = 206
		return res, nil
	})
	first := c.ranked(t.Context(), m, latest, total)
	if len(first) != 4 || first[0] != "https://fast.example/"+latest || first[1] != "https://slow.example/"+latest {
		t.Fatal(first)
	}
	if !slices.Equal(first, c.ranked(t.Context(), m, latest, total)) || calls.Load() != 4 {
		t.Fatal("cache miss")
	}
	c.rank.until = time.Now().Add(-time.Minute)
	c.ranked(t.Context(), m, latest, total)
	if calls.Load() != 8 {
		t.Fatal("cached stale samples")
	}
}

func TestDirectoryTampering(t *testing.T) {
	m, err := unpack(builtin, pinnedKey())
	if err != nil || len(m.Servers) == 0 {
		t.Fatal("missing pinned nodes")
	}
	if _, err = unpack(bytes.Repeat([]byte("x"), maxPackage+1), pinnedKey()); err == nil {
		t.Fatal("oversized archive")
	}
	key := testKey(t)
	blob := fixture(t, key, "2.0.0", 10, "true")
	if _, err = unpack(bytes.Replace(blob, []byte(m.Servers[0].ID), []byte("bad"), 1), &key.PublicKey); err == nil {
		t.Fatal("modified server accepted")
	}
}
