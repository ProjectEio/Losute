package app

import (
	"encoding/json"
	"net/http"

	"losute/internal/direct"
	"losute/internal/update"
)

type localProfile struct {
	Name, WindowsName string
	Custom, Hidden    bool
	Version           uint64
}

func (a *app) state(w http.ResponseWriter, _ *http.Request) {
	a.mu.Lock()
	prefs, warning, session := a.prefs, a.settingsWarning, a.room
	recovering, recoveryError := a.resume != nil, a.recoveryError
	var recent *RecentSession
	if a.recent != nil {
		recent = &a.recent.RecentSession
	}
	profile := localProfile{Name: prefs.Name(a.windowsName), WindowsName: a.windowsName, Custom: len(prefs.Photo) > 0, Hidden: prefs.HideAvatar, Version: a.profileVersion}
	a.mu.Unlock()
	v := struct {
		Update                      update.Status
		Servers                     []string
		Profile                     localProfile
		Room                        *direct.Status
		Recent                      *RecentSession `json:",omitempty"`
		AutoOpen, AutoStart, Wintun bool
		Recovering                  bool
		RecoveryError               string
		Android                     bool
		SettingsWarning             string
	}{Profile: profile, Recent: recent, AutoOpen: prefs.AutoOpen, AutoStart: prefs.AutoStart, Recovering: recovering, RecoveryError: recoveryError, Wintun: prefs.Wintun, Android: a.mobile != nil, SettingsWarning: warning}
	if a.updates != nil {
		v.Update = a.updates.Status()
		for _, node := range a.updates.Servers() {
			v.Servers = append(v.Servers, node.ID)
		}
	}
	if session != nil {
		snapshot := session.Status()
		v.Room = &snapshot
		v.Profile.Name = snapshot.Name
	}
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, "无法生成状态快照", http.StatusInternalServerError)
		return
	}
	_, _ = w.Write(body)
}
