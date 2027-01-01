package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"runtime"
	"slices"
	"strings"

	"losute/internal/direct"
	"losute/internal/discovery"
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
	uris, err := discovery.Parse(raw)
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

// Persist user preferences only. Room keys and login credentials stay in memory.
type preferences struct {
	Nickname                      string       `json:",omitempty"`
	Photo                         profilePhoto `json:",omitempty"`
	AutoOpen, HideAvatar          bool
	Port                          int
	STUNInterfaces, Wintun        bool
	LoopbackOnly                  bool       `json:"-"` // Internal test fixture, never read from settings.
	STUN                          serverList `json:",omitzero"`
	Gateway, UPnPControl, NAT1To1 string
}

func defaults() preferences {
	return preferences{
		AutoOpen: true, Port: 8787, Wintun: runtime.GOOS == "windows",
		STUNInterfaces: true,
		STUN:           stun.DefaultUDPServers,
	}
}

func (p preferences) options() direct.Options {
	o := direct.Options{Access: direct.Mapping, LoopbackOnly: p.LoopbackOnly}
	if p.Wintun {
		o.Access = direct.System
	}
	if !p.LoopbackOnly {
		o.STUN, o.STUNInterfaces = p.STUN, p.STUNInterfaces
		// The built-in UDP endpoints do not all provide STUN over TCP.
		// Respect custom server lists, including an explicitly empty list.
		o.TCPSTUN = p.STUN
		if p.STUN.IsZero() {
			o.TCPSTUN = stun.DefaultTCPServers
		}
		o.Gateway, o.UPnPControl, o.NAT1To1 = p.Gateway, p.UPnPControl, p.NAT1To1
	}
	return o
}

func (p *preferences) validate() error {
	p.Nickname = strings.TrimSpace(p.Nickname)
	if p.Nickname != "" && !profile.ValidName(p.Nickname) {
		return errors.New("昵称最多 24 个字符")
	}
	if p.Port < 1 || p.Port > 65535 {
		return errors.New("端口范围为 1–65535")
	}
	p.Gateway = strings.TrimSpace(p.Gateway)
	p.UPnPControl = strings.TrimSpace(p.UPnPControl)
	p.NAT1To1 = strings.TrimSpace(p.NAT1To1)
	return direct.ValidateNetwork(direct.Options{
		Gateway: p.Gateway, UPnPControl: p.UPnPControl, NAT1To1: p.NAT1To1,
	})
}

func loadSettings(file string) (preferences, string) {
	p := defaults()
	data, err := os.ReadFile(file)
	if errors.Is(err, os.ErrNotExist) {
		return p, ""
	}
	if err != nil || json.Unmarshal(data, &p) != nil || p.validate() != nil || (len(p.Photo) > 0 && !profile.Valid(p.Photo)) {
		return defaults(), "设置读取失败，已使用默认值"
	}
	return p, ""
}

func (a *app) saveSettings(r *http.Request) error {
	a.actions.Lock()
	defer a.actions.Unlock()
	p := a.prefs
	if err := json.NewDecoder(r.Body).Decode(&p); err != nil {
		return err
	}
	if len(p.Photo) > 0 && !bytes.Equal(a.prefs.Photo, p.Photo) {
		p.Photo = profile.Thumbnail(bytes.NewReader(p.Photo))
		if len(p.Photo) == 0 {
			return errors.New("无法读取头像")
		}
	}
	if err := p.validate(); err != nil {
		return err
	}
	if err := storeJSON(a.configFile, p); err != nil {
		return errors.New("无法保存本地设置")
	}
	changed := p.HideAvatar != a.prefs.HideAvatar || !bytes.Equal(p.Photo, a.prefs.Photo) || p.Nickname != a.prefs.Nickname
	avatar := a.avatar
	if changed {
		avatar = p.picture(a.systemAvatar)
		if session := a.currentRoom(); session != nil {
			session.SetProfile(p.name(a.windowsName), avatar)
		}
	}
	a.mu.Lock()
	if changed {
		a.profileVersion++
	}
	a.avatar = avatar
	a.prefs, a.settingsWarning = p, ""
	a.mu.Unlock()
	return nil
}

func (p preferences) name(fallback string) string {
	if p.Nickname != "" {
		return p.Nickname
	}
	return fallback
}
func (p preferences) picture(fallback func() []byte) []byte {
	if p.HideAvatar {
		return nil
	}
	if len(p.Photo) > 0 {
		return p.Photo
	}
	return fallback()
}
