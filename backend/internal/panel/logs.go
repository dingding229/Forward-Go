package panel

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"forward-go/internal/ipgeo"
	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
)

const connectionsPerRule = 100_000

type auditSpec struct{ action, kind, detail string }

var forgotAudit = auditSpec{"auth.forgot", "auth", "请求密码重置码"}

var auditRoutes = map[string]auditSpec{
	"POST /api/auth/login":               {"auth.login", "auth", "登录"},
	"POST /api/auth/register":            {"auth.register", "auth", "首次注册"},
	"POST /api/auth/reset":               {"auth.reset", "auth", "重置密码"},
	"POST /api/auth/password":            {"auth.password", "auth", "修改密码"},
	"POST /api/nodes":                    {"node.create", "node", "创建节点"},
	"PUT /api/nodes/{id}":                {"node.update", "node", "修改节点"},
	"DELETE /api/nodes/{id}":             {"node.delete", "node", "删除节点"},
	"POST /api/nodes/{id}/reset-token":   {"node.reset_token", "node", "重置节点令牌"},
	"POST /api/rules":                    {"rule.create", "rule", "创建转发规则"},
	"PUT /api/rules/{id}":                {"rule.update", "rule", "修改转发规则"},
	"DELETE /api/rules/{id}":             {"rule.delete", "rule", "删除转发规则"},
	"POST /api/rules/{id}/toggle":        {"rule.toggle", "rule", "切换规则启停"},
	"POST /api/rules/{id}/reset-traffic": {"rule.reset_traffic", "rule", "清零规则流量"},
	"POST /api/backup/export":            {"backup.export", "backup", "导出备份"},
	"POST /api/backup/import":            {"backup.import", "backup", "导入备份"},
	"PUT /api/settings/ipdata":           {"ipdata.settings", "settings", "修改 IP 数据更新设置"},
	"POST /api/settings/ipdata/update":   {"ipdata.update", "settings", "触发 IP 数据更新"},
	"PUT /api/system/update":             {"system.update.settings", "settings", "修改面板更新设置"},
	"POST /api/system/update/apply":      {"system.update.apply", "settings", "发起面板在线升级"},
	"PUT /api/settings/panel":            {"settings.panel", "settings", "修改面板设置"},
	"PUT /api/settings/retention":        {"settings.retention", "settings", "修改日志留存设置"},
	"PUT /api/backup/auto":               {"backup.auto.update", "backup", "修改自动备份配置"},
	"POST /api/backup/auto/download":     {"backup.auto.download", "backup", "下载自动备份"},
	"DELETE /api/backup/auto/{name}":     {"backup.auto.delete", "backup", "删除自动备份"},
	"POST /api/nodes/{id}/upgrade":       {"upgrade.start", "node", "发起被控更新"},
	"POST /api/nodes/upgrade":            {"upgrade.batch", "node", "批量发起被控更新"},
	"DELETE /api/logs/audit":             {"logs.clear_audit", "audit", "清理审计日志"},
	"DELETE /api/logs/connections":       {"logs.clear_connections", "connections", "清理连接日志"},
}

type auditRow struct {
	IPGeo      *ipgeo.Info `json:"ip_geo,omitempty"`
	ID         int64       `json:"id"`
	TS         int64       `json:"ts"`
	IP         string      `json:"ip"`
	Username   string      `json:"username"`
	Action     string      `json:"action"`
	TargetType string      `json:"target_type"`
	TargetID   string      `json:"target_id"`
	Detail     string      `json:"detail"`
	Success    bool        `json:"success"`
}
type auditKey struct{}

type auditEvent struct {
	id      int64
	changes []byte
}

func createdTarget(r *http.Request, id int64) {
	if event, ok := r.Context().Value(auditKey{}).(*auditEvent); ok {
		event.id = id
	}
}

// Only field-whitelisted, validated settings structs are passed by settings
// mutation handlers. Failed or unrelated requests use a fixed label.
func changedSettings[T addressSettings | retentionSettings | autoBackupConfig | ipDataConfig | systemUpdateConfig](r *http.Request, before, after T) {
	if event, ok := r.Context().Value(auditKey{}).(*auditEvent); ok {
		event.changes, _ = json.Marshal(struct {
			Before T `json:"before"`
			After  T `json:"after"`
		}{before, after})
	}
}

