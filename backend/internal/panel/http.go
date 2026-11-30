package panel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"forward-go/internal/ipgeo"
	"forward-go/internal/logbuf"
	"forward-go/internal/panelupdate"
	"forward-go/web"
)

const defaultDataDir = "/var/lib/forward-go"

func (s *server) coreVersion() string {
	return s.agentVersion
}

type server struct {
	geo                           *ipgeo.Resolver
	db                            *sql.DB
	version, agentVersion, secret string
	settingsMu                    sync.Mutex // serializes settings persistence and live publication
	liveSettings                  atomic.Pointer[runtimeSettings]
	autoProxies                   atomic.Pointer[autoProxySnapshot]
	authStateMu                   sync.Mutex // protects setup and reset state, not credential hashing
	setupHash                     [32]byte
	setupReady                    bool
	code                          resetCode
	lastCode                      time.Time
	distribution                  agentAssets
	zone                          *time.Location
	mu                            sync.Mutex // serializes agent ownership, rule changes and reports
	peers                         map[int64]*peer
	authLimits                    authLimiter
	forgotWindows                 map[string]logWindow
	logMu                         sync.Mutex
	systemLog                     *logbuf.Ring[logbuf.Entry]
	logWindows                    map[string]logWindow
	topIPCacheMu                  sync.Mutex
	topIPCache                    map[string]topIPCacheEntry
	changelog                     []changelogEntry
	releaseInfo                   releaseCache
	autoBackup                    *autoBackupRunner
	ipData                        *ipDataManager
	updater                       *systemUpdater
}

type apiError struct {
	code    int
	message string
}

func (e *apiError) Error() string { return e.message }
func bad(msg string) error        { return &apiError{400, msg} }
func missing(msg string) error    { return &apiError{404, msg} }
func output(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func respondError(w http.ResponseWriter, err error) {
	var e *apiError
	if !errors.As(err, &e) {
		slog.Error("API 内部错误", "error", err)
		e = &apiError{500, "服务器内部错误"}
	}
	output(w, e.code, map[string]string{"error": e.message})
}
func decode(w http.ResponseWriter, r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20))
	if err := d.Decode(v); err != nil {
		return decodeError(err, "请求必须是有效的 JSON")
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return decodeError(err, "请求只能包含一个 JSON 对象")
	}
	return nil
}
func idFor(r *http.Request) (int64, error) { return parseID(r.PathValue("id")) }
func parseID(value string) (int64, error) {
	id, err := strconv.ParseInt(value, 10, 64)
	if err != nil || id < 1 {
		return 0, bad("ID 必须为正整数")
	}
	return id, nil
}
func decodeError(err error, msg string) error {
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return &apiError{413, "请求体超出允许大小"}
	}
	return bad(msg)
}
func proxyPrefixes(s string) ([]netip.Prefix, error) {
	invalid := bad("可信代理必须是合法的 IP 或 CIDR，多个地址用逗号分隔")
	if len(s) > 4096 || strings.ContainsAny(s, "\r\n") {
		return nil, invalid
	}
	if strings.TrimSpace(s) == "" {
		return nil, nil
	}
	var items []string
	for _, entry := range strings.Split(s, ",") {
		// Older deployments also accepted whitespace-delimited lists.
		fields := strings.Fields(entry)
		if len(fields) == 0 {
			return nil, invalid
		}
		items = append(items, fields...)
	}
	var out []netip.Prefix
	for _, item := range items {
		if ip, err := netip.ParseAddr(item); err == nil && ip.Zone() == "" {
			out = append(out, netip.PrefixFrom(ip, ip.BitLen()))
			continue
		}
		prefix, err := netip.ParsePrefix(item)
		if err != nil {
			return nil, invalid
		}
		out = append(out, prefix)
	}
	return out, nil
}
func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
}
func publicAuth(r *http.Request) bool {
	if r.Method == http.MethodGet {
		return r.URL.Path == "/api/auth/status"
	}
	if r.Method != http.MethodPost {
		return false
	}
	switch r.URL.Path {
	case "/api/auth/login", "/api/auth/register", "/api/auth/forgot", "/api/auth/reset":
		return true
	}
	return false
}

