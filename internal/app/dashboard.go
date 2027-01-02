package app

import (
	"context"
	"sync"

	"losute/internal/app/settings"
	"losute/internal/direct"
	"losute/internal/update"
)

type app struct {
	updates                     *update.Client
	mobile                      *Mobile
	cancelRoom                  context.CancelFunc
	resume                      *recovery
	recoveryError               string
	windowsName                 string
	windowsAvatar               []byte
	windowsAvatarOnce           sync.Once
	profileVersion              uint64
	avatar                      []byte
	ctx                         context.Context
	mu                          sync.Mutex
	room                        *direct.Session
	recent                      *savedSession
	prefs                       settings.Preferences
	configFile, settingsWarning string
	identity                    [32]byte
	quit                        context.CancelFunc
	actions                     sync.Mutex
}

func (a *app) currentRoom() *direct.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.room
}
