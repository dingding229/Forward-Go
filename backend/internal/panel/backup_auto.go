package panel

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const (
	autoConfigKey    = "backup_auto_config"
	autoRunKey       = "backup_auto_state"
	autoStartupDelay = time.Minute
)

var validDailyTime = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)
var backupStreamFailed = errors.New("backup transfer already started")
var (
	auditAutoRun       = auditSpec{"backup.auto.run", "backup", "手动运行自动备份"}
	auditAutoScheduled = auditSpec{"backup.auto.scheduled", "backup", "定时执行自动备份"}
)

type autoBackupConfig struct {
	Enabled   bool   `json:"enabled"`
	Frequency string `json:"frequency"`
	Hours     int    `json:"interval_hours"`
	Clock     string `json:"daily_time"`
	Keep      int    `json:"retention"`
	Traffic   bool   `json:"include_traffic"`
}

func defaultAutoConfig() autoBackupConfig {
	return autoBackupConfig{Enabled: true, Frequency: "daily", Hours: 24, Clock: "03:00", Keep: 7, Traffic: true}
}

func (c autoBackupConfig) validate() error {
	if c.Frequency != "daily" && c.Frequency != "interval" {
		return bad("备份频率须为每天或按小时间隔")
	}
	if c.Hours != 6 && c.Hours != 12 && c.Hours != 24 {
		return bad("备份间隔只能为 6、12 或 24 小时")
	}
	if !validDailyTime.MatchString(c.Clock) {
		return bad("执行时间必须为 HH:MM（24 小时制）")
	}
	if c.Keep < 1 || c.Keep > 30 {
		return bad("备份保留份数须为 1–30")
	}
	return nil
}

type autoBackupResult struct {
	LastRun     int64  `json:"last_run"`
	LastSuccess int64  `json:"last_success"`
	Result      string `json:"last_result"`
	Error       string `json:"last_error"`
}

type autoBackupStatus struct {
	Config autoBackupConfig `json:"config"`
	autoBackupResult
	Running      bool             `json:"running"`
	Zone         string           `json:"timezone"`
	StorageError string           `json:"storage_error,omitempty"`
	Files        []autoBackupFile `json:"files"`
}

type autoBackupRunner struct {
	ctx     context.Context
	dir     string
	boot    time.Time
	mu      sync.Mutex
	current chan struct{} // non-nil while a worker owns the publication slot
}

func newAutoBackup(ctx context.Context, data string, boot time.Time) *autoBackupRunner {
	return &autoBackupRunner{ctx: ctx, dir: filepath.Join(data, "backups"), boot: boot}
}

func (a *autoBackupRunner) wait() {
	a.mu.Lock()
	running := a.current
	a.mu.Unlock()
	if running != nil {
		<-running
	}
}

