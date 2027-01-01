// Package update authenticates mirror metadata and release downloads.
package update

import (
	"archive/zip"
	"bytes"
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"github.com/ProjectEio/LosuteServer/channel"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The tag build overrides this with -X. Never infer a version from the mirror.
var Version = "1.0.2"

//go:embed release.pem
var publicPEM []byte

const (
	androidFile = "Losute-Android-arm64.apk"
	windowsFile = "Losute-Windows-amd64.zip"
	maxManifest = 16384
	maxMirrors  = 64
)

type envelope struct {
	Payload   json.RawMessage
	Signature []byte
}

type manifest struct {
	Schema   int
	Project  string
	Version  string
	IssuedAt int64
	Mirrors  []string
	Servers  []channel.Server
	Assets   map[string]asset
}

type asset struct {
	Size   int64
	SHA256 string
}

var (
	origin     = regexp.MustCompile(`^https://([a-z0-9][a-z0-9-]{0,62}\.)+[a-z]{2,63}$`)
	errInvalid = errors.New("更新清单无效")
)

func versionCode(s string) int {
	parts := strings.Split(s, ".")
	if len(parts) != 3 {
		return 0
	}
	code := 0
	for i, part := range parts {
		n, err := strconv.Atoi(part)
		if err != nil || n < 0 || n > 2099 || (i > 0 && n > 999) || strconv.Itoa(n) != part {
			return 0
		}
		code = code*1000 + n
	}
	return code
}

func pinnedKey() *rsa.PublicKey {
	block, _ := pem.Decode(publicPEM)
	if block == nil {
		return nil
	}
	k, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil
	}
	pub, _ := k.(*rsa.PublicKey)
	return pub
}

// The signed input is the exact compact payload, not a re-encoding of parsed fields.
func verify(data []byte, key *rsa.PublicKey) (*manifest, error) {
	if len(data) > maxManifest || key == nil {
		return nil, errInvalid
	}
	var e envelope
	if json.Unmarshal(data, &e) != nil || len(e.Signature) != key.Size() {
		return nil, errInvalid
	}
	hash := sha256.Sum256(append([]byte("Losute/update/v2\n"), e.Payload...))
	if rsa.VerifyPSS(key, crypto.SHA256, hash[:], e.Signature, &rsa.PSSOptions{SaltLength: rsa.PSSSaltLengthEqualsHash}) != nil {
		return nil, errInvalid
	}
	d := json.NewDecoder(bytes.NewReader(e.Payload))
	d.DisallowUnknownFields()
	var m manifest
	if d.Decode(&m) != nil || !m.valid() {
		return nil, errInvalid
	}
	return &m, nil
}

func (m *manifest) valid() bool {
	if m.Schema != 2 || m.Project != "ProjectEio/Losute" || versionCode(m.Version) == 0 ||
		m.IssuedAt <= 0 || m.IssuedAt > time.Now().Add(24*time.Hour).Unix() ||
		len(m.Mirrors) > maxMirrors || len(m.Assets) != 2 {
		return false
	}
	if len(m.Servers) == 0 || len(m.Servers) > 24 {
		return false
	}
	seen := map[string]bool{}
	for _, s := range m.Servers {
		if !s.Valid() || seen[s.ID] {
			return false
		}
		seen[s.ID] = true
	}
	for _, prefix := range m.Mirrors {
		if len(prefix) > 260 || !origin.MatchString(prefix) {
			return false
		}
	}
	for _, name := range []string{androidFile, windowsFile} {
		a := m.Assets[name]
		digest, err := hex.DecodeString(a.SHA256)
		if err != nil || len(digest) != sha256.Size || a.Size <= 0 || a.Size > 256<<20 {
			return false
		}
	}
	return true
}

// A reissued mirror list may update locations, never replace a published binary.
func (m *manifest) newer(old *manifest) bool {
	if old == nil {
		return true
	}
	if m.Version != old.Version {
		return versionCode(m.Version) > versionCode(old.Version)
	}
	return m.IssuedAt > old.IssuedAt && m.Assets[androidFile] == old.Assets[androidFile] &&
		m.Assets[windowsFile] == old.Assets[windowsFile]
}

//go:embed LosuteApplication.zip
var builtin []byte

// Read one bounded entry in memory. No paths are extracted to disk.
func unpack(data []byte, key *rsa.PublicKey) (*manifest, error) {
	if len(data) > maxManifest+1024 {
		return nil, errInvalid
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 1 || z.File[0].Name != "update.json" || z.File[0].UncompressedSize64 > maxManifest {
		return nil, errInvalid
	}
	f, err := z.File[0].Open()
	if err != nil {
		return nil, errInvalid
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxManifest+1))
	if err != nil {
		return nil, errInvalid
	}
	return verify(b, key)
}
