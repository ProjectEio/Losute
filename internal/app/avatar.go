package app

import (
	"net/http"

	"losute/internal/desktop"
)

func (a *app) systemAvatar() []byte {
	a.windowsAvatarOnce.Do(func() { a.windowsAvatar = desktop.Avatar() })
	return a.windowsAvatar
}

func (a *app) avatarImage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var picture []byte
	if id == "windows" {
		picture = a.systemAvatar()
	} else {
		a.mu.Lock()
		session := a.room
		if id == "self" {
			picture = a.avatar
		}
		a.mu.Unlock()
		// While in a room, /api/avatar/self reflects what is shared with the room
		// (respecting HideAvatar). Outside a room, show the local profile avatar.
		if session != nil {
			picture = session.PeerAvatar(id)
		}
	}
	if len(picture) == 0 {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "image/jpeg")
	_, _ = w.Write(picture)
}
