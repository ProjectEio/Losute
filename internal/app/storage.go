package app

import (
	"encoding/json"
	"os"
	"path/filepath"
)

// Write the replacement next to its destination so a failed save keeps the
// previous JSON intact. CreateTemp gives the file private permissions.
func storeJSON(file string, value any) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".losute-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err = json.NewEncoder(f).Encode(value); err != nil {
		f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), file)
}