func (s *server) autoBackupMeta(ctx context.Context) (autoBackupConfig, autoBackupResult, error) {
	cfg, state := defaultAutoConfig(), autoBackupResult{Result: "never"}
	var configJSON, stateJSON sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT (SELECT value FROM settings WHERE key=?),(SELECT value FROM settings WHERE key=?)`, autoConfigKey, autoRunKey).Scan(&configJSON, &stateJSON)
	if err != nil {
		return cfg, state, err
	}
	if configJSON.Valid {
		if err = json.Unmarshal([]byte(configJSON.String), &cfg); err != nil {
			return cfg, state, errors.New("自动备份配置损坏")
		}
		if err = cfg.validate(); err != nil {
			return cfg, state, errors.New("存储的自动备份配置无效")
		}
	}
	if stateJSON.Valid {
		if err = json.Unmarshal([]byte(stateJSON.String), &state); err != nil {
			return cfg, state, errors.New("自动备份状态损坏")
		}
	}
	return cfg, state, nil
}

func (s *server) writeAutoBackupSetting(ctx context.Context, key string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = s.db.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, string(b))
	return err
}

func localBackupSlot(day time.Time, hour, minute int, zone *time.Location) time.Time {
	y, m, d := day.In(zone).Date()
	candidate := time.Date(y, m, d, hour, minute, 0, 0, zone)
	if local := candidate.In(zone); local.Hour() == hour && local.Minute() == minute {
		return candidate
	}
	// A scheduled wall time inside a DST gap runs at the first valid minute
	// after the gap. The one slot selected by time.Date handles overlaps.
	for delta := -3 * time.Hour; delta <= 3*time.Hour; delta += time.Minute {
		local := candidate.Add(delta).In(zone)
		if yy, mm, dd := local.Date(); yy == y && mm == m && dd == d && local.Hour()*60+local.Minute() >= hour*60+minute {
			return local
		}
	}
	return candidate
}

func nextAutoBackup(cfg autoBackupConfig, state autoBackupResult, boot time.Time, zone *time.Location) time.Time {
	if cfg.Frequency == "interval" {
		base := boot
		if state.LastRun > 0 {
			base = time.Unix(state.LastRun, 0)
		}
		return base.Add(time.Duration(cfg.Hours) * time.Hour)
	}
	floor := boot
	if last := time.Unix(state.LastRun, 0); last.After(floor) {
		floor = last
	}
	clock, _ := time.Parse("15:04", cfg.Clock)
	slot := localBackupSlot(floor, clock.Hour(), clock.Minute(), zone)
	if !slot.After(floor) {
		slot = localBackupSlot(floor.In(zone).AddDate(0, 0, 1), clock.Hour(), clock.Minute(), zone)
	}
	return slot
}

func overdueAutoBackup(cfg autoBackupConfig, state autoBackupResult, now time.Time, zone *time.Location) bool {
	if !cfg.Enabled {
		return false
	}
	if state.LastSuccess == 0 {
		return true
	}
	cutoff := now.In(zone).AddDate(0, 0, -1)
	if cfg.Frequency == "interval" {
		cutoff = now.Add(-time.Duration(cfg.Hours) * time.Hour)
	}
	return !time.Unix(state.LastSuccess, 0).After(cutoff)
}

func (s *server) scheduleAutoBackups() {
	a := s.autoBackup
	ctx := a.ctx
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	startup := true
	var logAfter time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case now := <-ticker.C:
			a.mu.Lock()
			cfg, state, err := s.autoBackupMeta(ctx)
			if err == nil {
				startupDue := startup && !now.Before(a.boot.Add(autoStartupDelay))
				if startupDue {
					startup = false
				}
				due := cfg.Enabled && (startupDue && overdueAutoBackup(cfg, state, a.boot, s.zone) || !now.Before(nextAutoBackup(cfg, state, a.boot, s.zone)))
				// If an old interval is already overdue at boot, defer it to
				// the same startup-grace check instead of firing on tick one.
				if startup && !nextAutoBackup(cfg, state, a.boot, s.zone).After(a.boot) {
					due = false
				}
				if due && a.current == nil && ctx.Err() == nil {
					s.startAutoBackupLocked(cfg, state, auditAutoScheduled, "", "")
				}
			} else if ctx.Err() == nil && !now.Before(logAfter) {
				slog.Warn("读取自动备份调度失败", "error", err)
				logAfter = now.Add(time.Minute)
			}
			a.mu.Unlock()
		}
	}
}

func autoBackupError(err error) string {
	switch {
	case errors.Is(err, backupTooLarge):
		return backupTooLarge.message
	case errors.Is(err, unix.ENOSPC), errors.Is(err, unix.EDQUOT):
		return "磁盘可用空间不足"
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return "备份已中止"
	case errors.Is(err, fs.ErrPermission), errors.Is(err, unix.EROFS):
		return "备份目录不可写"
	default:
		return "备份操作失败，请查看面板系统日志"
	}
}

func (s *server) writeScheduledBackup(ctx context.Context, cfg autoBackupConfig) error {
	dir, err := openBackupDir(s.autoBackup.dir, true)
	if err != nil {
		return fmt.Errorf("打开备份目录: %w", err)
	}
	defer dir.Close()
	if err = saveAutoBackup(ctx, dir, s.zone, func(w io.Writer) error { return s.writeSnapshot(ctx, w, cfg.Traffic) }); err != nil {
		return fmt.Errorf("写入备份: %w", err)
	}
	if err = pruneAutoBackups(dir, cfg.Keep); err != nil {
		return fmt.Errorf("清理旧备份: %w", err)
	}
	return nil
}

// Called with the slot lock held. Keep the slot until filesystem, last-run
// metadata and audit bookkeeping are all finished (including on cancellation).
func (s *server) startAutoBackupLocked(cfg autoBackupConfig, state autoBackupResult, audit auditSpec, ip, name string) {
	a := s.autoBackup
	done := make(chan struct{})
	a.current = done
	state.LastRun = time.Now().Unix()
	go func() {
		defer func() { a.mu.Lock(); a.current = nil; close(done); a.mu.Unlock() }()
		err := s.writeScheduledBackup(a.ctx, cfg)
		if err == nil {
			state.LastSuccess = time.Now().Unix()
			state.Result, state.Error = "success", ""
		} else {
			state.Result, state.Error = "error", autoBackupError(err)
			var fs unix.Statfs_t
			free := int64(-1)
			if unix.Statfs(filepath.Dir(a.dir), &fs) == nil {
				free = int64(fs.Bavail) * int64(fs.Bsize)
			}
			slog.Warn("自动备份失败", "error", err, "disk_free_bytes", free)
		}
		// The server joins this worker before closing the DB. Cancellation
		// still gets a bounded attempt to record its error and audit result.
		metaCtx, cancel := context.WithTimeout(context.WithoutCancel(a.ctx), 2*time.Second)
		defer cancel()
		if storeErr := s.writeAutoBackupSetting(metaCtx, autoRunKey, state); storeErr != nil {
			slog.Warn("无法记录自动备份结果", "error", storeErr)
		}
		writeAuditContext(metaCtx, s.db, audit, ip, name, 0, err == nil)
	}()
}

func (s *server) getAutoBackup(w http.ResponseWriter, r *http.Request) error {
	s.autoBackup.mu.Lock()
	cfg, state, err := s.autoBackupMeta(r.Context())
	running := s.autoBackup.current != nil
	s.autoBackup.mu.Unlock()
	if err != nil {
		return err
	}
	result := autoBackupStatus{Config: cfg, autoBackupResult: state, Running: running, Zone: s.zone.String(), Files: []autoBackupFile{}}
	dir, err := openBackupDir(s.autoBackup.dir, false)
	if err == nil {
		defer dir.Close()
		if files, e := listAutoBackupFiles(dir); e == nil {
			result.Files = files
		} else {
			result.StorageError = autoBackupError(e)
		}
	} else if !errors.Is(err, fs.ErrNotExist) {
		result.StorageError = autoBackupError(err)
	}
	output(w, 200, result)
	return nil
}

func (s *server) putAutoBackup(w http.ResponseWriter, r *http.Request) error {
	var payload struct {
		Enabled   *bool  `json:"enabled"`
		Frequency string `json:"frequency"`
		Hours     int    `json:"interval_hours"`
		Clock     string `json:"daily_time"`
		Keep      int    `json:"retention"`
		Traffic   *bool  `json:"include_traffic"`
	}
	if err := decode(w, r, &payload); err != nil {
		return err
	}
	if payload.Enabled == nil || payload.Traffic == nil {
		return bad("必须指定是否启用备份和是否包含流量")
	}
	cfg := autoBackupConfig{*payload.Enabled, payload.Frequency, payload.Hours, payload.Clock, payload.Keep, *payload.Traffic}
	if err := cfg.validate(); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	previous, _, err := s.autoBackupMeta(r.Context())
	if err != nil {
		return err
	}
	if err := s.writeAutoBackupSetting(r.Context(), autoConfigKey, cfg); err != nil {
		return err
	}
	changedSettings(r, previous, cfg)
	output(w, 200, cfg)
	return nil
}

func (s *server) runAutoBackup(w http.ResponseWriter, r *http.Request) error {
	c, err := admin(s.db)
	if err != nil {
		return err
	}
	ip := s.clientIP(r)
	a := s.autoBackup
	err = func() error {
		a.mu.Lock()
		defer a.mu.Unlock()
		if a.current != nil {
			return &apiError{409, "已有备份正在执行"}
		}
		if err := a.ctx.Err(); err != nil {
			return &apiError{503, "面板正在停止"}
		}
		cfg, state, err := s.autoBackupMeta(r.Context())
		if err != nil {
			return err
		}
		s.startAutoBackupLocked(cfg, state, auditAutoRun, ip, c.name)
		return nil
	}()
	if err != nil {
		writeAudit(s.db, auditAutoRun, ip, c.name, 0, false)
		return err
	}
	output(w, 202, map[string]bool{"running": true})
	return nil
}

func requestBackupDir(path string) (*os.File, error) {
	dir, err := openBackupDir(path, false)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, missing("备份文件不存在")
	}
	return dir, err
}

func (s *server) deleteAutoBackup(w http.ResponseWriter, r *http.Request) error {
	name := r.PathValue("name")
	if !validBackupName(name) {
		return bad("备份文件名无效")
	}
	dir, err := requestBackupDir(s.autoBackup.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	if err = removeAutoBackupFile(dir, name); err != nil {
		return err
	}
	output(w, 200, map[string]bool{"ok": true})
	return nil
}

func (s *server) downloadAutoBackup(w http.ResponseWriter, r *http.Request) error {
	var payload struct {
		Name     string
		Password string
	}
	if err := decode(w, r, &payload); err != nil {
		return err
	}
	if !validBackupName(payload.Name) {
		return bad("备份文件名无效")
	}
	if err := s.backupPassword(r, payload.Password); err != nil {
		return err
	}
	dir, err := requestBackupDir(s.autoBackup.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := openBackupFile(dir, payload.Name)
	if err != nil {
		return err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return bad("备份压缩文件已损坏")
	}
	defer gz.Close()
	reader := backupReader{r.Context(), gz}
	// Validate checksum and size before committing an attachment response,
	// without keeping a second uncompressed copy of these sensitive values.
	length, err := io.Copy(io.Discard, io.LimitReader(reader, backupLimit+1))
	if err != nil {
		return bad("备份压缩文件无法完整解压")
	}
	if length > backupLimit {
		return backupTooLarge
	}
	if _, err = f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	if err = gz.Reset(f); err != nil {
		return err
	}
	backupResponse(w, strings.TrimSuffix(payload.Name, ".gz"), length)
	if _, err = io.CopyN(w, reader, length); err != nil {
		return backupStreamFailed
	}
	return nil
}
