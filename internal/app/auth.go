package app

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	"losute/pkg/tunnel"
)

type savedAuth struct {
	ClientID    string
	AccessToken string
	Expiry      time.Time `json:",omitzero"`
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

func (s fileAuthStore) Save(accessToken string, expiry time.Time) error {
	return storeJSON(s.file, savedAuth{
		ClientID:    tunnel.GitHubClientID,
		AccessToken: accessToken,
		Expiry:      expiry,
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
	if json.Unmarshal(data, &saved) != nil || saved.ClientID != tunnel.GitHubClientID || saved.AccessToken == "" {
		_ = os.Remove(file)
		return
	}
	if !saved.Expiry.IsZero() && !time.Now().Before(saved.Expiry) {
		_ = os.Remove(file)
		return
	}
	a.account.Restore(saved.AccessToken, saved.Expiry)
}
