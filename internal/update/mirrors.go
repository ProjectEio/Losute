package update

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"
)

// Bound simultaneous requests, not catalogue length. Do not start a goroutine
// for every mirror. The first valid result leaves a short race for fresher or
// faster alternatives, then all outstanding requests are cancelled.
const parallelProbes = 6

func probeURLs[T any](parent context.Context, urls []string, read func(context.Context, string) T, accept func(T) bool) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	results := make(chan T, parallelProbes)
	var settle <-chan time.Time
	active := 0
	for active > 0 || len(urls) > 0 {
		if ctx.Err() != nil {
			return
		}
		for active < parallelProbes && len(urls) > 0 {
			url := urls[0]
			urls = urls[1:]
			active++
			go func() {
				attempt, stop := context.WithTimeout(ctx, 4*time.Second)
				defer stop()
				v := read(attempt, url)
				select {
				case results <- v:
				case <-ctx.Done():
				}
			}()
		}
		select {
		case <-ctx.Done():
			return
		case <-settle:
			return
		case result := <-results:
			active--
			if accept(result) && settle == nil {
				settle = time.After(850 * time.Millisecond)
			}
		}
	}
}

type ranking struct {
	release *manifest
	target  string
	until   time.Time
	urls    []string
}
type sample struct {
	url     string
	seconds float64
}

const sampleBytes = 32 << 10

// ZIP and APK start with the local-file header. This is only a speed hint.
// No sample can bypass the authenticated hash of the complete download.
func (c *Client) sample(ctx context.Context, url string, size int64) sample {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return sample{}
	}
	req.Header.Set("User-Agent", "Losute-Updater")
	req.Header.Set("Range", fmt.Sprintf("bytes=0-%d", sampleBytes-1))
	req.Header.Set("Accept-Encoding", "identity")
	start := time.Now()
	res, err := c.http.Do(req)
	if err != nil {
		return sample{}
	}
	defer res.Body.Close()
	latency := time.Since(start)
	switch res.StatusCode {
	case http.StatusPartialContent:
		if res.Header.Get("Content-Range") != fmt.Sprintf("bytes 0-%d/%d", sampleBytes-1, size) {
			return sample{}
		}
	case http.StatusOK:
		if res.ContentLength >= 0 && res.ContentLength != size {
			return sample{}
		}
	default:
		return sample{}
	}
	if strings.HasPrefix(strings.ToLower(res.Header.Get("Content-Type")), "text/") {
		return sample{}
	}
	b := make([]byte, sampleBytes)
	if _, err = io.ReadFull(res.Body, b); err != nil || !bytes.HasPrefix(b, []byte("PK\x03\x04")) {
		return sample{}
	}
	elapsed := max(time.Since(start)-latency, time.Millisecond)
	return sample{url, latency.Seconds() + elapsed.Seconds()*float64(size)/sampleBytes}
}

// Download serializes access to the in-memory cache. A changed signed
// directory always starts a new measurement, even for the same version.
func (c *Client) ranked(ctx context.Context, m *manifest, target string, size int64) []string {
	if c.rank.release == m && c.rank.target == target && time.Now().Before(c.rank.until) {
		return c.rank.urls
	}
	urls := sources(target, m.Mirrors)
	if size < sampleBytes || len(urls) == 1 {
		return urls
	}
	test, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var fast []sample
	probeURLs(test, urls, func(ctx context.Context, url string) sample { return c.sample(ctx, url, size) }, func(s sample) bool {
		if s.url == "" {
			return false
		}
		fast = append(fast, s)
		return true
	})
	if len(fast) == 0 {
		return urls
	}
	slices.SortStableFunc(fast, func(a, b sample) int {
		if a.seconds < b.seconds {
			return -1
		}
		if a.seconds > b.seconds {
			return 1
		}
		return 0
	})
	seen := map[string]bool{}
	order := make([]string, 0, len(urls))
	for _, s := range fast {
		order = append(order, s.url)
		seen[s.url] = true
	}
	for _, url := range urls {
		if !seen[url] {
			order = append(order, url)
		}
	}
	c.rank = ranking{m, target, time.Now().Add(30 * time.Minute), order}
	return order
}
