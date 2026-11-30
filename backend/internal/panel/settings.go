package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode"
)

type addressSettings struct {
	PanelURL       string `json:"panel_url"`
	TrustedProxies string `json:"trusted_proxies"`
}

type panelSettingsResponse struct {
	addressSettings
	DetectedProxies []string `json:"detected_proxies"`
	CloudflareProxy bool     `json:"cloudflare_proxy"`
}

type retentionSettings struct {
	AuditDays   int `json:"audit_log_days"`
	ConnDays    int `json:"conn_log_days"`
	TrafficDays int `json:"traffic_history_days"`
}

type runtimeSettings struct {
	addressSettings
	retentionSettings
	trusted []netip.Prefix
}

var defaultSettings = runtimeSettings{retentionSettings: retentionSettings{AuditDays: 90, ConnDays: 7, TrafficDays: 90}}

func (s *server) settings() *runtimeSettings {
	if p := s.liveSettings.Load(); p != nil {
		return p
	}
	return &defaultSettings
}

func days(n int) time.Duration { return time.Duration(n) * 24 * time.Hour }

func validatePanelURL(raw string) (string, error) {
	invalid := bad("面板地址必须是 HTTP(S) 绝对地址，不能包含账号、查询参数或片段")
	if strings.TrimSpace(raw) == "" {
		return "", bad("首次启动必须配置面板地址")
	}
	if len(raw) > 2048 || strings.ContainsAny(raw, "?#@\"\\") || strings.ContainsFunc(raw, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.Scheme != "http" && u.Scheme != "https" || u.User != nil ||
		strings.ContainsAny(u.Path, ";@?#\"\\") || strings.ContainsFunc(u.Path, unicode.IsControl) || strings.HasSuffix(u.Host, ":") {
		return "", invalid
	}
	if strings.HasPrefix(u.Host, "[") {
		if ip, err := netip.ParseAddr(u.Hostname()); err != nil || !ip.Is6() || ip.Zone() != "" {
			return "", invalid
		}
	} else if strings.Contains(u.Hostname(), ":") {
		return "", invalid
	}
	if u.Port() != "" {
		if _, err := boundedInt(u.Port(), 1, 65535); err != nil {
			return "", invalid
		}
	}
	return strings.TrimRight(raw, "/"), nil
}

func boundedInt(raw string, low, high int) (int, error) {
	v, err := strconv.Atoi(raw)
	if err != nil || v < low || v > high {
		return 0, fmt.Errorf("必须为 %d–%d 的整数", low, high)
	}
	return v, nil
}

func listenAddress() (string, error) {
	listen, ok := os.LookupEnv("LISTEN")
	if !ok {
		listen = ":18888"
	}
	host, port, err := net.SplitHostPort(listen)
	if err == nil && strings.Contains(host, ":") {
		_, err = netip.ParseAddr(host)
	}
	if err != nil || strings.ContainsAny(host, "/\\[]") || strings.ContainsFunc(host, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r)
	}) {
		return "", errors.New("LISTEN 必须为有效监听地址，例如 :18888")
	}
	if _, err := boundedInt(port, 1, 65535); err != nil {
		return "", fmt.Errorf("LISTEN 端口无效: %w", err)
	}
	return listen, nil
}

func panelDataDir() (string, error) {
	raw, ok := os.LookupEnv("DATA_DIR")
	if !ok {
		raw = defaultDataDir
	}
	dir := filepath.Clean(raw)
	if !filepath.IsAbs(dir) || dir == string(filepath.Separator) || strings.ContainsFunc(dir, unicode.IsControl) {
		return "", errors.New("DATA_DIR 必须为绝对路径，且不能是文件系统根目录")
	}
	return dir, nil
}

type seededSetting struct {
	env, key string
	value    func() string
	apply    func(string) error
}

func stringSetting(env, key string, dst *string, parse func(string) (string, error)) seededSetting {
	return seededSetting{env, key, func() string { return *dst }, func(raw string) error {
		v, err := parse(strings.TrimSpace(raw))
		if err == nil {
			*dst = v
		}
		return err
	}}
}

func intSetting(env, key string, dst *int, parse func(string) (int, error)) seededSetting {
	return seededSetting{env, key, func() string { return strconv.Itoa(*dst) }, func(raw string) error {
		v, err := parse(strings.TrimSpace(raw))
		if err == nil {
			*dst = v
		}
		return err
	}}
}

