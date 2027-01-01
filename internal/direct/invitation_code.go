package direct

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strconv"
	"strings"

	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

// Invitation holds a validated signaling origin and the room's key material.
type Invitation struct {
	provider            tunnel.Provider
	base, secret, token string
	subnet              byte
	aead                cipher.AEAD
}

// A room code carries the selected /24 and a separate 256-bit key.
// Reopening an invitation preserves both, on any member.
func newInvitation(adapter bool) (Invitation, error) {
	var material [33]byte
	rand.Read(material[:])
	if adapter {
		reserved, err := vnet.OccupiedSubnets()
		if err != nil {
			return Invitation{}, err
		}
		material[0], err = reserved.Pick(material[0])
		if err != nil {
			return Invitation{}, err
		}
	}
	return makeInvitation(material[:])
}

// ParseInvitation checks the origin before Android requests VPN permission.
// Only the local integration harness accepts a loopback signaling endpoint.
func ParseInvitation(code string, local bool) (Invitation, error) {
	var i Invitation
	base, secret, _ := strings.Cut(strings.TrimSpace(code), "#")
	provider := tunnel.PublicProvider(base)
	if local {
		port, ok := strings.CutPrefix(base, "http://127.0.0.1:")
		n, err := strconv.ParseUint(port, 10, 16)
		if !ok || err != nil || n == 0 {
			return i, errors.New("本机测试模式只能加入本机测试网络")
		}
		provider = tunnel.ProviderLocal
	}
	if provider == "" || len(secret) != 44 {
		return i, errors.New("请粘贴完整邀请码")
	}
	raw, err := base64.RawURLEncoding.DecodeString(secret)
	if err != nil || len(raw) != 33 {
		return i, errors.New("请粘贴完整邀请码")
	}
	i, err = makeInvitation(raw)
	i.base, i.provider = base, provider
	return i, err
}

func makeInvitation(raw []byte) (Invitation, error) {
	block, err := aes.NewCipher(raw[1:])
	if err != nil {
		return Invitation{}, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return Invitation{}, err
	}
	token := sha256.Sum256(append([]byte("losute-invite-v2"), raw...))
	return Invitation{secret: base64.RawURLEncoding.EncodeToString(raw), token: hex.EncodeToString(token[:]), subnet: raw[0], aead: aead}, nil
}
