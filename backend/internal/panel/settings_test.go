package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func settingsDB(t *testing.T) *sql.DB {
	t.Helper()
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func seedTest(t *testing.T, db *sql.DB, env map[string]string) (*runtimeSettings, map[string]string, error) {
	t.Helper()
	return seedSettings(t.Context(), db, func(name string) (string, bool) { v, ok := env[name]; return v, ok })
}

func TestSettingsPrecedenceAndLegacyBackupMigration(t *testing.T) {
	const oldURL = "https://panel.example.test/subpath"
	db := settingsDB(t)
	legacy := `{"enabled":false,"frequency":"interval","interval_hours":6,"daily_time":"01:23","retention":5,"include_traffic":false}`
	if _, err := db.Exec(`INSERT INTO settings(key,value) VALUES(?,?),('admin_user','legacy-admin')`, autoConfigKey, legacy); err != nil {
		t.Fatal(err)
	}
	cfg, ignored, err := seedTest(t, db, map[string]string{
		"PANEL_URL": oldURL + "/", "TRUSTED_PROXIES": "10.0.0.0/24 2001:db8::1", "BACKUP_RETENTION": "3", "BACKUP_ENABLED": "true",
	})
	if err != nil {
		t.Fatal(err)
	}
	if cfg.PanelURL != oldURL || len(cfg.trusted) != 2 || cfg.retentionSettings != defaultSettings.retentionSettings || ignored["BACKUP_RETENTION"] != "5" || ignored["BACKUP_ENABLED"] != "false" {
		t.Fatalf("settings=%+v, ignored=%v", cfg, ignored)
	}
	for key, want := range map[string]string{autoConfigKey: legacy, "admin_user": "legacy-admin", "audit_log_days": "90", "panel_url": oldURL} {
		var got string
		if err := db.QueryRow(`SELECT value FROM settings WHERE key=?`, key).Scan(&got); err != nil || got != want {
			t.Fatalf("%s = %q, err = %v; want %q", key, got, err, want)
		}
	}
	cfg, ignored, err = seedTest(t, db, map[string]string{
		"PANEL_URL": "not-a-url", "AUDIT_LOG_DAYS": "60", "TRUSTED_PROXIES": "", "BACKUP_TIME": "99:00",
	})
	if err != nil || cfg.PanelURL != oldURL || cfg.AuditDays != 90 || ignored["PANEL_URL"] != oldURL || ignored["AUDIT_LOG_DAYS"] != "90" || ignored["BACKUP_TIME"] != "01:23" || ignored["TRUSTED_PROXIES"] != cfg.TrustedProxies {
		t.Fatalf("settings=%+v, ignored=%v, err=%v", cfg, ignored, err)
	}
}

func TestSettingsInitialEnvAndPersistedDefaults(t *testing.T) {
	db := settingsDB(t)
	cfg, ignored, err := seedTest(t, db, map[string]string{
		"PANEL_URL": "http://[2001:db8::1]:18888", "AUDIT_LOG_DAYS": "30", "BACKUP_RETENTION": "3", "BACKUP_INCLUDE_TRAFFIC": "false",
	})
	if err != nil || cfg.AuditDays != 30 || cfg.ConnDays != 7 || len(ignored) != 0 {
		t.Fatalf("settings=%+v, ignored=%v, err=%v", cfg, ignored, err)
	}
	p := &server{db: db}
	backup, _, err := p.autoBackupMeta(t.Context())
	if err != nil || backup.Keep != 3 || backup.Traffic || backup.Clock != "03:00" || !backup.Enabled {
		t.Fatalf("backup=%+v, err=%v", backup, err)
	}
	cfg, ignored, err = seedTest(t, db, map[string]string{
		"AUDIT_LOG_DAYS": "42", "CONN_LOG_DAYS": "22", "TRUSTED_PROXIES": "127.0.0.1", "BACKUP_ENABLED": "false",
	})
	if err != nil || cfg.AuditDays != 30 || cfg.TrustedProxies != "" || cfg.ConnDays != 7 || len(ignored) != 4 {
		t.Fatalf("settings=%+v, ignored=%v, err=%v", cfg, ignored, err)
	}
}

func TestSettingsInvalidInitialVariablesFailStartup(t *testing.T) {
	oldLog := slog.Default()
	t.Cleanup(func() { slog.SetDefault(oldLog) })
	for name, value := range map[string]string{
		"PANEL_URL": "https://user:pass@panel.example.test/?q=x#y", "TRUSTED_PROXIES": "192.0.2.2,192.0.2.0/33",
		"BACKUP_ENABLED": "yes", "BACKUP_FREQUENCY": "weekly", "BACKUP_INTERVAL_HOURS": "8",
		"BACKUP_TIME": "24:00", "BACKUP_RETENTION": "31", "BACKUP_INCLUDE_TRAFFIC": "1",
		"AUDIT_LOG_DAYS": "6", "CONN_LOG_DAYS": "91", "TRAFFIC_HISTORY_DAYS": "3651", "LISTEN": ":65536", "DATA_DIR": "../relative",
	} {
		t.Run(name, func(t *testing.T) {
			for k, v := range map[string]string{"DATA_DIR": t.TempDir(), "PANEL_URL": "https://panel.example.test", "LISTEN": ":18888", "CHECK_UPDATE": "false", "TZ": "UTC"} {
				t.Setenv(k, v)
			}
			t.Setenv(name, value)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			if err := Run(ctx, "test", "test"); err == nil || !strings.Contains(err.Error(), name) || strings.Contains(err.Error(), "user:pass") {
				t.Fatalf("expected startup error identifying %s without echoing unsafe values, got %v", name, err)
			}
		})
	}
	db := settingsDB(t)
	if _, _, err := seedTest(t, db, nil); err == nil || !strings.Contains(err.Error(), "PANEL_URL") {
		t.Fatalf("missing required address: %v", err)
	}
	if _, _, err := seedTest(t, db, map[string]string{"PANEL_URL": "https://panel.example.test", "BACKUP_RETENTION": "0"}); err == nil {
		t.Fatal("expected transactional seed failure")
	}
	var n int
	if err := db.QueryRow(`SELECT COUNT(*) FROM settings WHERE key='panel_url'`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("failed seed committed partial settings, count=%d err=%v", n, err)
	}
}

func TestPanelSettingsLiveAndAudit(t *testing.T) {
	s, token := testPanel(t)
	cfg, _, err := seedTest(t, s.db, map[string]string{"PANEL_URL": "http://old.example.test", "TRUSTED_PROXIES": "10.0.1.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	s.liveSettings.Store(cfg)
	h := s.handler()
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:1234"
	r.Header.Set("X-Forwarded-For", "192.0.2.3,10.0.0.2")
	if got := s.clientIP(r); got != "10.0.0.1" {
		t.Fatal(got)
	}
	const path = "/api/settings/panel"
	request(t, h, "GET", path, "", "", 401)
	request(t, h, "PUT", path, token, `{"panel_url":"https://example.test/?password=do-not-log","trusted_proxies":""}`, 400)
	request(t, h, "PUT", path, token, `{"panel_url":"https://example.test","trusted_proxies":"10.0.0.2,not-an-ip"}`, 400)
	request(t, h, "PUT", path, token, `{"panel_url":"https://new.example.test/panel/","trusted_proxies":"10.0.0.0/24"}`, 200)
	if got := s.clientIP(r); got != "192.0.2.3" {
		t.Fatal(got)
	}
	request(t, h, "POST", "/api/nodes", token, `{"name":"node"}`, 201)
	install := request(t, h, "GET", "/api/nodes/1/install", token, "", 200).Body.String()
	if !strings.Contains(install, "https://new.example.test/panel/agent/install.sh") || !strings.Contains(install, "--panel 'https://new.example.test/panel'") {
		t.Fatal("new install command does not use effective address")
	}
	request(t, h, "PUT", path, token, `{"panel_url":"https://new.example.test/panel","trusted_proxies":""}`, 200)
	if got := s.clientIP(r); got != "10.0.0.1" {
		t.Fatal(got)
	}
	request(t, h, "PUT", "/api/backup/auto", token, `{"enabled":true,"frequency":"daily","interval_hours":24,"daily_time":"03:00","retention":5,"include_traffic":true}`, 200)
	logs := request(t, h, "GET", "/api/logs/audit", token, "", 200).Body.String()
	if strings.Contains(logs, "do-not-log") || !strings.Contains(logs, "http://old.example.test") || !strings.Contains(logs, `\"before\"`) || !strings.Contains(logs, `\"retention\":5`) {
		t.Fatal("audit does not preserve safe previous/new settings")
	}
	cfg, ignored, err := seedTest(t, s.db, map[string]string{"PANEL_URL": "http://old.example.test", "TRUSTED_PROXIES": "10.0.0.0/24", "BACKUP_RETENTION": "3"})
	if err != nil || cfg.PanelURL != "https://new.example.test/panel" || cfg.TrustedProxies != "" || ignored["BACKUP_RETENTION"] != "5" || len(ignored) != 3 {
		t.Fatalf("settings=%+v, ignored=%v, err=%v", cfg, ignored, err)
	}
}

func TestRetentionQueriesAndCleanupFollowLiveSettings(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"node"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"rule","listen_port":30001,"remote":"example.com:443"}`, 201)
	now := time.Now()
	recent, old := now.Add(-time.Hour).Unix(), now.Add(-days(9)).Unix()
	for _, fixture := range []struct {
		query string
		args  []any
	}{
		{`INSERT INTO audit_logs (ts,ip,username,action,target_type,target_id,detail,success) VALUES (?,'','','test.fixture','','','old',1),(?,'','','test.fixture','','','recent',1)`, []any{old, recent}},
		{`INSERT INTO conn_logs (ts,rule_id,proto,src_ip,src_port) VALUES (?,1,'tcp','192.0.2.19',123),(?,1,'tcp','192.0.2.20',123)`, []any{now.Add(-days(5)).Unix(), recent}},
		{`INSERT INTO conn_ip_hourly (hour_ts,rule_id,src_ip,cnt,last_seen) VALUES (?,1,'192.0.2.19',1,?),(?,1,'192.0.2.20',1,?)`, []any{(now.Add(-days(5)).Unix() / 3600) * 3600, now.Add(-days(5)).Unix(), (recent / 3600) * 3600, recent}},
		{`INSERT INTO traffic_hourly VALUES (1,?,11,0),(1,?,22,0)`, []any{s.localHour(time.Unix(old, 0)).Unix(), s.localHour(time.Unix(recent, 0)).Unix()}},
	} {
		if _, err := s.db.Exec(fixture.query, fixture.args...); err != nil {
			t.Fatal(err)
		}
	}
	assertRange := func(wantOld bool) {
		t.Helper()
		for _, pair := range [][2]string{{"/api/logs/audit?action=test.fixture", "old"}, {"/api/logs/connections", "192.0.2.19"}, {"/api/logs/connections/top-ips?range=7d", "192.0.2.19"}, {"/api/stats/traffic?range=30d", `"up":11`}} {
			got := request(t, h, "GET", pair[0], token, "", 200).Body.String()
			if strings.Contains(got, pair[1]) != wantOld {
				t.Fatalf("%s does not honor retention, expected old records=%t", pair[0], wantOld)
			}
		}
		var ranks []rank
		w := request(t, h, "GET", "/api/stats/top?range=30d", token, "", 200)
		want := int64(22)
		if wantOld {
			want += 11
		}
		if err := json.Unmarshal(w.Body.Bytes(), &ranks); err != nil || len(ranks) != 1 || ranks[0].Up != want {
			t.Fatalf("ranking does not honor retention: %v (%v)", ranks, err)
		}
	}
	assertRange(true)
	const path = "/api/settings/retention"
	request(t, h, "PUT", path, token, `{"audit_log_days":7,"conn_log_days":0,"traffic_history_days":7}`, 400)
	request(t, h, "PUT", path, token, `{"audit_log_days":7,"conn_log_days":1,"traffic_history_days":7}`, 200)
	assertRange(false)
	s.expireHistory(t.Context(), now)
	for _, query := range []string{`SELECT count(*) FROM audit_logs WHERE action='test.fixture'`, `SELECT count(*) FROM conn_logs`, `SELECT count(*) FROM traffic_hourly`} {
		var n int
		if err := s.db.QueryRow(query).Scan(&n); err != nil || n != 1 {
			t.Fatalf("cleanup count=%d, err=%v, query=%s", n, err, query)
		}
	}
}