func writeAudit(db *sql.DB, a auditSpec, ip, name string, id int64, ok bool) {
	writeAuditContext(context.Background(), db, a, ip, name, id, ok)
}
func writeAuditContext(ctx context.Context, db *sql.DB, a auditSpec, ip, name string, id int64, ok bool) {
	insertAudit(ctx, db, a, ip, name, auditEvent{id: id}, ok)
}
func insertAudit(ctx context.Context, db *sql.DB, a auditSpec, ip, name string, event auditEvent, ok bool) {
	target := ""
	if event.id > 0 {
		target = strconv.FormatInt(event.id, 10)
	}
	detail := a.detail + "成功"
	if !ok {
		detail = a.detail + "失败"
	} else if len(event.changes) != 0 {
		detail += " " + string(event.changes)
	}
	if _, err := db.ExecContext(ctx, `INSERT INTO audit_logs(ts,ip,username,action,target_type,target_id,detail,success) VALUES(?,?,?,?,?,?,?,?)`, time.Now().Unix(), ip, name, a.action, a.kind, target, detail, ok); err != nil {
		slog.Warn("写入审计日志失败")
	}
}
func (s *server) audited(spec auditSpec, w http.ResponseWriter, r *http.Request, h endpoint) error {
	id, _ := strconv.ParseInt(r.PathValue("id"), 10, 64)
	event := auditEvent{id: id}
	ip := s.clientIP(r) // log the source as seen before a trusted-proxy change
	err := h(w, r.WithContext(context.WithValue(r.Context(), auditKey{}, &event)))
	name := ""
	if err == nil || !publicAuth(r) {
		if c, x := admin(s.db); x == nil {
			name = c.name
		}
	}
	insertAudit(context.Background(), s.db, spec, ip, name, event, err == nil)
	return err
}
func (s *server) auditUpgrade(id int64, success bool) {
	writeAudit(s.db, auditSpec{"upgrade.result", "node", "被控更新"}, "", "", id, success)
}

type logWindow struct {
	count int
	until time.Time
}

func (s *server) allowLog(r *http.Request) bool {
	ip, now := s.clientIP(r), time.Now()
	if s.authLimits.blocked(authSource(ip), now) {
		return false
	}
	s.logMu.Lock()
	defer s.logMu.Unlock()
	if s.logWindows == nil {
		s.logWindows = map[string]logWindow{}
	}
	w, ok := s.logWindows[ip]
	if ok && !now.Before(w.until) {
		delete(s.logWindows, ip)
		ok = false
	}
	if !ok {
		if len(s.logWindows) >= maxAttempts {
			sweepWindows(s.logWindows, now)
		}
		if len(s.logWindows) >= maxAttempts {
			return false
		}
		w = logWindow{until: now.Add(time.Minute)}
	}
	if w.count >= 60 {
		return false
	}
	w.count++
	s.logWindows[ip] = w
	return true
}
func sweepWindows(windows map[string]logWindow, now time.Time) {
	for ip, w := range windows {
		if !now.Before(w.until) {
			delete(windows, ip)
		}
	}
}
func queryInt(q url.Values, key string, defaultValue, minValue, maxValue int64) (int64, error) {
	list := q[key]
	if len(list) == 0 {
		return defaultValue, nil
	}
	if len(list) != 1 {
		return 0, bad(key + " 参数重复")
	}
	n, err := strconv.ParseInt(list[0], 10, 64)
	if err != nil || n < minValue || n > maxValue {
		return 0, bad(key + " 参数超出范围")
	}
	return n, nil
}

const lastUnix = 253402300799

func pageValues(q url.Values, defaultSize int64) (int64, int64, error) {
	p, err := queryInt(q, "page", 1, 1, 100000)
	if err != nil {
		return 0, 0, err
	}
	n, err := queryInt(q, "size", defaultSize, 1, 200)
	return n, (p - 1) * n, err
}

type where struct {
	sql  string
	args []any
}

