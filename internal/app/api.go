package app

import (
	"crypto/subtle"
	"net"
	"net/http"
	"strings"

	"losute/web"
)

func (a *app) handler(clientKey string) http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /", web.Handler())
	mux.HandleFunc("GET /api/state", a.state)
	mux.HandleFunc("GET /api/avatar/{id}", a.avatarImage)
	if a.updates != nil {
		mux.HandleFunc("POST /api/update/download", a.downloadUpdate)
		mux.HandleFunc("POST /api/update/check", func(w http.ResponseWriter, _ *http.Request) {
			a.updates.Check(a.ctx)
			w.WriteHeader(http.StatusNoContent)
		})
	}
	for path, action := range map[string]func(*http.Request) error{
		"room": a.roomAction, "settings": a.saveSettings,
		"login": a.loginAction,
		"logout": func(r *http.Request) error {
			a.account.Logout()
			return nil
		},
		"quit": func(r *http.Request) error {
			a.quit()
			return nil
		},
	} {
		mux.HandleFunc("POST /api/"+path, func(w http.ResponseWriter, r *http.Request) {
			if err := action(r); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host != "127.0.0.1" && host != "localhost" {
			s := a.currentRoom()
			if s == nil || !s.MappedAddress(host) {
				http.Error(w, "invalid dashboard host", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' blob: data:; style-src 'self' 'unsafe-inline'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		if strings.HasPrefix(r.URL.Path, "/api/") && !allowAPIRequest(w, r, clientKey) {
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func allowAPIRequest(w http.ResponseWriter, r *http.Request, clientKey string) bool {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Losute")), []byte(clientKey)) != 1 {
		http.Error(w, "会话已失效，请重新打开 Losute", http.StatusForbidden)
		return false
	}
	if r.Method == http.MethodPost {
		if !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			http.Error(w, "expected JSON", http.StatusUnsupportedMediaType)
			return false
		}
		limit := int64(8192)
		if r.URL.Path == "/api/settings" {
			limit = 64 << 10
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	return true
}
