package app

import (
	"errors"
	"strings"

	"github.com/ProjectEio/LosuteServer/channel"

	"losute/internal/desktop"
	"losute/internal/direct"
)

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
