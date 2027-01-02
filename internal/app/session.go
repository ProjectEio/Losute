package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"losute/internal/direct"
	"losute/pkg/tunnel"
)

// RecentSession is the dashboard summary. Recovery credentials and the
// virtual address seed are confined to the local savedSession.
type RecentSession struct {
	Action    string
	Provider  tunnel.Provider `json:",omitempty"`
	Subnet    string
	Access    direct.Access
	Active    bool
	UpdatedAt int64
}

type savedSession struct {
	RecentSession
	Code     string   `json:",omitempty"`
	Identity [32]byte `json:",omitzero"`
}

func sessionFile(configFile string) string {
	if configFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(configFile), "session.json")
}

func loadRecent(configFile string, loopback bool) *savedSession {
	file := sessionFile(configFile)
	if file == "" {
		return nil
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var rec savedSession
	if json.Unmarshal(data, &rec) != nil {
		return nil
	}
	switch rec.Action {
	case "host":
		if rec.Provider.Public() {
			if _, err := direct.ParseInvitation(rec.Code, false); err != nil {
				return nil
			}
		}
		if !validProvider(rec.Provider, loopback) {
			return nil
		}
	case "join":
		if _, err := direct.ParseInvitation(rec.Code, loopback); err != nil {
			return nil
		}
	default:
		return nil
	}
	return &rec
}

// Room actions serialize writers. Publish an immutable replacement together
// with its room so state readers never see an active record after leaving.
func (a *app) publishRoom(room *direct.Session, next *savedSession) {
	a.mu.Lock()
	previous := a.recent
	a.room, a.recent = room, next
	if room != nil || next == nil || !next.Active {
		a.resume, a.recoveryError = nil, ""
	}
	if room == nil && a.cancelRoom != nil {
		a.cancelRoom()
		a.cancelRoom = nil
	}
	a.mu.Unlock()
	if file := sessionFile(a.configFile); file != "" && next != nil && next != previous {
		if err := storeJSON(file, next); err != nil {
			a.mu.Lock()
			a.settingsWarning = "无法保存最近的网络"
			a.mu.Unlock()
		}
	}
}

func (a *app) forgetRecent() error {
	if file := sessionFile(a.configFile); file != "" {
		if err := os.Remove(file); err != nil && !errors.Is(err, os.ErrNotExist) {
			return errors.New("无法清除最近的网络")
		}
	}
	a.publishRoom(nil, nil)
	return nil
}

func (a *app) updateRecentProvider(provider tunnel.Provider) {
	if a.recent == nil || a.recent.Action != "host" {
		return
	}
	next := *a.recent
	next.Provider = provider
	next.UpdatedAt = time.Now().UnixMilli()
	a.publishRoom(a.room, &next)
}

func (a *app) deactivateRecent() {
	next := a.recent
	if next != nil && next.Active {
		rec := *next
		rec.Active = false
		next = &rec
	}
	a.publishRoom(nil, next)
}

func (a *app) reconnect(name string) error {
	rec := a.recent
	if rec == nil {
		return errors.New("没有可恢复的会话")
	}
	if strings.TrimSpace(name) == "" {
		name = a.prefs.Name(a.windowsName)
	}
	return a.enter(roomRequest{Action: rec.Action, Name: name, Provider: rec.Provider, Code: rec.Code})
}
