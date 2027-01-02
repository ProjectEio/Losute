package app

import (
	"encoding/json"
	"errors"
	"net/http"

	"losute/internal/loopback"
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
	a.interruptRecovery(req.Action)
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
		case "leave":
			a.deactivateRecent()
			return nil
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
