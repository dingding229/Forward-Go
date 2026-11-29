package panel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"forward-go/internal/origin"
	"forward-go/internal/panelupdate"
	"forward-go/internal/runtimefile"
	"forward-go/internal/seal"
)

const versionCheckInterval = 6 * time.Hour
const releaseDownload = "https://github.com/dingding229/Forward-Go/releases/download/v"
const systemUpdateKey = "panel_auto_check"

var auditPanelCheck = auditSpec{"system.update.check", "settings", "检查面板版本"}
var auditPanelResult = auditSpec{"system.update.result", "settings", "面板在线升级"}

type systemUpdateConfig struct {
	Auto bool `json:"auto_check"`
}
type updateStatus struct {
	systemUpdateConfig
	Current     string `json:"current"`
	Latest      string `json:"latest"`
	Available   bool   `json:"available"`
	Published   int64  `json:"published_at"`
	Notes       string `json:"notes"`
	ReleaseURL  string `json:"release_url"`
	Checked     int64  `json:"checked_at"`
	State       string `json:"state"`
	Progress    int    `json:"progress"`
	Error       string `json:"error"`
	RunningFrom string `json:"running_from"`
}
type releaseDetails struct {
	Version    string
	Published  int64
	Notes, URL string
}
type systemUpdater struct {
	mu         sync.Mutex
	view       updateStatus
	busy       bool
	checkError bool
	ctx        context.Context
	wg         sync.WaitGroup
	s          *server
	dir        string
	client     *http.Client
	restart    func()
}

