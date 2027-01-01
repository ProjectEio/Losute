package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const (
	latest   = "https://github.com/ProjectEio/LosuteServer/releases/latest/download/LosuteApplication.zip"
	raw      = "https://raw.githubusercontent.com/ProjectEio/LosuteServer/main/LosuteApplication.zip"
	upstream = "https://github.com/ProjectEio/Losute/releases/download/v"
)

func redirect(req *http.Request, via []*http.Request) error {
	u := req.URL
	trusted := u.Host == via[0].URL.Host || u.Host == "github.com" || strings.HasSuffix(u.Host, ".githubusercontent.com")
	if len(via) > 5 || u.Scheme != "https" || u.User != nil || !trusted {
		return http.ErrUseLastResponse
	}
	return nil
}

func (c *Client) fetch(ctx context.Context, url string, limit int64, dst io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Losute-Updater")
	res, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK || res.ContentLength > limit {
		return errInvalid
	}
	n, err := io.Copy(dst, io.LimitReader(res.Body, limit+1))
	if err != nil {
		return err
	}
	if n > limit {
		return errInvalid
	}
	return nil
}

func (c *Client) transfer(ctx context.Context, url string, a asset, file *os.File) error {
	if err := file.Truncate(0); err != nil {
		return err
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return err
	}
	attempt, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	h := sha256.New()
	if err := c.fetch(attempt, url, a.Size, io.MultiWriter(file, h)); err != nil {
		return err
	}
	n, err := file.Seek(0, io.SeekCurrent)
	if err != nil {
		return err
	}
	if n != a.Size || !strings.EqualFold(hex.EncodeToString(h.Sum(nil)), a.SHA256) {
		return errInvalid
	}
	_, err = file.Seek(0, io.SeekStart)
	return err
}

// Download never exposes unverified bytes to the UI. The caller owns the temp file on success.
func (c *Client) Download(ctx context.Context, android bool) (*os.File, string, error) {
	c.mu.Lock()
	m := c.latest
	c.mu.Unlock()
	if m == nil || versionCode(m.Version) <= versionCode(Version) || !c.downloading.CompareAndSwap(false, true) {
		return nil, "", fmt.Errorf("当前没有可下载的更新或正在下载")
	}
	defer c.downloading.Store(false)
	name := windowsFile
	if android {
		name = androidFile
	}
	if err := os.MkdirAll(c.dir, 0700); err != nil {
		return nil, "", err
	}
	f, err := os.CreateTemp(c.dir, ".download-*")
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, 140*time.Second)
	defer cancel()
	target := upstream + m.Version + "/" + name
	for _, url := range c.ranked(ctx, m, target, m.Assets[name].Size) {
		if ctx.Err() != nil {
			break
		}
		if c.transfer(ctx, url, m.Assets[name], f) == nil {
			return f, name, nil
		}
	}
	f.Close()
	os.Remove(f.Name())
	return nil, "", fmt.Errorf("更新下载或校验失败，请稍后重试")
}
