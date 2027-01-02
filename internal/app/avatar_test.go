package app

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"image"
	"image/jpeg"
	"net/http/httptest"
	"strings"
	"testing"

	"losute/internal/app/settings"
	"losute/internal/profile"
)

func TestRejectedPhotoKeepsLiveBytes(t *testing.T) {
	before := []byte{4, 5, 6}
	a := app{prefs: settings.Preferences{Photo: before}}
	if err := a.saveSettings(httptest.NewRequest("POST", "/api/settings", strings.NewReader(`{"Photo":[1,2,3]}`))); err == nil {
		t.Fatal("accepted an invalid thumbnail")
	}
	if !bytes.Equal(a.prefs.Photo, []byte{4, 5, 6}) {
		t.Fatal("invalid edit mutated the prior thumbnail")
	}
}

func TestRoomAvatarPrivacy(t *testing.T) {
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 160, 160)), nil); err != nil {
		t.Fatal(err)
	}
	picture := profile.Thumbnail(&buf)
	if picture == nil {
		t.Fatal("missing fixture")
	}
	// Independent, local sessions exercise registration and the dashboard
	// without requiring a real account image or sending one off this machine.
	owner := app{ctx: t.Context(), prefs: settings.Preferences{LoopbackOnly: true}, avatar: picture}
	if err := owner.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(`{"Action":"host","Provider":"local","Name":"owner"}`))); err != nil {
		t.Fatal(err)
	}
	defer owner.room.Close()
	get := func(a *app, path string, allowed bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "http://localhost:8787/api/"+path, nil)
		if allowed {
			r.Header.Set("X-Losute", "session")
		}
		rec := httptest.NewRecorder()
		a.handler("session").ServeHTTP(rec, r)
		return rec
	}
	if get(&owner, "avatar/self", false).Code != 403 {
		t.Fatal("client header missing")
	}
	if get(&owner, "avatar/unknown", true).Code != 204 {
		t.Fatal("unknown peer returned a picture")
	}
	var shared, private string
	for _, hide := range []bool{false, true} {
		guest := app{ctx: t.Context(), prefs: settings.Preferences{LoopbackOnly: true, HideAvatar: hide}, avatar: picture}
		body := fmt.Sprintf(`{"Action":"join","Name":"guest","Code":%q}`, owner.room.Status().Code)
		if err := guest.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body))); err != nil {
			t.Fatal(err)
		}
		defer guest.room.Close()
		if hide {
			private = guest.room.Status().ID
		} else {
			shared = guest.room.Status().ID
		}
		id := owner.room.Status().ID
		found := false
		for _, p := range guest.room.Status().Peers {
			if p.ID == id {
				found = p.HasAvatar
			}
		}
		if !found {
			t.Fatal("remote avatar missing")
		}
		avatar := get(&guest, "avatar/"+id, true)
		if avatar.Code != 200 || avatar.Header().Get("Content-Type") != "image/jpeg" || avatar.Header().Get("Cache-Control") != "no-store" || !bytes.Equal(avatar.Body.Bytes(), picture) {
			t.Fatal("invalid avatar response")
		}
		if (get(&guest, "avatar/self", true).Code == 204) != hide {
			t.Fatal("visibility mismatch")
		}
		state := get(&guest, "state", true)
		if state.Code != 200 || strings.Contains(state.Body.String(), base64.StdEncoding.EncodeToString(picture)) {
			t.Fatal("state included avatar bytes")
		}
		if hide && len(guest.room.PeerAvatar("self")) > 0 {
			t.Fatal("opt-out leaked avatar")
		}
	}
	observer := app{ctx: t.Context(), prefs: settings.Preferences{LoopbackOnly: true}}
	body := fmt.Sprintf(`{"Action":"join","Name":"observer","Code":%q}`, owner.room.Status().Code)
	if err := observer.roomAction(httptest.NewRequest("POST", "/api/room", strings.NewReader(body))); err != nil {
		t.Fatal(err)
	}
	defer observer.room.Close()
	if len(observer.room.Status().Peers) != 3 || get(&observer, "avatar/"+shared, true).Code != 200 || get(&observer, "avatar/"+private, true).Code != 204 {
		t.Fatal("observer saw the wrong avatars")
	}
}