func (w *where) add(constant string, args ...any) {
	w.sql += " AND " + constant
	w.args = append(w.args, args...)
}
func (w *where) bounds(q url.Values, column string, earliest int64) error {
	from, err := queryInt(q, "from", earliest, 0, lastUnix)
	if err != nil {
		return err
	}
	to, err := queryInt(q, "to", lastUnix, 0, lastUnix)
	if err != nil {
		return err
	}
	if from > to {
		return bad("from 不能晚于 to")
	}
	w.add(column+" BETWEEN ? AND ?", max(from, earliest), to)
	return nil
}
func parseIP(raw string) (string, error) {
	ip, err := netip.ParseAddr(raw)
	if err != nil || ip.Zone() != "" {
		return "", bad("IP 地址无效")
	}
	return ip.Unmap().String(), nil
}

type paged[T any] struct {
	Total int64 `json:"total"`
	Items []T   `json:"items"`
}

func queryPage[T any](r *http.Request, db *sql.DB, selectCols, from, order string, w where, n, offset int64, scan func(*sql.Rows) (T, error)) (paged[T], error) {
	out := paged[T]{Items: []T{}}
	tx, err := db.BeginTx(r.Context(), nil)
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if err := tx.QueryRowContext(r.Context(), "SELECT COUNT(*) "+from+w.sql, w.args...).Scan(&out.Total); err != nil {
		return out, err
	}
	rows, err := tx.QueryContext(r.Context(), "SELECT "+selectCols+" "+from+w.sql+order+" LIMIT ? OFFSET ?", append(w.args, n, offset)...)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		v, err := scan(rows)
		if err != nil {
			return out, err
		}
		out.Items = append(out.Items, v)
	}
	if err = rows.Err(); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

var auditAction = regexp.MustCompile(`^[a-z][a-z0-9.]{0,47}$|^[a-z][a-z0-9.]{0,46}_[a-z0-9_]{1,20}$`)

func (s *server) auditLogs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	n, off, err := pageValues(q, 50)
	if err != nil {
		return err
	}
	f := where{sql: " WHERE 1=1"}
	if err = f.bounds(q, "ts", time.Now().Add(-days(s.settings().AuditDays)).Unix()); err != nil {
		return err
	}
	if a := q.Get("action"); a != "" {
		if !auditAction.MatchString(a) {
			return bad("action 参数无效")
		}
		if strings.Contains(a, ".") {
			f.add("action=?", a)
		} else {
			f.add("action LIKE ?", a+".%")
		}
	}
	if ip := q.Get("ip"); ip != "" {
		ip, err = parseIP(ip)
		if err != nil {
			return err
		}
		f.add("ip=?", ip)
	}
	out, err := queryPage(r, s.db, "id,ts,ip,username,action,target_type,target_id,detail,success", "FROM audit_logs", " ORDER BY ts DESC,id DESC", f, n, off, func(row *sql.Rows) (a auditRow, err error) {
		err = row.Scan(&a.ID, &a.TS, &a.IP, &a.Username, &a.Action, &a.TargetType, &a.TargetID, &a.Detail, &a.Success)
		a.IPGeo = s.geo.Lookup(a.IP)
		return
	})
	if err != nil {
		return err
	}
	output(w, 200, out)
	return nil
}
func (s *server) systemLogs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	n, err := queryInt(q, "limit", 500, 1, 2000)
	if err != nil {
		return err
	}
	level := q.Get("level")
	switch level {
	case "", "info", "warn", "error":
	default:
		return bad("日志级别无效")
	}
	term := strings.ToLower(q.Get("q"))
	if len(term) > 256 {
		return bad("搜索词过长")
	}
	out := []logbuf.Entry{}
	if s.systemLog != nil {
		records := s.systemLog.Last(2000)
		for i := len(records) - 1; i >= 0 && int64(len(out)) < n; i-- {
			v := records[i]
			if level != "" && v.Level != level {
				continue
			}
			if term != "" && !strings.Contains(strings.ToLower(v.Msg), term) {
				b, _ := json.Marshal(v.Attrs)
				if !strings.Contains(strings.ToLower(string(b)), term) {
					continue
				}
			}
			out = append(out, v)
		}
	}
	output(w, 200, out)
	return nil
}

type connItem struct {
	ID    int64       `json:"id"`
	IPGeo *ipgeo.Info `json:"ip_geo,omitempty"`
	proto.ConnEvent
	RuleName string `json:"rule_name"`
	NodeName string `json:"node_name"`
}

