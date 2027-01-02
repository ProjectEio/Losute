package app

import (
	"context"
	"errors"
	"strings"
	"time"

	"losute/internal/direct"
	"losute/internal/profile"
)

// Caller holds actions. Do not hold mu while waiting on ICE or the VPN.
func (a *app) leave() {
	room := a.room
	a.deactivateRecent()
	a.releaseRoom(room)
}

// Shutting down Losute keeps the active record for the next launch.
func (a *app) closeRoom() {
	room := a.room
	a.publishRoom(nil, a.recent)
	a.releaseRoom(room)
}

func (a *app) releaseRoom(room *direct.Session) {
	if room != nil {
		room.Close()
		if a.mobile != nil {
			a.mobile.Release()
		}
	}
}

func (a *app) enter(req roomRequest) error {
	return a.enterContext(a.ctx, req)
}

func (a *app) enterContext(parent context.Context, req roomRequest) error {
	if req.Action != "host" && req.Action != "join" {
		return errors.New("请先创建或加入网络")
	}
	opts := roomOptions(a.prefs)
	opts.Name = req.Name
	opts.Identity = a.roomIdentity(req.Code)
	if err := a.inviteOptions(req, &opts); err != nil {
		return err
	}
	if !a.prefs.HideAvatar {
		opts.Avatar = a.avatar
	}
	if !profile.ValidName(opts.Name) {
		return errors.New("昵称需 1 到 24 个字符")
	}
	var invitation direct.Invitation
	var err error
	if req.Action == "join" {
		invitation, err = direct.ParseInvitation(req.Code, opts.LoopbackOnly, opts.Servers...)
		if err != nil {
			return err
		}
	}
	ctx, cancel := context.WithCancel(parent)
	a.mu.Lock()
	a.cancelRoom = cancel
	a.mu.Unlock()
	joined := false
	defer func() {
		if !joined {
			cancel()
			a.mu.Lock()
			a.cancelRoom = nil
			a.mu.Unlock()
			if a.mobile != nil {
				a.mobile.Release()
			}
		}
	}()
	if err := a.prepareAccess(&opts); err != nil {
		return err
	}
	var room *direct.Session
	if req.Action == "host" {
		room, err = direct.Host(ctx, opts, req.Provider)
	} else {
		room, err = invitation.Join(ctx, opts)
	}
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		room.Close()
		return err
	}
	saved := req.savedSession(room)
	saved.Identity = opts.Identity
	a.publishRoom(room, saved)
	joined = true
	return nil
}

func (req roomRequest) savedSession(room *direct.Session) *savedSession {
	status := room.Status()
	rec := savedSession{RecentSession: RecentSession{
		Action:    req.Action,
		Subnet:    status.LAN.Subnet,
		Access:    status.Access,
		Active:    true,
		UpdatedAt: time.Now().UnixMilli(),
	}}
	if req.Action == "host" {
		rec.Provider = req.Provider
		if req.Provider.Public() {
			rec.Code = room.RecoveryCode()
		}
	} else {
		rec.Code = strings.TrimSpace(req.Code)
	}
	return &rec
}

func (a *app) roomIdentity(code string) [32]byte {
	if saved := a.recent; saved != nil && saved.Code != "" && saved.Code == strings.TrimSpace(code) && saved.Identity != [32]byte{} {
		return saved.Identity
	}
	return a.identity
}
