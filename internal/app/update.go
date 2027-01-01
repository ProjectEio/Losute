package app

import (
	"io"
	"net/http"
	"os"
	"path/filepath"
)

// CheckUpdates is called by the two platform entry points, never by the test dashboard.
func (d *Dashboard) CheckUpdates() {
	d.a.updates.Check(d.a.ctx)
}

func (a *app) downloadUpdate(w http.ResponseWriter, r *http.Request) {
	file, name, err := a.updates.Download(r.Context(), a.mobile != nil)
	if err != nil {
		http.Error(w, "更新下载或校验失败，请重试", http.StatusBadGateway)
		return
	}
	defer os.Remove(file.Name())
	if a.mobile != nil {
		// The Android document picker exports only this verified, app-private file.
		path := filepath.Join(filepath.Dir(a.configFile), name)
		if file.Close() != nil || os.Rename(file.Name(), path) != nil {
			http.Error(w, "无法保存更新", http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		return
	}
	defer file.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
	if stat, e := file.Stat(); e == nil {
		http.ServeContent(w, r, name, stat.ModTime(), file)
		return
	}
	_, _ = io.Copy(w, file)
}
