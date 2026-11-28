package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"forward-go/internal/proto"
	"forward-go/internal/seal"
)

type updateMark struct {
	Phase, Target string
	Started       int64
	Attempts      int
}
type updateFiles struct{ dir, agent, core string }
type stagedUpdate struct {
	dir         string
	job         proto.Upgrade
	agent, core []byte
	coreOnly    bool
	err         error
}

func updatePaths(dir, core string) (updateFiles, error) {
	exe, err := os.Executable()
	if err != nil {
		return updateFiles{}, err
	}
	exe = strings.TrimSuffix(exe, ".bak")
	return updateFiles{filepath.Join(dir, "update"), exe, core}, nil
}
func Recovery() error {
	files, err := updatePaths(getEnv("DATA_DIR", "/var/lib/fwd-agent"), getEnv("CORE_BIN", "/usr/local/bin/fwd-core"))
	if err != nil {
		return err
	}
	return files.recover(time.Now())
}
func (p updateFiles) marker() string { return filepath.Join(p.dir, "transaction.json") }
func (p updateFiles) read() (m updateMark, err error) {
	b, err := os.ReadFile(p.marker())
	if err != nil {
		return m, err
	}
	err = json.Unmarshal(b, &m)
	return
}
func (p updateFiles) save(m updateMark) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return atomicFile(p.marker(), b)
}
func installExecutable(name string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(name), ".replace-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(0755); err != nil {
		return err
	}
	if n, err := f.Write(data); err != nil || n != len(data) {
		if err != nil {
			return err
		}
		return io.ErrShortWrite
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(f.Name(), name); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(name))
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
func (p updateFiles) clear() {
	_ = os.Remove(p.marker())
	_ = os.Remove(p.agent + ".bak")
	_ = os.Remove(p.core + ".bak")
}
func (p updateFiles) rollback(m updateMark) error {
	for _, name := range []string{p.core, p.agent} {
		b, err := os.ReadFile(name + ".bak")
		if err != nil {
			return err
		}
		if err = installExecutable(name, b); err != nil {
			return err
		}
	}
	m.Phase = "failed"
	return p.save(m)
}
func (p updateFiles) recover(now time.Time) error {
	m, err := p.read()
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	switch m.Phase {
	case "prepared":
		return p.rollback(m)
	case "installed":
		if m.Started == 0 || now.Unix()-m.Started >= 60 {
			m.Started = now.Unix()
			m.Attempts = 0
		}
		if m.Attempts >= 3 {
			return p.rollback(m)
		}
		m.Attempts++
		return p.save(m)
	case "failed":
		return nil
	default:
		return errors.New("更新事务状态无效")
	}
}
func (p updateFiles) apply(u stagedUpdate) error {
	if err := os.MkdirAll(p.dir, 0700); err != nil {
		return err
	}
	if m, err := p.read(); err == nil && m.Phase != "failed" {
		return errors.New("已有更新等待确认")
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	p.clear()
	if u.coreOnly {
		return installExecutable(p.core, u.core)
	}
	for _, name := range []string{p.core, p.agent} {
		b, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if err = installExecutable(name+".bak", b); err != nil {
			return err
		}
	}
	m := updateMark{Phase: "prepared", Target: u.job.Version}
	if err := p.save(m); err != nil {
		return err
	}
	if err := func() error {
		if err := installExecutable(p.core, u.core); err != nil {
			return err
		}
		if err := installExecutable(p.agent, u.agent); err != nil {
			return err
		}
		m.Phase = "installed"
		return p.save(m)
	}(); err != nil {
		return errors.Join(err, p.rollback(m))
	}
	return nil
}
func sameOrigin(a, b *url.URL) bool {
	authority := func(u *url.URL) string {
		p := u.Port()
		if p == "" {
			if u.Scheme == "http" {
				p = "80"
			} else if u.Scheme == "https" {
				p = "443"
			}
		}
		return strings.ToLower(u.Hostname()) + ":" + p
	}
	return a.Scheme == b.Scheme && authority(a) == authority(b) && b.User == nil
}
func updateURL(base *url.URL, raw, tool, arch string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("更新下载地址无效")
	}
	expected := strings.TrimRight(base.Path, "/") + "/agent/download/" + tool
	if !u.IsAbs() && u.Host == "" && u.Path == "/agent/download/"+tool {
		u = base.ResolveReference(u)
		u.Path = expected
	}
	if !sameOrigin(base, u) || u.Path != expected || u.RawPath != "" || u.RawQuery != "arch="+arch || u.Fragment != "" {
		return nil, errors.New("更新下载地址不符合面板来源")
	}
	return u, nil
}
func fetchUpdate(ctx context.Context, base, u *url.URL, digest string) ([]byte, error) {
	want, err := hex.DecodeString(digest)
	if err != nil || len(want) != 32 {
		return nil, errors.New("更新校验值无效")
	}
	c := http.Client{Timeout: 30 * time.Second, CheckRedirect: func(r *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse }}
	if !sameOrigin(base, u) {
		return nil, errors.New("更新地址不同源")
	}
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := c.Do(r)
	if err != nil {
		return nil, errors.New("更新下载失败")
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("更新下载失败（HTTP %d）", resp.StatusCode)
	}
	const limit = 32 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) == 0 || len(b) > limit {
		return nil, errors.New("下载文件读取失败或超限")
	}
	got := sha256.Sum256(b)
	if subtle.ConstantTimeCompare(got[:], want) != 1 {
		return nil, errors.New("更新文件 SHA-256 校验失败")
	}
	return b, nil
}
func stageUpdate(ctx context.Context, p updateFiles, baseURL, current string, u proto.Upgrade) (out stagedUpdate) {
	out.job = u
	out.err = func() error {
		base, err := url.Parse(baseURL)
		if err != nil {
			return err
		}
		urls, ok := u.URLs[runtime.GOARCH]
		if !ok || seal.Version(u.Version) != u.Version || u.Version == "" {
			return errors.New("更新目标无效")
		}
		if !seal.Newer(u.Version, current) {
			return errors.New("拒绝降级或重复版本更新")
		}
		keys, err := seal.Trusted()
		if err != nil {
			return errors.New("签名信任公钥未配置")
		}
		if err = os.MkdirAll(p.dir, 0700); err != nil {
			return err
		}
		out.dir, err = os.MkdirTemp(p.dir, "download-")
		if err != nil {
			return err
		}
		for _, item := range []struct {
			tool, raw, sha string
			dst            *[]byte
		}{{"fwd-agent", urls.Agent, u.AgentSHA, &out.agent}, {"fwd-core", urls.Core, u.CoreSHA, &out.core}} {
			address, err := updateURL(base, item.raw, item.tool, runtime.GOARCH)
			if err != nil {
				return err
			}
			*item.dst, err = fetchUpdate(ctx, base, address, item.sha)
			if err != nil {
				return err
			}
			sig, err := fetchSignature(ctx, address, u.Version)
			if err != nil || seal.Verify(keys, *item.dst, sig, item.tool, runtime.GOARCH, u.Version) != nil {
				return errors.New("签名校验失败，已拒绝更新")
			}
			if err = installExecutable(filepath.Join(out.dir, item.tool), *item.dst); err != nil {
				return err
			}
		}
		cc, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		b, err := exec.CommandContext(cc, filepath.Join(out.dir, "fwd-agent"), "--selftest").Output()
		if err != nil || strings.TrimSpace(string(b)) != u.Version {
			return errors.New("候选被控自检失败")
		}
		if _, err = readCoreVersion(ctx, filepath.Join(out.dir, "fwd-core")); err != nil {
			return errors.New("候选内核自检失败")
		}
		trigger, err := os.ReadFile(p.agent)
		if err != nil {
			return err
		}
		out.coreOnly = current == u.Version && bytes.Equal(trigger, out.agent)
		return nil
	}()
	return
}

func fetchSignature(ctx context.Context, address *url.URL, target string) (string, error) {
	u := *address
	q := u.Query()
	q.Set("sig", "1")
	u.RawQuery = q.Encode()
	c := http.Client{Timeout: 15 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", err
	}
	resp, err := c.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", errors.New("签名下载失败")
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 257))
	if err != nil || len(b) > 256 {
		return "", errors.New("签名文件无效")
	}
	v, sig, err := seal.Envelope(string(b))
	if err != nil || v != target {
		return "", errors.New("签名版本不匹配")
	}
	return sig, nil
}
