// Losute is a single-process Windows tray application.
//
//go:generate go run icon.go
//go:generate go run github.com/akavel/rsrc@v0.10.2 -arch amd64 -manifest losute.manifest -ico losute.ico -o icon_windows_amd64.syso
package main

import (
	"losute/internal/app"
	"losute/internal/desktop"
)

func main() {
	if err := app.Run(); err != nil {
		desktop.Alert(err)
	}
}
