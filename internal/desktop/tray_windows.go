// Package desktop owns the per-session Windows tray and the browser launcher.
package desktop

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
)

const (
	notify     = win.WM_APP + 34
	activate   = win.WM_APP + 35
	peerNotify = win.WM_APP + 36
	className  = "Losute.Tray.1"
)

type trayNotice struct{ title, body string }

var trayNoticeState struct {
	mu      sync.Mutex
	hwnd    win.HWND
	pending []trayNotice
}

// Notify shows a Windows system notification via the Losute tray icon.
func Notify(title, body string) {
	trayNoticeState.mu.Lock()
	hwnd := trayNoticeState.hwnd
	if hwnd != 0 {
		trayNoticeState.pending = append(trayNoticeState.pending, trayNotice{title: title, body: body})
	}
	trayNoticeState.mu.Unlock()
	if hwnd != 0 {
		win.PostMessage(hwnd, peerNotify, 0, 0)
	}
}

func copyUTF16(dst []uint16, text string) {
	v, _ := windows.UTF16FromString(text)
	if len(v) > len(dst) {
		v = v[:len(dst)]
		v[len(v)-1] = 0
		// Leave a complete UTF-16 string even when an emoji crosses the limit.
		if n := len(v); n >= 2 && v[n-2] >= 0xd800 && v[n-2] <= 0xdbff {
			v[n-2] = 0
		}
	}
	copy(dst, v)
}

func wide(s string) *uint16 {
	v, _ := windows.UTF16PtrFromString(s)
	return v
}

