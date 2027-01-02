package app

import (
	"errors"
	"net/http"

	"losute/internal/app/settings"
	"losute/internal/desktop"
	"losute/internal/direct"
)

func roomOptions(p settings.Preferences) direct.Options {
	o := direct.Options{Access: direct.Mapping, LoopbackOnly: p.LoopbackOnly}
	if p.Wintun {
		o.Access = direct.System
	}
	if !p.LoopbackOnly {
		o.STUN = p.STUN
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
	if err := a.persistPreferences(p, desktop.SetAutoStart); err != nil {
		return err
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

func (a *app) persistPreferences(next settings.Preferences, setStartup func(bool) error) error {
	changed := next.AutoStart != a.prefs.AutoStart
	if changed {
		if a.mobile != nil {
			return errors.New("仅 Windows 支持开机自启")
		}
		if setStartup(next.AutoStart) != nil {
			return errors.New("无法更改开机自启，请检查 Windows 任务计划程序")
		}
	}
	if err := storeJSON(a.configFile, next); err != nil {
		if changed && setStartup(a.prefs.AutoStart) != nil {
			return errors.New("无法保存设置或还原启动项，请检查 Windows 任务计划程序")
		}
		return errors.New("无法保存本地设置")
	}
	return nil
}