type connPage struct {
	Items      []connItem `json:"items"`
	NextCursor string     `json:"next_cursor,omitempty"`
	HasMore    bool       `json:"has_more"`
}

type topIPItem struct {
	IPGeo *ipgeo.Info `json:"ip_geo,omitempty"`
	IP    string      `json:"ip"`
	Count int64       `json:"count"`
	Seen  int64       `json:"last_seen"`
}

type topIPCacheEntry struct {
	expires time.Time
	items   []topIPItem
}

type ruleMetaInfo struct {
	ruleName string
	nodeName string
	nodeID   int64
}

const topIPCacheTTL = 15 * time.Second

func (s *server) loadRuleMeta(ctx context.Context) (map[int64]ruleMetaInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT r.id,r.name,n.name,n.id FROM rules r JOIN nodes n ON n.id=r.node_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]ruleMetaInfo{}
	for rows.Next() {
		var id int64
		var m ruleMetaInfo
		if err := rows.Scan(&id, &m.ruleName, &m.nodeName, &m.nodeID); err != nil {
			return nil, err
		}
		out[id] = m
	}
	return out, rows.Err()
}

func parseConnCursor(raw string) (int64, int64, bool, error) {
	if raw == "" {
		return 0, 0, false, nil
	}
	a, b, ok := strings.Cut(raw, ":")
	if !ok {
		return 0, 0, false, bad("cursor 参数无效")
	}
	ts, err1 := strconv.ParseInt(a, 10, 64)
	id, err2 := strconv.ParseInt(b, 10, 64)
	if err1 != nil || err2 != nil || ts < 0 || ts > lastUnix || id < 1 {
		return 0, 0, false, bad("cursor 参数无效")
	}
	return ts, id, true, nil
}

func parseConnFilterParams(q url.Values) (nodeID, ruleID int64, ip string, err error) {
	if q.Has("node_id") {
		if nodeID, err = queryInt(q, "node_id", 0, 1, 1<<62); err != nil {
			return
		}
	}
	if q.Has("rule_id") {
		if ruleID, err = queryInt(q, "rule_id", 0, 1, 1<<62); err != nil {
			return
		}
	}
	if raw := q.Get("ip"); raw != "" {
		if ip, err = parseIP(raw); err != nil {
			return
		}
	}
	return
}

func (s *server) invalidateTopIPCache() {
	s.topIPCacheMu.Lock()
	clear(s.topIPCache)
	s.topIPCacheMu.Unlock()
}