// Reopening the app activates its existing, possibly non-default port.
// The second process never probes unrelated software on the preferred port.
func Claim() (func(), bool, error) {
	handle, err := windows.CreateMutex(nil, false, wide("Local\\Losute.Desktop.1"))
	if err == nil {
		return func() { _ = windows.CloseHandle(handle) }, true, nil
	}
	if !errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
		return nil, false, err
	}
	_ = windows.CloseHandle(handle)
	for range 60 {
		if hwnd := win.FindWindow(wide(className), nil); hwnd != 0 {
			if win.PostMessage(hwnd, activate, 0, 0) != 0 {
				return nil, false, nil
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, false, errors.New("应用已在运行，请从通知区域打开 Losute")
}

func Alert(err error) {
	win.MessageBox(0, wide(err.Error()), wide("Losute"), win.MB_OK|win.MB_ICONERROR)
}

func Run(ctx context.Context, base, clientKey string, autoOpen bool) error {
	return serveTray(ctx, autoOpen, func(page string) {
		// The browser removes the key from the fragment before its first API call.
		url := base + "/#" + page + "?" + clientKey
		if err := windows.ShellExecute(0, nil, wide(url), nil, nil, windows.SW_SHOWNORMAL); err != nil {
			Alert(errors.New("无法打开默认浏览器，请访问 " + url))
		}
	})
}

func menu(hwnd win.HWND) uint32 {
	popup := win.CreatePopupMenu()
	if popup == 0 {
		return 0
	}
	defer win.DestroyMenu(popup)
	for i, title := range []string{"打开 Losute", "设置", "", "退出 Losute"} {
		item := win.MENUITEMINFO{CbSize: uint32(unsafe.Sizeof(win.MENUITEMINFO{}))}
		if title == "" {
			item.FMask = win.MIIM_FTYPE
			item.FType = win.MFT_SEPARATOR
		} else {
			item.FMask = win.MIIM_STRING | win.MIIM_ID
			item.WID = uint32(i + 1)
			item.DwTypeData = wide(title)
		}
		win.InsertMenuItem(popup, uint32(i), true, &item)
	}
	win.SetMenuDefaultItem(popup, 1, false)
	var p win.POINT
	win.GetCursorPos(&p)
	win.SetForegroundWindow(hwnd)
	choice := win.TrackPopupMenu(popup, win.TPM_RETURNCMD|win.TPM_RIGHTBUTTON, p.X, p.Y, 0, hwnd, nil)
	win.PostMessage(hwnd, win.WM_NULL, 0, 0)
	return choice
}

// rsrc assigns resource 1 to the elevation manifest, then 2 to the icon group.
const trayGroup = 2

func trayIcon(instance win.HINSTANCE) win.HICON {
	load := windows.NewLazySystemDLL("user32.dll").NewProc("LoadImageW")
	w, h := win.GetSystemMetrics(win.SM_CXSMICON), win.GetSystemMetrics(win.SM_CYSMICON)
	icon, _, _ := load.Call(uintptr(instance), trayGroup, win.IMAGE_ICON, uintptr(w), uintptr(h), 0)
	return win.HICON(icon)
}

// All callbacks run on the window's locked OS thread.
type trayWindow struct {
	icon       *win.NOTIFYICONDATA
	restored   uint32
	lastLaunch time.Time
	open       func(string)
}

func (t *trayWindow) launch(page string) {
	if time.Since(t.lastLaunch) < 400*time.Millisecond {
		return
	}
	t.lastLaunch = time.Now()
	go t.open(page)
}

func (t *trayWindow) click(hwnd win.HWND, l uintptr) {
	switch uint32(l) {
	case win.WM_LBUTTONUP, win.NIN_KEYSELECT, win.NIN_BALLOONUSERCLICK:
		t.launch("room")
	case win.WM_RBUTTONUP, win.WM_CONTEXTMENU:
		switch menu(hwnd) {
		case 1:
			t.launch("room")
		case 2:
			t.launch("settings")
		case 4:
			win.PostMessage(hwnd, win.WM_CLOSE, 0, 0)
		}
	}
}

func showPending(hwnd win.HWND, uid uint32) {
	trayNoticeState.mu.Lock()
	batch := trayNoticeState.pending
	trayNoticeState.pending = nil
	trayNoticeState.mu.Unlock()
	for _, n := range batch {
		info := win.NOTIFYICONDATA{
			HWnd:        hwnd,
			UID:         uid,
			UFlags:      win.NIF_INFO,
			DwInfoFlags: win.NIIF_USER | win.NIIF_RESPECT_QUIET_TIME,
		}
		info.CbSize = uint32(unsafe.Sizeof(info))
		copyUTF16(info.SzInfoTitle[:], n.title)
		copyUTF16(info.SzInfo[:], n.body)
		win.Shell_NotifyIcon(win.NIM_MODIFY, &info)
	}
}

func (t *trayWindow) dispatch(hwnd win.HWND, msg uint32, w, l uintptr) uintptr {
	switch msg {
	case notify:
		t.click(hwnd, l)
	case activate:
		t.launch("room")
	case peerNotify:
		showPending(hwnd, t.icon.UID)
	case t.restored:
		if t.restored != 0 && t.icon.HWnd != 0 {
			win.Shell_NotifyIcon(win.NIM_ADD, t.icon)
		}
	case win.WM_CLOSE:
		win.DestroyWindow(hwnd)
	case win.WM_ENDSESSION:
		if w != 0 {
			win.DestroyWindow(hwnd)
		}
	case win.WM_DESTROY:
		win.Shell_NotifyIcon(win.NIM_DELETE, t.icon)
		win.PostQuitMessage(0)
	default:
		return win.DefWindowProc(hwnd, msg, w, l)
	}
	return 0
}

func serveTray(ctx context.Context, autoOpen bool, open func(string)) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	instance := win.GetModuleHandle(nil)
	restored := win.RegisterWindowMessage(wide("TaskbarCreated"))
	icon := trayIcon(instance)
	if icon != 0 {
		defer win.DestroyIcon(icon)
	}
	tray := win.NOTIFYICONDATA{UID: 1, UFlags: win.NIF_MESSAGE | win.NIF_ICON | win.NIF_TIP, UCallbackMessage: notify, HIcon: icon}
	tray.CbSize = uint32(unsafe.Sizeof(tray))
	copy(tray.SzTip[:], windows.StringToUTF16("Losute"))
	window := trayWindow{icon: &tray, restored: restored, open: open}
	cls := win.WNDCLASSEX{HInstance: instance, LpszClassName: wide(className), LpfnWndProc: windows.NewCallback(window.dispatch)}
	cls.CbSize = uint32(unsafe.Sizeof(cls))
	if win.RegisterClassEx(&cls) == 0 {
		return errors.New("托盘窗口注册失败")
	}
	defer win.UnregisterClass(cls.LpszClassName)
	hwnd := win.CreateWindowEx(win.WS_EX_TOOLWINDOW, cls.LpszClassName, wide("Losute"), 0, 0, 0, 0, 0, 0, 0, instance, nil)
	if hwnd == 0 {
		return errors.New("托盘窗口创建失败")
	}
	tray.HWnd = hwnd
	if !win.Shell_NotifyIcon(win.NIM_ADD, &tray) {
		win.DestroyWindow(hwnd)
		return errors.New("无法在 Windows 通知区域添加 Losute")
	}
	trayNoticeState.mu.Lock()
	trayNoticeState.hwnd = hwnd
	trayNoticeState.mu.Unlock()
	defer func() {
		trayNoticeState.mu.Lock()
		if trayNoticeState.hwnd == hwnd {
			trayNoticeState.hwnd = 0
			trayNoticeState.pending = nil
		}
		trayNoticeState.mu.Unlock()
	}()
	stop := context.AfterFunc(ctx, func() { win.PostMessage(hwnd, win.WM_CLOSE, 0, 0) })
	defer stop()
	if autoOpen {
		window.launch("room")
	}
	var msg win.MSG
	for {
		switch win.GetMessage(&msg, 0, 0, 0) {
		case -1:
			return errors.New("托盘消息读取失败")
		case 0:
			return nil
		}
		win.TranslateMessage(&msg)
		win.DispatchMessage(&msg)
	}
}
