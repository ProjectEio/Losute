// Package app coordinates a local dashboard and at most one room.
package app

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"losute/internal/app/settings"
	"losute/internal/desktop"
	"losute/internal/network/inventory"
	"losute/internal/profile"
	"losute/internal/update"
	"losute/internal/vnet"
)

func listenDashboard(port int) (net.Listener, error) {
	ln, err := net.Listen("tcp4", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if err == nil {
		return ln, nil
	}
	return net.Listen("tcp4", "127.0.0.1:0")
}

func Run() error {
	release, first, err := desktop.Claim()
	if err != nil || !first {
		return err
	}
	defer release()
	desktop.UseSystemProxy()
	dir, err := os.UserConfigDir()
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	d, err := Start(ctx, dir, desktop.DisplayName(), nil)
	if err != nil {
		return err
	}
	d.CheckUpdates()
	silent := len(os.Args) == 2 && os.Args[1] == "--autostart"
	err = desktop.Run(d.a.ctx, d.base, d.key, d.autoOpen && !silent)
	d.a.quit()
	return errors.Join(err, d.Wait())
}

// Mobile hooks execute on Go worker threads. Prepare requests any necessary
// OS permission and foreground service before the room opens a device.
type Mobile struct {
	NetworkSource inventory.Source
	Prepare       func(vpn bool) error
	OpenVPN       func(context.Context, vnet.Endpoint, int) (vnet.Device, error)
	Release       func()
	Notify        func(title, body string)
}

type Dashboard struct {
	a         *app
	base, key string
	autoOpen  bool
	stopped   chan struct{}
	err       error
}

func (d *Dashboard) URL() string { return d.base + "/#room?" + d.key }
func (d *Dashboard) Wait() error { <-d.stopped; return d.err }
func (d *Dashboard) Disconnect() {
	a := d.a
	a.interruptRecovery("leave")
	a.mu.Lock()
	if a.cancelRoom != nil {
		a.cancelRoom()
	}
	a.mu.Unlock()
	a.actions.Lock()
	defer a.actions.Unlock()
	a.leave()
}

func (d *Dashboard) NetworkChanged() {
	if room := d.a.currentRoom(); room != nil {
		room.NetworkChanged()
	}
}

func Start(parent context.Context, dir, displayName string, mobile *Mobile) (*Dashboard, error) {
	file := filepath.Join(dir, "Losute", "settings.json")
	prefs, warning := settings.Load(file)
	port := prefs.Port
	if mobile != nil {
		port = 0
	}
	ln, err := listenDashboard(port)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	a := &app{ctx: ctx, quit: cancel, prefs: prefs, configFile: file, settingsWarning: warning,
		mobile: mobile, recent: loadRecent(file, prefs.LoopbackOnly)}
	a.updates = update.New(filepath.Dir(file))
	a.avatar = prefs.Picture(a.systemAvatar)
	name := []rune(strings.TrimSpace(displayName))
	if display := string(name[:min(len(name), profile.MaxName)]); profile.ValidName(display) {
		a.windowsName = display
	}
	rand.Read(a.identity[:])
	d := &Dashboard{a: a, base: "http://" + ln.Addr().String(), key: rand.Text(), autoOpen: prefs.AutoOpen, stopped: make(chan struct{})}
	server := &http.Server{Handler: a.handler(d.key), ReadTimeout: 6 * time.Second, WriteTimeout: 3 * time.Minute, IdleTimeout: 30 * time.Second, BaseContext: func(net.Listener) context.Context { return ctx }}
	a.resumeOnStart()
	served := make(chan error, 1)
	go func() { served <- server.Serve(ln); cancel() }()
	go func() {
		defer close(d.stopped)
		<-ctx.Done()
		a.actions.Lock()
		a.closeRoom()
		a.actions.Unlock()
		shutdown, done := context.WithTimeout(context.Background(), 3*time.Second)
		defer done()
		if server.Shutdown(shutdown) != nil {
			_ = server.Close()
		}
		if err := <-served; !errors.Is(err, http.ErrServerClosed) {
			d.err = err
		}
	}()
	return d, nil
}
