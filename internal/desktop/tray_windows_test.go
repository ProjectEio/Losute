package desktop

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/lxn/win"
)

// Opt in on an interactive desktop. Do not send messages to an existing
// instance. The opener is a test callback and never starts a browser.
func TestDesktopLifecycle(t *testing.T) {
	if os.Getenv("LOSUTE_TRAY_TEST") != "1" {
		t.Skip("requires interactive Explorer")
	}
	if win.FindWindow(wide(className), nil) != 0 {
		t.Skip("a live tray already owns the window")
	}
	release, first, err := Claim()
	if err != nil || !first {
		t.Fatal(first, err)
	}
	defer release()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	opened := make(chan string, 3)
	done := make(chan error, 1)
	go func() { done <- serveTray(ctx, false, func(page string) { opened <- page }) }()
	wait := func() {
		t.Helper()
		select {
		case page := <-opened:
			if page != "room" {
				t.Fatal(page)
			}
		case err := <-done:
			t.Fatal("tray stopped early", err)
		case <-time.After(5 * time.Second):
			t.Fatal("no activation")
		}
	}
	closeSecond, second, err := Claim()
	if err != nil || second || closeSecond != nil {
		t.Fatal(second, err)
	}
	wait()
	hwnd := win.FindWindow(wide(className), nil)
	if hwnd == 0 {
		t.Fatal("no tray window")
	}
	time.Sleep(450 * time.Millisecond)
	win.PostMessage(hwnd, notify, 1, win.WM_LBUTTONUP)
	wait()
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second * 4):
		t.Fatal("tray shutdown stuck")
	}
	if win.FindWindow(wide(className), nil) != 0 {
		t.Fatal("tray window leaked")
	}
}

func TestCopyUTF16KeepsWholeCharacters(t *testing.T) {
	var short [3]uint16
	copyUTF16(short[:], "A😀B")
	if short != [3]uint16{'A', 0, 0} {
		t.Fatalf("split surrogate pair: %x", short)
	}
	var exact [4]uint16
	copyUTF16(exact[:], "A😀B")
	if exact != [4]uint16{'A', 0xd83d, 0xde00, 0} {
		t.Fatalf("truncated complete pair: %x", exact)
	}
}