func (s *server) queryConnRows(ctx context.Context, query string, args []any, meta map[int64]ruleMetaInfo) ([]connItem, error) {
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []connItem{}
	for rows.Next() {
		var c connItem
		if err := rows.Scan(&c.ID, &c.TS, &c.RuleID, &c.Proto, &c.SrcIP, &c.SrcPort); err != nil {
			return nil, err
		}
		if m, ok := meta[c.RuleID]; ok {
			c.RuleName = m.ruleName
			c.NodeName = m.nodeName
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *server) connectionLogs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	size, err := queryInt(q, "size", 100, 1, 200)
	if err != nil {
		return err
	}
	cursorTS, cursorID, hasCursor, err := parseConnCursor(q.Get("cursor"))
	if err != nil {
		return err
	}
	nodeID, ruleID, ip, err := parseConnFilterParams(q)
	if err != nil {
		return err
	}
	earliest := time.Now().Add(-days(s.settings().ConnDays)).Unix()
	from, err := queryInt(q, "from", earliest, 0, lastUnix)
	if err != nil {
		return err
	}
	to, err := queryInt(q, "to", lastUnix, 0, lastUnix)
	if err != nil {
		return err
	}
	if from > to {
		return bad("from 不能晚于 to")
	}
	from = max(from, earliest)

	meta, err := s.loadRuleMeta(r.Context())
	if err != nil {
		return err
	}
	if ruleID > 0 {
		m, ok := meta[ruleID]
		if !ok || (nodeID > 0 && m.nodeID != nodeID) {
			output(w, 200, connPage{Items: []connItem{}})
			return nil
		}
	}
	var nodeRules []int64
	if nodeID > 0 && ruleID == 0 {
		for id, m := range meta {
			if m.nodeID == nodeID {
				nodeRules = append(nodeRules, id)
			}
		}
		if len(nodeRules) == 0 {
			output(w, 200, connPage{Items: []connItem{}})
			return nil
		}
		if len(nodeRules) == 1 {
			ruleID = nodeRules[0]
			nodeRules = nil
		} else {
			slices.Sort(nodeRules)
		}
	}

	limit := size + 1
	var items []connItem
	if len(nodeRules) > 0 && ip == "" && len(nodeRules) <= 64 {
		// Per-rule top-K using conn_rule_ts(rule_id, ts DESC, id DESC) avoids temp B-tree sorts.
		for _, rid := range nodeRules {
			f := where{sql: " WHERE rule_id=? AND ts BETWEEN ? AND ?", args: []any{rid, from, to}}
			if hasCursor {
				f.add("(ts,id)<(?,?)", cursorTS, cursorID)
			}
			part, err := s.queryConnRows(r.Context(), "SELECT id,ts,rule_id,proto,src_ip,src_port FROM conn_logs"+f.sql+" ORDER BY ts DESC,id DESC LIMIT ?", append(f.args, limit), meta)
			if err != nil {
				return err
			}
			items = append(items, part...)
		}
		slices.SortFunc(items, func(a, b connItem) int {
			if a.TS != b.TS {
				if a.TS > b.TS {
					return -1
				}
				return 1
			}
			if a.ID > b.ID {
				return -1
			}
			if a.ID < b.ID {
				return 1
			}
			return 0
		})
	} else {
		f := where{sql: " WHERE 1=1"}
		if ruleID > 0 {
			f.add("rule_id=?", ruleID)
		} else if len(nodeRules) > 0 {
			placeholders := strings.Repeat("?,", len(nodeRules))
			placeholders = placeholders[:len(placeholders)-1]
			args := make([]any, len(nodeRules))
			for i, rid := range nodeRules {
				args[i] = rid
			}
			f.add("rule_id IN ("+placeholders+")", args...)
		}
		if ip != "" {
			f.add("src_ip=?", ip)
		}
		f.add("ts BETWEEN ? AND ?", from, to)
		if hasCursor {
			f.add("(ts,id)<(?,?)", cursorTS, cursorID)
		}
		items, err = s.queryConnRows(r.Context(), "SELECT id,ts,rule_id,proto,src_ip,src_port FROM conn_logs"+f.sql+" ORDER BY ts DESC,id DESC LIMIT ?", append(f.args, limit), meta)
		if err != nil {
			return err
		}
	}

	hasMore := int64(len(items)) > size
	if hasMore {
		items = items[:size]
	}
	for i := range items {
		items[i].IPGeo = s.geo.Lookup(items[i].SrcIP)
	}
	out := connPage{Items: items, HasMore: hasMore}
	if hasMore && len(items) > 0 {
		last := items[len(items)-1]
		out.NextCursor = fmt.Sprintf("%d:%d", last.TS, last.ID)
	}
	output(w, 200, out)
	return nil
}

func (s *server) topConnectionIPs(w http.ResponseWriter, r *http.Request) error {
	q := r.URL.Query()
	rangeKey := q.Get("range")
	age := 24 * time.Hour
	switch rangeKey {
	case "", "24h":
		rangeKey = "24h"
	case "7d":
		age = min(days(7), days(s.settings().ConnDays))
	default:
		return bad("range 仅支持 24h 或 7d")
	}
	limit, err := queryInt(q, "limit", 100, 1, 200)
	if err != nil {
		return err
	}
	nodeID, ruleID, ip, err := parseConnFilterParams(q)
	if err != nil {
		return err
	}

	connDays := s.settings().ConnDays
	cacheKey := fmt.Sprintf("%s|%d|%d|%d|%s|%d", rangeKey, connDays, nodeID, ruleID, ip, limit)
	now := time.Now()
	s.topIPCacheMu.Lock()
	if entry, ok := s.topIPCache[cacheKey]; ok && now.Before(entry.expires) {
		cached := entry.items
		s.topIPCacheMu.Unlock()
		output(w, 200, cached)
		return nil
	}
	s.topIPCacheMu.Unlock()

	meta, err := s.loadRuleMeta(r.Context())
	if err != nil {
		return err
	}
	if ruleID > 0 {
		m, ok := meta[ruleID]
		if !ok || (nodeID > 0 && m.nodeID != nodeID) {
			output(w, 200, []topIPItem{})
			return nil
		}
	}
	var nodeRules []int64
	if nodeID > 0 && ruleID == 0 {
		for id, m := range meta {
			if m.nodeID == nodeID {
				nodeRules = append(nodeRules, id)
			}
		}
		if len(nodeRules) == 0 {
			output(w, 200, []topIPItem{})
			return nil
		}
		if len(nodeRules) == 1 {
			ruleID = nodeRules[0]
			nodeRules = nil
		} else {
			slices.Sort(nodeRules)
		}
	}

	cutoffTS := now.Add(-age).Unix()
	cutoffHour := (cutoffTS / 3600) * 3600
	f := where{sql: " WHERE hour_ts>=? AND last_seen>=?", args: []any{cutoffHour, cutoffTS}}
	if ruleID > 0 {
		f.add("rule_id=?", ruleID)
	} else if len(nodeRules) > 0 {
		placeholders := strings.Repeat("?,", len(nodeRules))
		placeholders = placeholders[:len(placeholders)-1]
		args := make([]any, len(nodeRules))
		for i, rid := range nodeRules {
			args[i] = rid
		}
		f.add("rule_id IN ("+placeholders+")", args...)
	}
	if ip != "" {
		f.add("src_ip=?", ip)
	}

	rows, err := s.db.QueryContext(r.Context(), "SELECT src_ip,SUM(cnt),MAX(last_seen) FROM conn_ip_hourly"+f.sql+" GROUP BY src_ip ORDER BY SUM(cnt) DESC,MAX(last_seen) DESC,src_ip LIMIT ?", append(f.args, limit)...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []topIPItem{}
	for rows.Next() {
		var i topIPItem
		if err := rows.Scan(&i.IP, &i.Count, &i.Seen); err != nil {
			return err
		}
		i.IPGeo = s.geo.Lookup(i.IP)
		out = append(out, i)
	}
	if err = rows.Err(); err != nil {
		return err
	}

	s.topIPCacheMu.Lock()
	if s.topIPCache == nil {
		s.topIPCache = map[string]topIPCacheEntry{}
	}
	if len(s.topIPCache) >= 64 {
		for k, v := range s.topIPCache {
			if !now.Before(v.expires) {
				delete(s.topIPCache, k)
			}
		}
		if len(s.topIPCache) >= 64 {
			clear(s.topIPCache)
		}
	}
	s.topIPCache[cacheKey] = topIPCacheEntry{expires: now.Add(topIPCacheTTL), items: out}
	s.topIPCacheMu.Unlock()

	output(w, 200, out)
	return nil
}
func (s *server) clearLogs(kind string) endpoint {
	return func(w http.ResponseWriter, r *http.Request) error {
		// An omitted boundary means 'before now', not unqualified deletion.
		before, err := queryInt(r.URL.Query(), "before", time.Now().Unix(), 1, lastUnix)
		if err != nil {
			return err
		}
		stmt := `DELETE FROM audit_logs WHERE ts<?`
		if kind == "connections" {
			stmt = `DELETE FROM conn_logs WHERE ts<?`
		}
		res, err := s.db.ExecContext(r.Context(), stmt, before)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if kind == "connections" {
			_, _ = s.db.ExecContext(r.Context(), `DELETE FROM conn_ip_hourly WHERE hour_ts<?`, (before/3600)*3600)
			s.invalidateTopIPCache()
		}
		output(w, 200, map[string]any{"ok": true, "deleted": n})
		return nil
	}
}

type connHourlyKey struct {
	hour   int64
	ruleID int64
	srcIP  string
}
type connHourlyAgg struct {
	cnt      int64
	lastSeen int64
}

func storeConnections(tx *sql.Tx, node int64, report proto.Report, now time.Time, low int64) error {
	if len(report.Conns) > proto.MaxConnBatch || report.ConnsDropped < 0 {
		return errors.New("无效连接日志批次")
	}
	if len(report.Conns) > 0 {
		ins, err := tx.Prepare(`INSERT INTO conn_logs(ts,rule_id,proto,src_ip,src_port) SELECT ?,id,?,?,? FROM rules WHERE id=? AND node_id=? AND enabled=1 AND conn_log=1 AND protocol IN (?,'tcp+udp')`)
		if err != nil {
			return err
		}
		defer ins.Close()
		touched := map[int64]bool{}
		hourly := map[connHourlyKey]connHourlyAgg{}
		high := now.Add(5 * time.Minute).Unix()
		for _, v := range report.Conns {
			if v.TS < low || v.TS > high || v.RuleID < 1 || v.SrcPort == 0 || v.Proto != "tcp" && v.Proto != "udp" {
				continue
			}
			ip, err := parseIP(v.SrcIP)
			if err != nil {
				continue
			}
			res, err := ins.Exec(v.TS, v.Proto, ip, v.SrcPort, v.RuleID, node, v.Proto)
			if err != nil {
				return err
			}
			n, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if n > 0 {
				touched[v.RuleID] = true
				k := connHourlyKey{(v.TS / 3600) * 3600, v.RuleID, ip}
				agg := hourly[k]
				agg.cnt++
				if v.TS > agg.lastSeen {
					agg.lastSeen = v.TS
				}
				hourly[k] = agg
			}
		}
		if len(hourly) > 0 {
			up, err := tx.Prepare(`INSERT INTO conn_ip_hourly(hour_ts,rule_id,src_ip,cnt,last_seen) VALUES(?,?,?,?,?) ON CONFLICT(hour_ts,rule_id,src_ip) DO UPDATE SET cnt=cnt+excluded.cnt,last_seen=MAX(last_seen,excluded.last_seen)`)
			if err != nil {
				return err
			}
			defer up.Close()
			for k, agg := range hourly {
				if _, err := up.Exec(k.hour, k.ruleID, k.srcIP, agg.cnt, agg.lastSeen); err != nil {
					return err
				}
			}
		}
		for id := range touched {
			if err := trimRuleConnections(tx, id, connectionsPerRule); err != nil {
				return err
			}
		}
	}
	if report.ConnsDropped > 0 {
		_, err := tx.Exec(`UPDATE nodes SET conns_dropped=conns_dropped+MIN(?,9223372036854775807-conns_dropped) WHERE id=?`, report.ConnsDropped, node)
		return err
	}
	return nil
}
func trimRuleConnections(tx *sql.Tx, id int64, limit int) error {
	_, err := tx.Exec(`DELETE FROM conn_logs WHERE rule_id=? AND (ts,id)<(SELECT ts,id FROM conn_logs WHERE rule_id=? ORDER BY ts DESC,id DESC LIMIT 1 OFFSET ?)`, id, id, limit-1)
	return err
}
func (s *server) expireHistory(ctx context.Context, now time.Time) {
	cfg := s.settings()
	for _, job := range []struct {
		sql string
		age time.Duration
	}{
		{`DELETE FROM audit_logs WHERE id IN (SELECT id FROM audit_logs WHERE ts<? ORDER BY ts LIMIT 10000)`, days(cfg.AuditDays)},
		{`DELETE FROM conn_logs WHERE id IN (SELECT id FROM conn_logs WHERE ts<? ORDER BY ts LIMIT 10000)`, days(cfg.ConnDays)},
		{`DELETE FROM conn_ip_hourly WHERE (hour_ts,rule_id,src_ip) IN (SELECT hour_ts,rule_id,src_ip FROM conn_ip_hourly WHERE hour_ts<? ORDER BY hour_ts LIMIT 10000)`, days(cfg.ConnDays) + time.Hour},
		{`DELETE FROM health_history WHERE rowid IN (SELECT rowid FROM health_history WHERE bucket<? ORDER BY bucket LIMIT 10000)`, healthAge},
		{`DELETE FROM traffic_hourly WHERE (rule_id,hour_ts) IN (SELECT rule_id,hour_ts FROM traffic_hourly WHERE hour_ts<? ORDER BY hour_ts LIMIT 10000)`, days(cfg.TrafficDays)},
	} {
		for ctx.Err() == nil {
			res, err := s.db.ExecContext(ctx, job.sql, now.Add(-job.age).Unix())
			if err != nil {
				if ctx.Err() == nil {
					slog.Warn("历史数据清理失败", "error", err)
				}
				break
			}
			n, err := res.RowsAffected()
			if err != nil || n < 10000 {
				break
			}
		}
	}
}
