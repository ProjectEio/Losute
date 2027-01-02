package app

import (
	"errors"
	"net/http"

	"losute/internal/app/settings"
	"losute/internal/direct"
)

func roomOptions(p settings.Preferences) direct.Options {
	o := direct.Options{Access: direct.Mapping, LoopbackOnly: p.LoopbackOnly}
	if p.Wintun {
		o.Access = direct.System
	}
	if !p.LoopbackOnly {
		o.STUN, o.STUNInterfaces = p.STUN, p.STUNInterfaces
		o.TCPSTUN = p.TCPServers()
	}
	return o
}

func (a *app) saveSettings(r *http.Request) error {
	a.actions.Lock()
	defer a.actions.Unlock()
	p, err := a.prefs.Edit(r.Body)
	if err != nil {
		return err
	}
	if err := storeJSON(a.configFile, p); err != nil {
		return errors.New("无法保存本地设置")
	}
	changed := p.ProfileChanged(a.prefs)
	avatar := a.avatar
	if changed {
		avatar = p.Picture(a.systemAvatar)
		if session := a.currentRoom(); session != nil {
			session.SetProfile(p.Name(a.windowsName), avatar)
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
