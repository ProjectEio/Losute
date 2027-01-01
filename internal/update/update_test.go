package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type transport func(*http.Request) (*http.Response, error)

func (fn transport) RoundTrip(r *http.Request) (*http.Response, error) { return fn(r) }

func response(body []byte) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(body)), ContentLength: -1}
}

func fixture(t *testing.T, key *rsa.PrivateKey, version string, seq int64, body string) []byte {
	t.Helper()
	h := sha256.Sum256([]byte(body))
	a := asset{int64(len(body)), hex.EncodeToString(h[:])}
	root, err := unpack(builtin, pinnedKey())
	if err != nil {
		t.Fatal(err)
	}
	m := manifest{2, "ProjectEio/Losute", version, seq, []string{"https://mirror.example"}, root.Servers, map[string]asset{androidFile: a, windowsFile: a}}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(append([]byte("Losute/update/v2\n"), data...))
	sig, err := rsa.SignPSS(rand.Reader, key, crypto.SHA256, hash[:], &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash})
	if err != nil {
		t.Fatal(err)
	}
	rawData, err := json.Marshal(envelope{data, sig})
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	z := zip.NewWriter(&buf)
	f, err := z.CreateHeader(&zip.FileHeader{Name: "update.json", Method: zip.Store})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.Write(rawData); err != nil {
		t.Fatal(err)
	}
	if err = z.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func testKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func TestManifestTrust(t *testing.T) {
	key := testKey(t)
	data := fixture(t, key, "2.0.0", 1, "binary")
	if _, err := unpack(data, &key.PublicKey); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"mirror.example", "2.0.0", "ProjectEio", "SHA256"} {
		altered := bytes.Replace(data, []byte(name), []byte("modified"), 1)
		if _, err := unpack(altered, &key.PublicKey); err == nil {
			t.Fatalf("accepted changed %s", name)
		}
	}
	if _, err := unpack(data, pinnedKey()); err == nil {
		t.Fatal("untrusted key")
	}
	if _, err := unpack(bytes.Repeat([]byte(" "), maxManifest+1), &key.PublicKey); err == nil {
		t.Fatal("oversize")
	}
	for _, bad := range []string{"v1.0.1", "01.1.1", "0.0.0", "1.0.0-pre", "1/../2", "1.1.1000", "2100.0.0", "1.1.-1"} {
		if versionCode(bad) != 0 {
			t.Fatalf("invalid version %q", bad)
		}
	}
	if versionCode("1.10.0") <= versionCode("1.9.999") {
		t.Fatal("lexicographic version comparison")
	}
}

func TestRejectReplayAndPoisonedMirrors(t *testing.T) {
	key := testKey(t)
	valid := fixture(t, key, "2.0.0", 10, "signed")
	old := fixture(t, key, "1.9.0", 11, "older")
	forged := bytes.Replace(valid, []byte("mirror.example"), []byte("poison.example"), 1)
	c := New(t.TempDir())
	c.key = &key.PublicKey
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case latest:
			return response(old), nil
		case raw:
			return response(forged), nil
		default:
			return response(valid), nil
		}
	})
	c.refresh(t.Context(), c.latest)
	if s := c.Status(); s.Latest != "2.0.0" || s.Offline {
		t.Fatal(s)
	}
	for _, bad := range [][]byte{old, forged, fixture(t, key, "2.0.0", 12, "replaced"), fixture(t, key, "2.0.0", 8, "signed")} {
		c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
			if r.URL.Host == "poison.example" {
				t.Error("contacted an unauthenticated mirror")
			}
			return response(bad), nil
		})
		c.refresh(t.Context(), c.latest)
		if s := c.Status(); s.Latest != "2.0.0" || !s.Offline {
			t.Fatal(s)
		}
		stored, err := os.ReadFile(filepath.Join(c.dir, "LosuteApplication.zip"))
		if err != nil || !bytes.Equal(stored, valid) {
			t.Fatal("trusted cache overwritten")
		}
	}
}

func TestDownloadRequiresExactBytesAndSize(t *testing.T) {
	key := testKey(t)
	m, err := unpack(fixture(t, key, "2.0.0", 1, "valid"), &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	c := New(t.TempDir())
	c.latest = m
	for _, bad := range []string{"bogus", "v", "valid-oversize"} {
		c.http.Transport = transport(func(*http.Request) (*http.Response, error) { return response([]byte(bad)), nil })
		if f, _, e := c.Download(t.Context(), false); e == nil || f != nil {
			t.Fatal("unverified release returned")
		}
		files, e := os.ReadDir(c.dir)
		if e != nil || len(files) > 0 {
			t.Fatal("temporary file leaked")
		}
	}
	c.http.Transport = transport(func(r *http.Request) (*http.Response, error) {
		if strings.HasPrefix(r.URL.String(), "https://mirror.example/"+upstream+"2.0.0/") {
			return response([]byte("valid")), nil
		}
		return response([]byte("bogus")), nil
	})
	for _, android := range []bool{true, false} {
		f, name, e := c.Download(t.Context(), android)
		if e != nil {
			t.Fatal(e)
		}
		data, e := io.ReadAll(f)
		f.Close()
		if e != nil || string(data) != "valid" || (name == androidFile) != android {
			t.Fatal(name, e)
		}
	}
}

func TestLiveRelease(t *testing.T) {
	if os.Getenv("LOSUTE_CHECK_LIVE_RELEASE") != "1" {
		t.Skip("opt in to GitHub release download")
	}
	prev := Version
	Version = "0.0.1"
	defer func() { Version = prev }()
	c := New(t.TempDir())
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	c.Check(ctx)
	for c.Status().Checking {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	if c.Status().Offline || c.latest == nil {
		t.Fatal("no verified release")
	}
	t.Log("Verified version", c.latest.Version, "mirrors", len(c.latest.Mirrors))
	for _, android := range []bool{false, true} {
		f, name, err := c.Download(ctx, android)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		t.Log("Verified", name)
	}
}