func (s *server) updateActor(r *http.Request) (string, string) {
	c, _ := admin(s.db)
	return s.clientIP(r), c.name
}
func newSystemUpdater(ctx context.Context, s *server, data string, boot Boot, r func()) (*systemUpdater, error) {
	m := &systemUpdater{ctx: ctx, s: s, dir: filepath.Join(data, "upgrade"), restart: r, client: origin.Client(func(u *url.URL) bool {
		return slices.Contains([]string{"api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com", "github-releases.githubusercontent.com"}, u.Hostname())
	}), view: updateStatus{systemUpdateConfig: systemUpdateConfig{!strings.EqualFold(strings.TrimSpace(os.Getenv("CHECK_UPDATE")), "false")}, Current: s.version, State: "idle", RunningFrom: "image"}}
	if boot.Installed != nil {
		m.view.RunningFrom = "data"
	}
	if boot.Error != "" {
		m.view.State, m.view.Error = "failed", boot.Error
		writeAuditContext(ctx, s.db, auditPanelResult, "", "", 0, false)
	}
	if err := loadUpdateSetting(ctx, s.db, systemUpdateKey, &m.view.systemUpdateConfig); err != nil {
		return nil, err
	}
	return m, nil
}
func (m *systemUpdater) status() updateStatus { m.mu.Lock(); defer m.mu.Unlock(); return m.view }
func (m *systemUpdater) schedule() {
	m.wg.Go(func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for m.ctx.Err() == nil {
			v := m.status()
			if v.Auto && time.Since(time.Unix(v.Checked, 0)) >= versionCheckInterval {
				_, _ = m.check(m.ctx, true)
			}
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}
func releaseDetailsFrom(ctx context.Context, c *http.Client, rawURL string) (releaseDetails, error) {
	var out releaseDetails
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return out, err
	}
	panelupdate.SetClientHeader(r)
	res, err := c.Do(r)
	if err != nil {
		return out, errors.New("无法连接 GitHub Releases")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return out, fmt.Errorf("GitHub Releases 返回 HTTP %d", res.StatusCode)
	}
	b, err := origin.Bounded(res.Body, 512<<10)
	if err != nil {
		return out, err
	}
	var v struct {
		Tag       string    `json:"tag_name"`
		Draft     bool      `json:"draft"`
		Pre       bool      `json:"prerelease"`
		Published time.Time `json:"published_at"`
		Body      string    `json:"body"`
	}
	if json.Unmarshal(b, &v) != nil || v.Draft || v.Pre || !strings.HasPrefix(v.Tag, "v") || !panelupdate.Stable(strings.TrimPrefix(v.Tag, "v")) || v.Published.IsZero() {
		return out, errors.New("GitHub 未返回有效正式版")
	}
	if len(v.Body) > 128<<10 {
		return out, errors.New("GitHub 更新说明超限")
	}
	return releaseDetails{strings.TrimPrefix(v.Tag, "v"), v.Published.Unix(), v.Body, "https://github.com/dingding229/Forward-Go/releases/tag/" + v.Tag}, nil
}
func (m *systemUpdater) check(ctx context.Context, automatic bool) (updateStatus, error) {
	m.mu.Lock()
	if m.busy || m.ctx.Err() != nil {
		out := m.view
		m.mu.Unlock()
		return out, &apiError{409, "面板正在检查或升级"}
	}
	previous := m.view.State
	m.busy = true
	m.view.State = "checking"
	m.mu.Unlock()
	q, cancel := context.WithTimeout(ctx, 10*time.Second)
	r, err := releaseDetailsFrom(q, m.client, releaseURL)
	cancel()
	m.mu.Lock()
	defer m.mu.Unlock()
	m.busy = false
	m.view.Checked = time.Now().Unix()
	m.view.State = previous
	if err != nil {
		if previous != "failed" || m.checkError {
			m.checkError = true
			m.view.State, m.view.Error = "failed", err.Error()
		}
		slog.Warn("面板版本检查失败", "error", err)
	} else {
		if m.checkError {
			m.view.State, m.view.Error, m.checkError = "idle", "", false
		}
		m.view.Latest, m.view.Notes, m.view.ReleaseURL, m.view.Published = r.Version, r.Notes, r.URL, r.Published
		m.view.Available = panelupdate.Newer(r.Version, m.view.Current)
	}
	if automatic {
		writeAuditContext(m.ctx, m.s.db, auditPanelCheck, "", "", 0, err == nil)
	}
	return m.view, err
}
func (s *server) getSystemUpdate(w http.ResponseWriter, _ *http.Request) error {
	if s.updater == nil {
		return &apiError{503, "面板更新器未启动"}
	}
	output(w, 200, s.updater.status())
	return nil
}
func (s *server) putSystemUpdate(w http.ResponseWriter, r *http.Request) error {
	m := s.updater
	if m == nil {
		return &apiError{503, "面板更新器未启动"}
	}
	var in struct {
		Auto *bool `json:"auto_check"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.Auto == nil {
		return bad("必须提交自动检查开关")
	}
	m.mu.Lock()
	old := m.view.systemUpdateConfig
	next := systemUpdateConfig{*in.Auto}
	if err := saveUpdateSetting(r.Context(), s.db, systemUpdateKey, next); err != nil {
		m.mu.Unlock()
		return err
	}
	m.view.systemUpdateConfig = next
	m.mu.Unlock()
	changedSettings(r, old, next)
	return s.getSystemUpdate(w, r)
}
func (s *server) checkSystemUpdate(w http.ResponseWriter, r *http.Request) error {
	m := s.updater
	if m == nil {
		return &apiError{503, "面板更新器未启动"}
	}
	v, err := m.check(r.Context(), false)
	if err != nil {
		var e *apiError
		if errors.As(err, &e) {
			return err
		}
		// Keep the promised status shape and log this as a failed manual check.
		ip, name := s.updateActor(r)
		writeAudit(s.db, auditPanelCheck, ip, name, 0, false)
	} else {
		ip, name := s.updateActor(r)
		writeAudit(s.db, auditPanelCheck, ip, name, 0, true)
	}
	output(w, 200, v)
	return nil
}
func (s *server) applySystemUpdate(w http.ResponseWriter, r *http.Request) error {
	m := s.updater
	if m == nil {
		return &apiError{503, "面板更新器未启动"}
	}
	var in struct {
		Version string `json:"version"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	ip, name := s.updateActor(r)
	m.mu.Lock()
	if m.busy || m.ctx.Err() != nil {
		m.mu.Unlock()
		return &apiError{409, "面板正在检查或升级"}
	}
	if !m.view.Available || in.Version != m.view.Latest || !panelupdate.Newer(in.Version, m.view.Current) {
		m.mu.Unlock()
		return bad("目标必须为已检查到的较新正式版")
	}
	m.busy = true
	m.checkError = false
	m.view.State, m.view.Progress, m.view.Error = "downloading", 0, ""
	fromData := m.view.RunningFrom == "data"
	// AfterFunc on the request would cancel staging on normal HTTP request
	// completion. Only the panel lifetime bounds the background job.
	m.wg.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, 8*time.Minute)
		err := m.apply(ctx, in.Version, fromData)
		cancel()
		if err != nil {
			slog.Warn("面板在线升级失败", "error", err)
			m.mu.Lock()
			m.view.State, m.view.Error, m.busy = "failed", err.Error(), false
			m.mu.Unlock()
			writeAuditContext(m.ctx, s.db, auditPanelResult, ip, name, 0, false)
			return
		}
		writeAuditContext(m.ctx, s.db, auditPanelResult, ip, name, 0, true)
		m.step("restarting", 100)
		// Give the HTTP response a chance to flush before shutdown.
		select {
		case <-time.After(350 * time.Millisecond):
			m.restart()
		case <-m.ctx.Done():
		}
	})
	m.mu.Unlock()
	output(w, 202, map[string]bool{"started": true})
	return nil
}
func (m *systemUpdater) step(state string, p int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.view.State, m.view.Progress = state, p
}
func (m *systemUpdater) apply(ctx context.Context, target string, fromData bool) error {
	if !panelupdate.Newer(target, m.s.version) {
		return errors.New("面板版本不能降级或重复安装")
	}
	if err := runtimefile.Directory(m.dir); err != nil {
		return err
	}
	if err := panelupdate.CheckExecutableMount(m.dir); err != nil {
		return err
	}
	keys, err := seal.Trusted()
	if err != nil {
		return err
	}
	base := releaseDownload + target + "/"
	raw, err := origin.Read(ctx, m.client, base+panelupdate.ManifestName, panelupdate.MaxManifest)
	if err != nil {
		return fmt.Errorf("下载签名版本清单: %w", err)
	}
	sig, err := origin.Read(ctx, m.client, base+panelupdate.SignatureName, 256)
	if err != nil {
		return fmt.Errorf("下载清单签名: %w", err)
	}
	m.step("verifying", 12)
	a, err := panelupdate.VerifyManifest(keys, raw, sig, target, runtime.GOARCH)
	if err != nil {
		return err
	}
	packageSig, err := origin.Read(ctx, m.client, base+a.Name+".sig", 256)
	if err != nil {
		return fmt.Errorf("下载面板升级包签名: %w", err)
	}
	if err = panelupdate.VerifyPackageSignature(keys, packageSig, target, runtime.GOARCH, a); err != nil {
		return err
	}
	m.step("downloading", 20)
	bundle, err := origin.Read(ctx, m.client, base+a.Name, a.Size)
	if err != nil {
		return fmt.Errorf("下载面板升级包: %w", err)
	}
	m.step("verifying", 70)
	stage, err := os.MkdirTemp(m.dir, ".staging-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err = panelupdate.Extract(bundle, a, stage); err != nil {
		return err
	}
	prog, err := runtimefile.Read(stage, "forward-go", a.Files["forward-go"].Size)
	if err != nil {
		return err
	}
	// Extract already verified this hash, but recheck the immutable self-test
	// bytes immediately before running them via a sealed executable snapshot.
	if err = panelupdate.VerifyFile(prog, a.Files["forward-go"]); err != nil {
		return err
	}
	probe, cancel := context.WithTimeout(ctx, 12*time.Second)
	err = panelupdate.SelfTest(probe, prog, target)
	cancel()
	if err != nil {
		return err
	}
	if err = runtimefile.Atomic(filepath.Join(stage, panelupdate.ManifestName), raw, 0400); err != nil {
		return err
	}
	if err = runtimefile.Atomic(filepath.Join(stage, panelupdate.SignatureName), sig, 0400); err != nil {
		return err
	}
	if err = m.s.backupBeforeUpgrade(ctx, target); err != nil {
		return fmt.Errorf("升级前完整数据库备份失败: %w", err)
	}
	m.step("ready", 95)
	root, err := runtimefile.OpenDirectory(m.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.RemoveAll(target); err != nil {
		return err
	} // target is strictly newer than the running program
	if err = root.Rename(filepath.Base(stage), target); err != nil {
		return err
	}
	if err = runtimefile.SyncDirectory(m.dir); err != nil {
		return err
	}
	return panelupdate.StageState(m.dir, target, m.s.version, fromData)
}
