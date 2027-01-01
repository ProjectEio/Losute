// Package update authenticates mirror metadata and release downloads.
package update

import (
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
	"regexp"
	"strconv"
	"strings"
	"time"
)

// The tag build overrides this with -X. Never infer a version from the mirror.
var Version = "1.0.1"

//go:embed release.pem
var publicPEM []byte

const (
	androidFile = "Losute-Android-arm64.apk"
	windowsFile = "Losute-Windows-amd64.zip"
	maxManifest = 16384
	maxMirrors  = 12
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
	hash := sha256.Sum256(append([]byte("Losute/update/v1\n"), e.Payload...))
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
	if m.Schema != 1 || m.Project != "ProjectEio/Losute" || versionCode(m.Version) == 0 ||
		m.IssuedAt <= 0 || m.IssuedAt > time.Now().Add(24*time.Hour).Unix() ||
		len(m.Mirrors) > maxMirrors || len(m.Assets) != 2 {
		return false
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
