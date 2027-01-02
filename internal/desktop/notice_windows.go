package desktop

import (
	"sync"
	"unsafe"

	"github.com/lxn/win"
	"golang.org/x/sys/windows"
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