type endpoint func(http.ResponseWriter, *http.Request) error

func (s *server) handler() http.Handler {
	api := http.NewServeMux()
	register := func(path string, methods map[string]endpoint) {
		api.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			h := methods[r.Method]
			if h == nil {
				allow := make([]string, 0, len(methods))
				for m := range methods {
					allow = append(allow, m)
				}
				sort.Strings(allow)
				w.Header().Set("Allow", strings.Join(allow, ", "))
				respondError(w, &apiError{405, "不支持此请求方法"})
				return
			}
			var err error
			if spec, ok := auditRoutes[r.Method+" "+path]; ok {
				err = s.audited(spec, w, r, h)
			} else {
				err = h(w, r)
			}
			if err != nil && !errors.Is(err, backupStreamFailed) {
				respondError(w, err)
			}
		})
	}
	register("/api/auth/status", map[string]endpoint{"GET": s.authStatus})
	register("/api/auth/register", map[string]endpoint{"POST": s.register})
	register("/api/auth/forgot", map[string]endpoint{"POST": s.forgot})
	register("/api/auth/reset", map[string]endpoint{"POST": s.reset})
	register("/api/backup/export", map[string]endpoint{"POST": s.exportBackup})
	register("/api/backup/import", map[string]endpoint{"POST": s.importBackup})
	register("/api/backup/auto", map[string]endpoint{"GET": s.getAutoBackup, "PUT": s.putAutoBackup})
	register("/api/backup/auto/run", map[string]endpoint{"POST": s.runAutoBackup})
	register("/api/backup/auto/download", map[string]endpoint{"POST": s.downloadAutoBackup})
	register("/api/backup/auto/{name}", map[string]endpoint{"DELETE": s.deleteAutoBackup})
	register("/api/nodes/upgrade", map[string]endpoint{"POST": s.upgradeNodes})
	register("/api/nodes/{id}/upgrade", map[string]endpoint{"POST": s.upgradeNode})
	register("/api/auth/login", map[string]endpoint{"POST": s.login})
	register("/api/auth/password", map[string]endpoint{"POST": s.password})
	register("/api/auth/me", map[string]endpoint{"GET": func(w http.ResponseWriter, r *http.Request) error {
		c, err := admin(s.db)
		if err != nil {
			return err
		}
		output(w, 200, map[string]string{"username": c.name})
		return nil
	}})
	register("/api/nodes", map[string]endpoint{"GET": s.listNodes, "POST": s.createNode})
	register("/api/nodes/{id}", map[string]endpoint{"GET": s.getNode, "PUT": s.updateNode, "DELETE": s.deleteNode})
	register("/api/nodes/{id}/install", map[string]endpoint{"GET": s.install})
	register("/api/nodes/{id}/reset-token", map[string]endpoint{"POST": s.resetToken})
	register("/api/rules", map[string]endpoint{"GET": s.listRules, "POST": s.createRule})
	register("/api/rules/{id}", map[string]endpoint{"PUT": s.updateRule, "DELETE": s.deleteRule})
	register("/api/rules/{id}/health", map[string]endpoint{"GET": s.ruleHealth})
	register("/api/rules/{id}/toggle", map[string]endpoint{"POST": s.toggleRule})
	register("/api/rules/{id}/reset-traffic", map[string]endpoint{"POST": s.resetTraffic})
	register("/api/stats/overview", map[string]endpoint{"GET": s.overview})
	register("/api/stats/traffic", map[string]endpoint{"GET": s.traffic})
	register("/api/stats/top", map[string]endpoint{"GET": s.top})
	register("/api/logs/audit", map[string]endpoint{"GET": s.auditLogs, "DELETE": s.clearLogs("audit")})
	register("/api/logs/system", map[string]endpoint{"GET": s.systemLogs})
	register("/api/logs/connections", map[string]endpoint{"GET": s.connectionLogs, "DELETE": s.clearLogs("connections")})
	register("/api/logs/connections/top-ips", map[string]endpoint{"GET": s.topConnectionIPs})
	register("/api/nodes/{id}/logs", map[string]endpoint{"GET": s.nodeLogs})
	register("/api/settings/panel", map[string]endpoint{"GET": s.getAddressSettings, "PUT": s.putAddressSettings})
	register("/api/settings/retention", map[string]endpoint{"GET": s.getRetentionSettings, "PUT": s.putRetentionSettings})
	register("/api/system/info", map[string]endpoint{"GET": s.systemInfo})
	register("/api/settings/ipdata", map[string]endpoint{"GET": s.getIPData, "PUT": s.putIPData})
	register("/api/settings/ipdata/update", map[string]endpoint{"POST": s.startIPData})
	register("/api/system/update", map[string]endpoint{"GET": s.getSystemUpdate, "PUT": s.putSystemUpdate})
	register("/api/system/update/check", map[string]endpoint{"POST": s.checkSystemUpdate})
	register("/api/system/update/apply", map[string]endpoint{"POST": s.applySystemUpdate})
	register("/api/system/changelog", map[string]endpoint{"GET": s.systemChangelog})
	api.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { respondError(w, missing("接口不存在")) })
	static := web.Handler()
	distribution := s.agentDistribution()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w)
		if r.URL.Path == "/agent/whoami" {
			if err := s.agentWhoami(w, r); err != nil {
				respondError(w, err)
			}
			return
		}
		if r.URL.Path == "/api/agent/ws" {
			if r.Method != http.MethodGet {
				w.Header().Set("Allow", "GET")
				respondError(w, &apiError{405, "不支持此请求方法"})
				return
			}
			s.agentWS(w, r)
			return
		}
		if r.URL.Path == "/api" || strings.HasPrefix(r.URL.Path, "/api/") {
			if !publicAuth(r) && !s.verify(bearer(r)) {
				respondError(w, &apiError{401, "请先登录"})
				return
			}
			isLogs := strings.HasPrefix(r.URL.Path, "/api/logs/") || (strings.HasPrefix(r.URL.Path, "/api/nodes/") && strings.HasSuffix(r.URL.Path, "/logs"))
			if (isLogs || (strings.HasPrefix(r.URL.Path, "/api/rules/") && strings.HasSuffix(r.URL.Path, "/health"))) && !s.allowLog(r) {
				respondError(w, &apiError{429, "日志请求过于频繁"})
				return
			}
			api.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/agent" || strings.HasPrefix(r.URL.Path, "/agent/") {
			distribution.ServeHTTP(w, r)
			return
		}
		static.ServeHTTP(w, r)
	})
}

