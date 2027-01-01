package app

import (
	"context"
	"sync"

	"losute/internal/direct"
	"losute/pkg/tunnel"
)

type app struct {
	mobile                      *Mobile
	cancelRoom                  context.CancelFunc
	windowsName                 string
	windowsAvatar               []byte
	windowsAvatarOnce           sync.Once
	profileVersion              uint64
	avatar                      []byte
	ctx                         context.Context
	mu                          sync.Mutex
	room                        *direct.Session
	recent                      *savedSession
	prefs                       preferences
	configFile, settingsWarning string
	identity                    [32]byte
	quit                        context.CancelFunc
	actions                     sync.Mutex
	account                     tunnel.Account
}

func (a *app) currentRoom() *direct.Session {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.room
}
