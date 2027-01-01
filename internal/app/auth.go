package app

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"losute/pkg/tunnel"
)

type savedAuth struct {
	Provider     tunnel.AuthProvider `json:",omitempty"`
	ClientID     string
	AccessToken  string
	RefreshToken string    `json:",omitempty"`
	Expiry       time.Time `json:",omitzero"`
}

type loginRequest struct {
	Provider tunnel.AuthProvider
}

func (a *app) loginAction(r *http.Request) error {
	var req loginRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil && !errors.Is(err, io.EOF) {
		return errors.New("无效的登录参数，请刷新后再试")
	}
	if req.Provider == "" {
		req.Provider = tunnel.AuthMicrosoft
	}
	return a.account.Login(a.ctx, req.Provider)
}

func authFile(configFile string) string {
	if configFile == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(configFile), "auth.json")
}

type fileAuthStore struct {
	file string
}

func (s fileAuthStore) Save(token tunnel.SavedToken) error {
	return storeJSON(s.file, savedAuth{
		Provider:     token.Provider,
		ClientID:     token.Provider.ClientID(),
		AccessToken:  token.AccessToken,
		RefreshToken: token.RefreshToken,
		Expiry:       token.Expiry,
	})
}

func (s fileAuthStore) Clear() error {
	err := os.Remove(s.file)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (a *app) initAuth() {
	file := authFile(a.configFile)
	if file == "" {
		return
	}
	a.account.SetStore(fileAuthStore{file: file})
	data, err := os.ReadFile(file)
	if err != nil {
		return
	}
	var saved savedAuth
	if json.Unmarshal(data, &saved) != nil || saved.AccessToken == "" {
		_ = os.Remove(file)
		return
	}
	// Migrate legacy GitHub-only auth.json files that omitted Provider.
	if saved.Provider == "" && saved.ClientID == tunnel.GitHubClientID {
		saved.Provider = tunnel.AuthGitHub
	}
	if !saved.Provider.Valid() || saved.ClientID != saved.Provider.ClientID() {
		_ = os.Remove(file)
		return
	}
	if !saved.Expiry.IsZero() && !time.Now().Before(saved.Expiry) && saved.RefreshToken == "" {
		_ = os.Remove(file)
		return
	}
	a.account.Restore(tunnel.SavedToken{
		Provider:     saved.Provider,
		AccessToken:  saved.AccessToken,
		RefreshToken: saved.RefreshToken,
		Expiry:       saved.Expiry,
	})
}
