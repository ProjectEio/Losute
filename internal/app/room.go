package app

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/ProjectEio/LosuteServer/channel"
	"net/http"
	"strings"
	"time"

	"losute/internal/desktop"
	"losute/internal/direct"
	"losute/internal/loopback"
	"losute/internal/profile"
	"losute/pkg/tunnel"
)

type roomRequest struct {
	Action, Name, Text, Code, PeerID, Server string
	ListenPort, TargetPort                   uint16
	Protocol                                 string
	Provider                                 tunnel.Provider
}

func validProvider(provider tunnel.Provider, loopback bool) bool {
	if loopback {
		return provider == tunnel.ProviderLocal
	}
	return provider.Public()
}

func (a *app) roomAction(r *http.Request) error {
	var req roomRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return errors.New("无效的组网参数，请刷新后再试")
	}
	a.actions.Lock()
	defer a.actions.Unlock()
	if a.ctx.Err() != nil {
		return errors.New("服务正在退出")
	}
	if (req.Action == "host" || req.Action == "invite") && !validProvider(req.Provider, a.prefs.LoopbackOnly) {
		return errors.New("请选择可用的邀请方式")
	}
	room := a.currentRoom()
	if room == nil {
		switch req.Action {
		case "reconnect":
			return a.reconnect(req.Name)
		case "forget":
			return a.forgetRecent()
		default:
			return a.enter(req)
		}
	}
	switch req.Action {
	case "open_port", "close_port":
		if a.mobile == nil {
			return errors.New("仅 Android 支持局域网端口映射")
		}
		if req.Action == "close_port" {
			return room.ClosePort(req.PeerID, req.ListenPort)
		}
		return room.OpenPort(loopback.Share{PeerID: req.PeerID, ListenPort: req.ListenPort, TargetPort: req.TargetPort, Protocol: req.Protocol})
	case "send":
		return room.SendMessage(req.PeerID, req.Text)
	case "invite":
		if err := room.Switch(req.Provider); err != nil {
			return err
		}
		a.updateRecentProvider(req.Provider)
		return nil
	case "close_invite":
		room.CloseInvite()
		return nil
	case "reconnect":
		room.Reconnect()
		return nil
	case "leave":
		a.leave()
		return nil
	default:
		return errors.New("请先离开当前网络")
	}
}

// Caller holds actions. Do not hold mu while waiting on ICE or the VPN.
func (a *app) leave() {
	room := a.room
	a.deactivateRecent()
	if room != nil {
		room.Close()
		if a.mobile != nil {
			a.mobile.Release()
		}
	}
}

func (a *app) enter(req roomRequest) error {
	if req.Action != "host" && req.Action != "join" {
		return errors.New("请先创建或加入网络")
	}
	opts := a.prefs.options()
	opts.Name = req.Name
	opts.Identity = a.identity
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
	ctx, cancel := context.WithCancel(a.ctx)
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
	a.publishRoom(room, req.savedSession(room))
	joined = true
	return nil
}

func (a *app) prepareAccess(opts *direct.Options) error {
	notify := desktop.Notify
	if a.mobile != nil {
		if err := a.mobile.Prepare(opts.Access == direct.System); err != nil {
			return err
		}
		opts.OpenDevice = a.mobile.OpenVPN
		opts.NetworkSource = a.mobile.NetworkSource
		notify = a.mobile.Notify
	}
	if notify != nil {
		opts.OnPeerEvent = func(joined bool, name, ip string) {
			title := "成员离开"
			if joined {
				title = "成员加入"
			}
			body := name
			if ip != "" {
				body = name + " · " + ip
			}
			notify(title, body)
		}
	}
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

func (a *app) inviteOptions(req roomRequest, opts *direct.Options) error {
	if a.updates != nil {
		opts.Servers = a.updates.Servers()
	}
	if req.Action == "host" {
		opts.Reopen = strings.TrimSpace(req.Code)
		if req.Server != "" && opts.Reopen == "" {
			matched := false
			for _, node := range opts.Servers {
				if node.ID == req.Server {
					opts.Servers = []channel.Server{node}
					matched = true
					break
				}
			}
			if !matched {
				return errors.New("服务器已不在受信任的目录中")
			}
		}
		if opts.Reopen != "" {
			if _, err := direct.ParseInvitation(opts.Reopen, opts.LoopbackOnly, opts.Servers...); err != nil {
				return err
			}
		}
	}
	return nil
}
