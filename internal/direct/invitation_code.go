package direct

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"github.com/ProjectEio/LosuteServer/channel"
	"regexp"
	"strconv"
	"strings"

	"losute/internal/vnet"
	"losute/pkg/tunnel"
)

// Invitation holds a validated signaling origin and the room's key material.
type Invitation struct {
	provider            tunnel.Provider
	server              channel.Server
	seed                [33]byte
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

var serverID = regexp.MustCompile("^[a-z0-9][a-z0-9-]{0,23}$")

// Only the local integration harness accepts a URL. A public invite cannot
// supply an address or key, it selects an entry in the authenticated catalogue.
func ParseInvitation(code string, local bool, servers ...channel.Server) (Invitation, error) {
	invalid := errors.New("请粘贴完整的房间令牌")
	code = strings.TrimSpace(code)
	base, secret, _ := strings.Cut(code, "#")
	var id, number string
	if local {
		port, ok := strings.CutPrefix(base, "http://127.0.0.1:")
		n, err := strconv.ParseUint(port, 10, 16)
		if !ok || err != nil || n == 0 {
			return Invitation{}, errors.New("本机测试模式只能加入本机测试网络")
		}
	} else {
		parts := strings.Split(code, ".")
		if len(parts) != 4 || parts[0] != "L2" || !serverID.MatchString(parts[1]) {
			return Invitation{}, invalid
		}
		id, number, secret = parts[1], parts[2], parts[3]
	}
	if len(secret) != 44 {
		return Invitation{}, invalid
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(secret)
	if err != nil || len(raw) != 33 {
		return Invitation{}, invalid
	}
	i, err := makeInvitation(raw)
	if err != nil {
		return Invitation{}, err
	}
	if local {
		i.base, i.provider = base, tunnel.ProviderLocal
		return i, nil
	}
	if channel.Number(raw) != number {
		return Invitation{}, invalid
	}
	i.provider = tunnel.ProviderServer
	i.server.ID = id
	if len(servers) > 0 {
		for _, s := range servers {
			if s.ID == id && s.Valid() {
				i.server = s
				return i, nil
			}
		}
		return Invitation{}, errors.New("未找到受信任的信令服务器，请更新服务器目录")
	}
	return i, nil
}
func (i Invitation) code() string {
	if !i.provider.Public() {
		return i.base + "#" + i.secret
	}
	return "L2." + i.server.ID + "." + channel.Number(i.seed[:]) + "." + i.secret
}
func (s *Session) RecoveryCode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.invite.provider.Public() || s.invite.server.ID == "" {
		return ""
	}
	return s.invite.code()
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
	return Invitation{seed: [33]byte(raw), secret: base64.RawURLEncoding.EncodeToString(raw), token: hex.EncodeToString(token[:]), subnet: raw[0], aead: aead}, nil
}
