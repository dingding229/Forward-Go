// Package origin fetches bounded artifacts from fixed HTTPS origins.
package origin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"
)

var ErrNotFound = errors.New("上游文件不存在")

type Allowed func(*url.URL) bool

func HTTPS(u *url.URL) bool {
	return u.Scheme == "https" && u.User == nil && (u.Port() == "" || u.Port() == "443") && u.Fragment == ""
}

func Client(allow Allowed) *http.Client {
	return &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) >= 4 || !HTTPS(r.URL) || !allow(r.URL) {
			return errors.New("拒绝非预期下载重定向")
		}
		return nil
	}}
}

func Open(ctx context.Context, c *http.Client, raw string, limit int64) (*http.Response, error) {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, err
	}
	if !HTTPS(r.URL) {
		return nil, errors.New("更新仅支持 HTTPS")
	}
	r.Header.Set("User-Agent", "Forward-Go-Updater")
	r.Header.Set("Accept-Encoding", "identity")
	res, err := c.Do(r)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, fmt.Errorf("无法连接上游 %s", r.URL.Hostname()) // never expose redirect/proxy credentials
	}
	if res.StatusCode != http.StatusOK || res.ContentLength > limit {
		res.Body.Close()
		if res.StatusCode == http.StatusNotFound {
			return nil, ErrNotFound
		}
		if res.ContentLength > limit {
			return nil, errors.New("下载文件过大")
		}
		return nil, fmt.Errorf("上游 %s 返回 HTTP %d", r.URL.Hostname(), res.StatusCode)
	}
	return res, nil
}

func Read(ctx context.Context, c *http.Client, raw string, limit int64) ([]byte, error) {
	res, err := Open(ctx, c, raw, limit)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return Bounded(res.Body, limit)
}

func Bounded(r io.Reader, max int64) ([]byte, error) {
	b, err := io.ReadAll(io.LimitReader(r, max+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > max {
		return nil, errors.New("文件大小超限")
	}
	return b, nil
}
