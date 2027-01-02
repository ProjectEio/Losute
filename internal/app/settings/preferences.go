// Package settings owns persistent user preferences and validates partial edits.
package settings

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"runtime"
	"slices"
	"strings"

	"losute/internal/network/stunpool"
	"losute/internal/profile"
	"losute/pkg/stun"
)

// An omitted list follows the built-in pools. An explicit empty list
// disables discovery and must survive a save and restart.
type serverList []string

func (s serverList) IsZero() bool { return slices.Equal(s, stun.DefaultUDPServers) }

func (s *serverList) UnmarshalJSON(data []byte) error {
	var raw []string
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	uris, err := stunpool.Parse(raw)
	if err != nil {
		return err
	}
	*s = make(serverList, len(uris))
	for i, u := range uris {
		(*s)[i] = u.String()
	}
	return nil
}

// A settings edit starts with a shallow copy. Decoding an array must never
// reuse the bytes already shared with a running room.
type profilePhoto []byte

func (p *profilePhoto) UnmarshalJSON(data []byte) error {
	*p = nil
	return json.Unmarshal(data, (*[]byte)(p))
}

// Persist user preferences only. Room secrets are kept out of preferences.
type Preferences struct {
	Nickname               string       `json:",omitempty"`
	Photo                  profilePhoto `json:",omitempty"`
	AutoOpen, HideAvatar   bool
	Port                   int
	STUNInterfaces, Wintun bool
	LoopbackOnly           bool       `json:"-"` // Internal test fixture, never read from settings.
	STUN                   serverList `json:",omitzero"`
}

func Defaults() Preferences {
	return Preferences{
		AutoOpen: true, Port: 8787, Wintun: runtime.GOOS == "windows",
		STUNInterfaces: true,
		STUN:           stun.DefaultUDPServers,
	}
}

func (p *Preferences) validate() error {
	p.Nickname = strings.TrimSpace(p.Nickname)
	if p.Nickname != "" && !profile.ValidName(p.Nickname) {
		return errors.New("昵称最多 24 个字符")
	}
	if p.Port < 1 || p.Port > 65535 {
		return errors.New("端口范围为 1–65535")
	}
	_, err := stunpool.Parse(p.STUN)
	return err
}

func Load(file string) (Preferences, string) {
	p := Defaults()
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return p, ""
	}
	if err != nil || json.Unmarshal(data, &p) != nil || p.validate() != nil || (len(p.Photo) > 0 && !profile.Valid(p.Photo)) {
		return Defaults(), "设置读取失败，已使用默认值"
	}
	return p, ""
}

func (p Preferences) Name(fallback string) string {
	if p.Nickname != "" {
		return p.Nickname
	}
	return fallback
}

func (p Preferences) Picture(fallback func() []byte) []byte {
	if p.HideAvatar {
		return nil
	}
	if len(p.Photo) > 0 {
		return p.Photo
	}
	return fallback()
}

// Edit applies a partial JSON document to a copy. Failed validation must
// leave the live profile and server list unchanged.
func (p Preferences) Edit(input io.Reader) (Preferences, error) {
	next := p
	if err := json.NewDecoder(input).Decode(&next); err != nil {
		return p, err
	}
	if len(next.Photo) > 0 && !bytes.Equal(next.Photo, p.Photo) {
		next.Photo = profile.Thumbnail(bytes.NewReader(next.Photo))
		if len(next.Photo) == 0 {
			return p, errors.New("无法读取头像")
		}
	}
	if err := next.validate(); err != nil {
		return p, err
	}
	return next, nil
}

func (p Preferences) ProfileChanged(other Preferences) bool {
	return p.HideAvatar != other.HideAvatar || p.Nickname != other.Nickname || !bytes.Equal(p.Photo, other.Photo)
}

// TCPServers uses separate built-in endpoints only for the default UDP pool.
// An explicit empty list disables both discovery paths.
func (p Preferences) TCPServers() []string {
	if p.STUN.IsZero() {
		return stun.DefaultTCPServers
	}
	return p.STUN
}
