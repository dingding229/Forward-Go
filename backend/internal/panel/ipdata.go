package panel

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"forward-go/internal/ipgeo"
)

const ipDataKey = "ip_data_update"

type ipDataConfig struct {
	Auto     bool `json:"auto_update"`
	Interval int  `json:"interval_days"`
}
type ipDataStored struct {
	ipDataConfig
	Checked int64  `json:"last_check_at"`
	Error   string `json:"last_error"`
}
type ipDataStatus struct {
	ipDataStored
	Updating bool           `json:"updating"`
	Sources  []ipgeo.Source `json:"sources"`
}
type ipDataManager struct {
	mu     sync.Mutex
	status ipDataStored
	busy   bool
	ctx    context.Context
	wg     sync.WaitGroup
	u      *ipgeo.Updater
	s      *server
}

var auditIPResult = auditSpec{"ipdata.update_result", "settings", "更新 IP 数据完成"}

func newIPData(ctx context.Context, s *server, u *ipgeo.Updater) (*ipDataManager, error) {
	m := &ipDataManager{ctx: ctx, u: u, s: s, status: ipDataStored{ipDataConfig: ipDataConfig{true, 30}}}
	if err := loadUpdateSetting(ctx, s.db, ipDataKey, &m.status); err != nil {
		return nil, err
	}
	if m.status.Interval != 7 && m.status.Interval != 30 {
		return nil, errors.New("IP 数据更新周期无效")
	}
	return m, nil
}
func (m *ipDataManager) view() ipDataStatus {
	m.mu.Lock()
	defer m.mu.Unlock()
	return ipDataStatus{m.status, m.busy, m.u.Sources()}
}
func (m *ipDataManager) schedule() {
	m.wg.Go(func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for m.ctx.Err() == nil {
			m.mu.Lock()
			due := m.status.Auto && time.Now().Unix()-m.status.Checked >= int64(m.status.Interval)*86400
			if due {
				m.startLocked("", "", false)
			}
			m.mu.Unlock()
			select {
			case <-m.ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}
func (m *ipDataManager) startLocked(ip, name string, manual bool) bool {
	if m.busy || m.ctx.Err() != nil {
		return false
	}
	m.busy = true
	m.wg.Go(func() {
		ctx, cancel := context.WithTimeout(m.ctx, 8*time.Minute)
		err := m.u.Update(ctx)
		cancel()
		if err != nil && m.ctx.Err() == nil {
			slog.Warn("更新离线 IP 数据失败", "error", err)
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		m.busy = false
		if m.ctx.Err() != nil {
			return
		}
		next := m.status
		next.Checked = time.Now().Unix()
		next.Error = ""
		if err != nil {
			next.Error = err.Error()
		}
		if e := saveUpdateSetting(m.ctx, m.s.db, ipDataKey, next); e != nil {
			slog.Warn("保存 IP 数据更新结果失败", "error", e)
		}
		m.status = next
		if manual {
			writeAuditContext(m.ctx, m.s.db, auditIPResult, ip, name, 0, err == nil)
		}
	})
	return true
}
func (s *server) getIPData(w http.ResponseWriter, _ *http.Request) error {
	if s.ipData == nil {
		return &apiError{503, "IP 数据更新器未启动"}
	}
	output(w, 200, s.ipData.view())
	return nil
}
func (s *server) putIPData(w http.ResponseWriter, r *http.Request) error {
	m := s.ipData
	if m == nil {
		return &apiError{503, "IP 数据更新器未启动"}
	}
	var in struct {
		Auto     *bool `json:"auto_update"`
		Interval int   `json:"interval_days"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.Auto == nil || in.Interval != 7 && in.Interval != 30 {
		return bad("请提交自动更新开关，更新周期仅支持 7 或 30 天")
	}
	m.mu.Lock()
	old := m.status.ipDataConfig
	next := m.status
	next.ipDataConfig = ipDataConfig{*in.Auto, in.Interval}
	if err := saveUpdateSetting(r.Context(), s.db, ipDataKey, next); err != nil {
		m.mu.Unlock()
		return err
	}
	m.status = next
	m.mu.Unlock()
	changedSettings(r, old, next.ipDataConfig)
	return s.getIPData(w, r)
}
func (s *server) startIPData(w http.ResponseWriter, r *http.Request) error {
	m := s.ipData
	if m == nil {
		return &apiError{503, "IP 数据更新器未启动"}
	}
	ip, name := s.updateActor(r)
	m.mu.Lock()
	started := m.startLocked(ip, name, true)
	m.mu.Unlock()
	if !started {
		return &apiError{409, "IP 数据正在更新"}
	}
	output(w, 202, map[string]bool{"started": true})
	return nil
}
