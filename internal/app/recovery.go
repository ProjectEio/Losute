package app

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"losute/internal/direct"
)

type recovery struct {
	cancel context.CancelFunc
}

// On Android the visible Activity initiates recovery after its permission
// bridge is ready. The Windows tray works even when no browser is opened.
func (a *app) resumeOnStart() {
	rec := a.recent
	if rec == nil || !rec.Active {
		return
	}
	if roomOptions(a.prefs).Access != rec.Access {
		a.recoveryError = "接入模式已改变，请确认后重连"
		return
	}
	if a.mobile != nil {
		return
	}
	ctx, cancel := context.WithCancel(a.ctx)
	r := &recovery{cancel: cancel}
	a.resume = r
	go a.restore(ctx, r, rec)
}

func (a *app) interruptRecovery(action string) {
	switch action {
	case "leave", "forget", "host", "join", "reconnect":
		a.mu.Lock()
		if a.resume != nil {
			a.resume.cancel()
			a.resume = nil
		}
		a.recoveryError = ""
		a.mu.Unlock()
	}
}

func (a *app) restore(ctx context.Context, r *recovery, rec *savedSession) {
	for delay := time.Second; ; delay = min(30*time.Second, delay*2) {
		a.actions.Lock()
		err := a.restoreOnce(ctx, rec)
		a.actions.Unlock()
		if err == nil || ctx.Err() != nil {
			return
		}
		retry := direct.RetryInvitation(err)
		a.mu.Lock()
		if a.resume == r {
			a.recoveryError = err.Error()
			if !retry {
				a.resume = nil
			}
		}
		a.mu.Unlock()
		if !retry {
			r.cancel()
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay + rand.N(delay/4)):
		}
	}
}

func (a *app) restoreOnce(ctx context.Context, rec *savedSession) error {
	if ctx.Err() != nil || a.room != nil || a.recent != rec {
		return context.Canceled
	}
	if roomOptions(a.prefs).Access != rec.Access {
		return errors.New("接入模式已改变，请确认后重连")
	}
	req := roomRequest{Action: rec.Action, Name: a.prefs.Name(a.windowsName), Provider: rec.Provider, Code: rec.Code}
	return a.enterContext(ctx, req)
}
