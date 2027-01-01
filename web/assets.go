package web

import (
	"embed"
	"io/fs"
	"net/http"
)

//go:embed build/*
var bundle embed.FS

func Handler() http.Handler {
	if _, err := bundle.Open("build/ui/index.html"); err != nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "Build the UI first: cd web && npm ci && npm run build", http.StatusServiceUnavailable)
		})
	}
	sub, _ := fs.Sub(bundle, "build/ui")
	return http.FileServer(http.FS(sub))
}
