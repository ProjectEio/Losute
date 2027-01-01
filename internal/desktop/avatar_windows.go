package desktop

import (
	"os"
	"os/user"
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"losute/internal/profile"
)

func DisplayName() string {
	var buffer [256]uint16
	n := uint32(len(buffer))
	if windows.GetUserNameEx(windows.NameDisplay, &buffer[0], &n) == nil {
		if name := strings.TrimSpace(windows.UTF16ToString(buffer[:])); name != "" {
			return name
		}
	}
	if u, err := user.Current(); err == nil {
		if name := strings.TrimSpace(u.Name); name != "" {
			return name
		}
		return filepath.Base(u.Username)
	}
	return ""
}

// Avatar only reads rendered pictures from the signed-in user's local
// AccountPictures directory. Neither the SID nor registry paths leave here.
func Avatar() []byte {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil
	}
	sid := user.User.Sid.String()
	key, err := registry.OpenKey(registry.LOCAL_MACHINE, `SOFTWARE\Microsoft\Windows\CurrentVersion\AccountPicture\Users\`+sid, registry.QUERY_VALUE)
	if err != nil {
		return nil
	}
	defer func() { _ = key.Close() }()
	public, err := windows.KnownFolderPath(windows.FOLDERID_Public, 0)
	if err != nil {
		return nil
	}
	dir := filepath.Join(public, "AccountPictures", sid)
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	for _, k := range []string{"Image192", "Image96", "Image240", "Image200", "Image448", "Image64", "Image48", "Image40", "Image32"} {
		path, _, err := key.GetStringValue(k)
		if err != nil {
			continue
		}
		name, err := filepath.Rel(dir, path)
		if err != nil || !filepath.IsLocal(name) || filepath.Base(name) != name {
			continue
		}
		f, err := root.Open(name)
		if err != nil {
			continue
		}
		picture := profile.Thumbnail(f)
		f.Close()
		if picture != nil {
			return picture
		}
	}
	return nil
}