func intBounds(low, high int) func(string) (int, error) {
	return func(raw string) (int, error) { return boundedInt(raw, low, high) }
}

func boolSetting(env string, dst *bool) seededSetting {
	return seededSetting{env, "", func() string { return strconv.FormatBool(*dst) }, func(raw string) error {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "true":
			*dst = true
		case "false":
			*dst = false
		default:
			return errors.New("仅支持 true 或 false")
		}
		return nil
	}}
}

func addressFields(p *runtimeSettings) []seededSetting {
	return []seededSetting{
		stringSetting("PANEL_URL", "panel_url", &p.PanelURL, validatePanelURL),
		stringSetting("TRUSTED_PROXIES", "trusted_proxies", &p.TrustedProxies, func(raw string) (string, error) {
			prefixes, err := proxyPrefixes(raw)
			if err == nil {
				p.trusted = prefixes
			}
			return raw, err
		}),
	}
}

func retentionFields(p *runtimeSettings) []seededSetting {
	return []seededSetting{
		intSetting("AUDIT_LOG_DAYS", "audit_log_days", &p.AuditDays, intBounds(7, 3650)),
		intSetting("CONN_LOG_DAYS", "conn_log_days", &p.ConnDays, intBounds(1, 90)),
		intSetting("TRAFFIC_HISTORY_DAYS", "traffic_history_days", &p.TrafficDays, intBounds(7, 3650)),
	}
}

func backupFields(b *autoBackupConfig) []seededSetting {
	return []seededSetting{
		boolSetting("BACKUP_ENABLED", &b.Enabled),
		stringSetting("BACKUP_FREQUENCY", "", &b.Frequency, func(raw string) (string, error) {
			if raw != "daily" && raw != "interval" {
				return "", bad("备份频率须为 daily 或 interval")
			}
			return raw, nil
		}),
		intSetting("BACKUP_INTERVAL_HOURS", "", &b.Hours, func(raw string) (int, error) {
			n, _ := strconv.Atoi(raw)
			if n != 6 && n != 12 && n != 24 {
				return 0, bad("备份间隔只能为 6、12 或 24 小时")
			}
			return n, nil
		}),
		stringSetting("BACKUP_TIME", "", &b.Clock, func(raw string) (string, error) {
			if !validDailyTime.MatchString(raw) {
				return "", bad("执行时间必须为 HH:MM（24 小时制）")
			}
			return raw, nil
		}),
		intSetting("BACKUP_RETENTION", "", &b.Keep, intBounds(1, 30)),
		boolSetting("BACKUP_INCLUDE_TRAFFIC", &b.Traffic),
	}
}

func lookupSetting(ctx context.Context, tx *sql.Tx, key string) (string, bool, error) {
	var raw string
	err := tx.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return raw, err == nil, err
}

// Ignored values are compared using the same parser as initial values, but
// only the effective, validated database value is ever logged.
func recordIgnored(ignored map[string]string, field seededSetting, effective string, lookup func(string) (string, bool)) {
	if raw, ok := lookup(field.env); ok && (field.apply(raw) != nil || field.value() != effective) {
		ignored[field.env] = effective
	}
}