func runPanel(ctx context.Context, version, agentVersion string, boot Boot) error {
	ctx, cancelRun := context.WithCancel(ctx)
	defer cancelRun()
	store := logbuf.New[logbuf.Entry](2000)
	slog.SetDefault(slog.New(logbuf.Tee(slog.NewTextHandler(os.Stdout, nil), store)))
	zone, err := time.LoadLocation(env("TZ", "Asia/Shanghai"))
	if err != nil {
		return fmt.Errorf("TZ 无效: %w", err)
	}
	listen, err := listenAddress()
	if err != nil {
		return err
	}
	data, err := panelDataDir()
	if err != nil {
		return err
	}
	db, err := openDB(data)
	if err != nil {
		return fmt.Errorf("DATA_DIR 打开面板数据库失败: %w", err)
	}
	defer db.Close()
	secret, err := jwtSecret(db)
	if err != nil {
		return err
	}
	s := &server{db: db, version: version, agentVersion: agentVersion, secret: secret, zone: zone, systemLog: store, peers: map[int64]*peer{}}
	if err = s.loadSettings(ctx); err != nil {
		return err
	}
	if boot.Installed != nil {
		s.distribution = agentAssets{boot.Installed.Distribution}
		s.changelog, err = readChangelog(bytes.NewReader(boot.Installed.Changelog))
	} else {
		s.changelog, err = loadChangelog()
	}
	if err != nil {
		slog.Warn("读取版本更新日志失败", "error", err)
	}

	if _, err = admin(db); errors.Is(err, sql.ErrNoRows) {
		key, err := randomHex(16)
		if err != nil {
			return err
		}
		s.setupHash = sha256.Sum256([]byte(key))
		s.setupReady = true
		slog.Info("[Forward-Go] 首次注册密钥: " + key + "（仅在完成注册前有效）")
	} else if err != nil {
		return err
	}
	if _, err = db.Exec(`UPDATE rules SET status='pending',status_msg=''`); err != nil {
		return err
	}
	geo, geoErr := ipgeo.OpenUpdater("/opt/ipgeo", filepath.Join(data, "ipgeo"))
	s.geo = geo.Resolver
	defer s.geo.Close()
	if s.ipData, err = newIPData(ctx, s, geo); err != nil {
		return err
	}
	if geoErr != nil {
		slog.Warn("打开下载的 IP 数据失败，继续使用可用数据", "error", geoErr)
		s.ipData.status.Error = geoErr.Error()
	}
	var restarting atomic.Bool
	if s.updater, err = newSystemUpdater(ctx, s, data, boot, func() { restarting.Store(true); cancelRun() }); err != nil {
		return err
	}
	listener, err := net.Listen("tcp", listen)
	if err != nil {
		return fmt.Errorf("LISTEN 启动监听失败: %w", err)
	}
	defer listener.Close()
	if boot.Ready != nil {
		if err = boot.Ready(); err != nil {
			return err
		}
	}
	s.ipData.schedule()
	s.updater.schedule()
	h := &http.Server{Addr: listen, Handler: s.handler(), ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 60 * time.Second, MaxHeaderBytes: 32 << 10}
	routes := os.DirFS(proxyRouteDir)
	var proxyWarnings routeWarningState
	proxyWarnings.report(slog.Default(), s.updateAutoProxies(routes))
	proxiesStopped := make(chan struct{})
	go func() { defer close(proxiesStopped); s.refreshAutoProxies(ctx, routes, proxyWarnings) }()
	s.autoBackup = newAutoBackup(ctx, data, time.Now())
	backupStopped := make(chan struct{})
	go func() { defer close(backupStopped); s.scheduleAutoBackups() }()
	shutdown := make(chan struct{})
	maintenance := make(chan struct{})
	go func() { defer close(maintenance); s.maintain(ctx) }()
	go func() {
		defer close(shutdown)
		<-ctx.Done()
		s.mu.Lock()
		for _, p := range s.peers {
			p.conn.Close()
		}
		s.mu.Unlock()
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = h.Shutdown(c)
	}()
	slog.Info("[Forward-Go] 面板启动", "listen", h.Addr, "version", version)
	err = h.Serve(listener)
	cancelRun()
	<-backupStopped
	s.autoBackup.wait()
	<-shutdown
	<-maintenance
	<-proxiesStopped
	s.ipData.wg.Wait()
	s.updater.wg.Wait()
	if restarting.Load() {
		return panelupdate.ErrRestart
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return fmt.Errorf("LISTEN 启动监听失败: %w", err)
}

func (s *server) maintain(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		now := time.Now()
		s.expireUpgrades(ctx, now)
		s.expireHistory(ctx, now)
		s.authLimits.sweep(now)
		s.authStateMu.Lock()
		sweepWindows(s.forgotWindows, now)
		s.authStateMu.Unlock()
		s.logMu.Lock()
		sweepWindows(s.logWindows, now)
		s.logMu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