func seedSettings(ctx context.Context, db *sql.DB, lookup func(string) (string, bool)) (*runtimeSettings, map[string]string, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer tx.Rollback()
	cfg, fromEnv := defaultSettings, defaultSettings
	ignored := map[string]string{}
	fields := append(addressFields(&cfg), retentionFields(&cfg)...)
	probes := append(addressFields(&fromEnv), retentionFields(&fromEnv)...)
	for i, field := range fields {
		raw, exists, err := lookupSetting(ctx, tx, field.key)
		if err != nil {
			return nil, nil, err
		}
		if exists {
			if err = field.apply(raw); err != nil {
				return nil, nil, fmt.Errorf("数据库设置 %s 无效: %w", field.key, err)
			}
			recordIgnored(ignored, probes[i], field.value(), lookup)
			continue
		}
		if v, ok := lookup(field.env); ok {
			raw = v
		} else {
			raw = field.value()
		}
		if err = field.apply(raw); err != nil {
			return nil, nil, fmt.Errorf("%s 无效: %w", field.env, err)
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)`, field.key, field.value()); err != nil {
			return nil, nil, err
		}
	}

	// The existing auto backup setting is a single complete validated record.
	// Preserve it unchanged so that an upgrade never replaces saved fields.
	b, envBackup := defaultAutoConfig(), defaultAutoConfig()
	raw, exists, err := lookupSetting(ctx, tx, autoConfigKey)
	if err != nil {
		return nil, nil, err
	}
	if exists {
		if json.Unmarshal([]byte(raw), &b) != nil || b.validate() != nil {
			return nil, nil, errors.New("数据库自动备份配置无效")
		}
	}
	backupProbes := backupFields(&envBackup)
	for i, field := range backupFields(&b) {
		if exists {
			recordIgnored(ignored, backupProbes[i], field.value(), lookup)
		} else if raw, ok := lookup(field.env); ok {
			if err = field.apply(raw); err != nil {
				return nil, nil, fmt.Errorf("%s 无效: %w", field.env, err)
			}
		}
	}
	if !exists {
		data, err := json.Marshal(b)
		if err != nil {
			return nil, nil, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?)`, autoConfigKey, string(data)); err != nil {
			return nil, nil, err
		}
	}
	if err = tx.Commit(); err != nil {
		return nil, nil, err
	}
	return &cfg, ignored, nil
}

func (s *server) loadSettings(ctx context.Context) error {
	cfg, ignored, err := seedSettings(ctx, s.db, os.LookupEnv)
	if err != nil {
		return err
	}
	s.liveSettings.Store(cfg)
	if len(ignored) != 0 {
		slog.Info("已忽略与数据库不同的环境初始值，以下为当前生效值", "settings", ignored)
	}
	return nil
}

func (s *server) storeSettings(ctx context.Context, cfg *runtimeSettings, fields []seededSetting) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	for _, field := range fields {
		if _, err = tx.ExecContext(ctx, `INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, field.key, field.value()); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.liveSettings.Store(cfg)
	return nil
}

func (s *server) getAddressSettings(w http.ResponseWriter, _ *http.Request) error {
	output(w, 200, panelSettingsResponse{s.settings().addressSettings, s.detectedProxies(), len(cloudflareNetworks) != 0})
	return nil
}

func (s *server) putAddressSettings(w http.ResponseWriter, r *http.Request) error {
	var in struct {
		PanelURL       *string `json:"panel_url"`
		TrustedProxies *string `json:"trusted_proxies"`
	}
	if err := decode(w, r, &in); err != nil {
		return err
	}
	if in.PanelURL == nil || in.TrustedProxies == nil {
		return bad("必须指定面板地址和可信代理，可信代理可留空")
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	old := s.settings().addressSettings
	cfg := *s.settings()
	fields := addressFields(&cfg)
	for i, raw := range []string{*in.PanelURL, *in.TrustedProxies} {
		if err := fields[i].apply(raw); err != nil {
			return err
		}
	}
	if err := s.storeSettings(r.Context(), &cfg, fields); err != nil {
		return err
	}
	changedSettings(r, old, cfg.addressSettings)
	output(w, 200, panelSettingsResponse{cfg.addressSettings, s.detectedProxies(), len(cloudflareNetworks) != 0})
	return nil
}

func (s *server) getRetentionSettings(w http.ResponseWriter, _ *http.Request) error {
	output(w, 200, s.settings().retentionSettings)
	return nil
}

func (s *server) putRetentionSettings(w http.ResponseWriter, r *http.Request) error {
	var in retentionSettings
	if err := decode(w, r, &in); err != nil {
		return err
	}
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	old := s.settings().retentionSettings
	cfg := *s.settings()
	fields := retentionFields(&cfg)
	for i, v := range []int{in.AuditDays, in.ConnDays, in.TrafficDays} {
		if err := fields[i].apply(strconv.Itoa(v)); err != nil {
			labels := []string{"审计日志保留天数", "连接日志保留天数", "流量历史保留天数"}
			return bad(labels[i] + err.Error())
		}
	}
	if err := s.storeSettings(r.Context(), &cfg, fields); err != nil {
		return err
	}
	s.invalidateTopIPCache()
	changedSettings(r, old, cfg.retentionSettings)
	output(w, 200, cfg.retentionSettings)
	return nil
}
