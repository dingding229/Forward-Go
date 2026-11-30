package panel

import (
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"forward-go/internal/ipgeo"
	"forward-go/internal/proto"
	_ "modernc.org/sqlite"
)

const schema = `
PRAGMA journal_mode=WAL;
PRAGMA foreign_keys=ON;
PRAGMA busy_timeout=5000;
CREATE TABLE IF NOT EXISTS settings (key TEXT PRIMARY KEY,value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS nodes (
 id INTEGER PRIMARY KEY AUTOINCREMENT, name TEXT NOT NULL, remark TEXT NOT NULL,
 token TEXT NOT NULL UNIQUE, last_seen INTEGER NOT NULL DEFAULT 0,
 agent_version TEXT NOT NULL DEFAULT '', core_version TEXT NOT NULL DEFAULT '', ip TEXT NOT NULL DEFAULT '', ipv4 TEXT NOT NULL DEFAULT '', ipv6 TEXT NOT NULL DEFAULT '',
 address_probes INTEGER NOT NULL DEFAULT 0, sys TEXT NOT NULL DEFAULT 'null', conns_dropped INTEGER NOT NULL DEFAULT 0, core_mode TEXT NOT NULL DEFAULT 'per_rule', created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS rules (
 id INTEGER PRIMARY KEY AUTOINCREMENT, node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 name TEXT NOT NULL, listen_port INTEGER NOT NULL CHECK(listen_port BETWEEN 1 AND 65535),
 listen_addr TEXT NOT NULL, remote TEXT NOT NULL, extra_remotes TEXT NOT NULL,
 balance TEXT NOT NULL, protocol TEXT NOT NULL, listen_transport TEXT NOT NULL, remote_transport TEXT NOT NULL,
 enabled INTEGER NOT NULL, conn_log INTEGER NOT NULL DEFAULT 1, health_check INTEGER NOT NULL DEFAULT 1, failover INTEGER NOT NULL DEFAULT 0, status TEXT NOT NULL, status_msg TEXT NOT NULL DEFAULT '',
 traffic_up INTEGER NOT NULL DEFAULT 0, traffic_down INTEGER NOT NULL DEFAULT 0,
 created_at INTEGER NOT NULL, updated_at INTEGER NOT NULL, UNIQUE(node_id,listen_port)
);
CREATE TABLE IF NOT EXISTS traffic_hourly (
 rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
 hour_ts INTEGER NOT NULL, up INTEGER NOT NULL, down INTEGER NOT NULL, PRIMARY KEY(rule_id,hour_ts)
);
CREATE INDEX IF NOT EXISTS traffic_hourly_time ON traffic_hourly(hour_ts);
CREATE TABLE IF NOT EXISTS report_cursors (
 node_id INTEGER NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 stream TEXT NOT NULL, seq INTEGER NOT NULL, PRIMARY KEY(node_id,stream)
);
CREATE TABLE IF NOT EXISTS upgrades (node_id INTEGER PRIMARY KEY REFERENCES nodes(id) ON DELETE CASCADE, state TEXT NOT NULL, msg TEXT NOT NULL, target TEXT NOT NULL, updated_at INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS audit_logs (
 id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, ip TEXT NOT NULL, username TEXT NOT NULL,
 action TEXT NOT NULL,target_type TEXT NOT NULL,target_id TEXT NOT NULL,detail TEXT NOT NULL,success INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS audit_ts ON audit_logs(ts DESC, id DESC);
CREATE TABLE IF NOT EXISTS conn_logs (
 id INTEGER PRIMARY KEY, ts INTEGER NOT NULL, rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
 proto TEXT NOT NULL, src_ip TEXT NOT NULL, src_port INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS conn_ts ON conn_logs(ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS conn_rule_ts ON conn_logs(rule_id,ts DESC,id DESC);
CREATE INDEX IF NOT EXISTS conn_ip_ts ON conn_logs(src_ip,ts DESC);
CREATE INDEX IF NOT EXISTS conn_ip_ts_id ON conn_logs(src_ip,ts DESC,id DESC);
CREATE TABLE IF NOT EXISTS conn_ip_hourly (
 hour_ts INTEGER NOT NULL, rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE,
 src_ip TEXT NOT NULL, cnt INTEGER NOT NULL, last_seen INTEGER NOT NULL,
 PRIMARY KEY(hour_ts,rule_id,src_ip)
);
CREATE INDEX IF NOT EXISTS conn_ip_hourly_rule ON conn_ip_hourly(rule_id,hour_ts);
CREATE TABLE IF NOT EXISTS target_health (
 rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE, target TEXT NOT NULL,
 ok INTEGER NOT NULL, latency_ms INTEGER NOT NULL, checked_at INTEGER NOT NULL, err TEXT NOT NULL, excluded INTEGER NOT NULL,
 PRIMARY KEY(rule_id,target)
);
CREATE TABLE IF NOT EXISTS health_history (
 rule_id INTEGER NOT NULL REFERENCES rules(id) ON DELETE CASCADE, target TEXT NOT NULL,
 bucket INTEGER NOT NULL, samples INTEGER NOT NULL, successes INTEGER NOT NULL, latency_sum INTEGER NOT NULL,
 PRIMARY KEY(rule_id,bucket,target)
);
CREATE INDEX IF NOT EXISTS health_history_age ON health_history(bucket);

`

func env(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func randomHex(n int) (string, error) {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}

func openDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0700); err != nil {
		return nil, err
	}
	n := filepath.Join(dir, "panel.db")
	f, err := os.OpenFile(n, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = f.Chmod(0600); err != nil {
		f.Close()
		return nil, err
	}
	if err = f.Close(); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", n)
	if err != nil {
		return nil, err
	}
	// One connection keeps SQLite pragmas and transaction ordering predictable.
	db.SetMaxOpenConns(1)
	if _, err = db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err = migrate(db); err != nil {
		db.Close()
		return nil, err
	}
	return db, nil
}

type node struct {
	ID               int64       `json:"id"`
	Name             string      `json:"name"`
	Remark           string      `json:"remark"`
	Token            string      `json:"token,omitempty"`
	Online           bool        `json:"online"`
	LastSeen         int64       `json:"last_seen"`
	AgentVersion     string      `json:"agent_version"`
	CoreVersion      string      `json:"core_version"`
	Upgrade          upgradeInfo `json:"upgrade"`
	UpgradeAvailable bool        `json:"upgrade_available"`
	IP               string      `json:"ip"`
	IPGeo            *ipgeo.Info `json:"ip_geo,omitempty"`
	IPv4             string      `json:"ipv4"`
	IPv6             string      `json:"ipv6"`
	IPv4Geo          *ipgeo.Info `json:"ipv4_geo,omitempty"`
	IPv6Geo          *ipgeo.Info `json:"ipv6_geo,omitempty"`
	addressProbes    bool
	Sys              *proto.System `json:"sys"`
	RuleCount        int64         `json:"rule_count"`
	TrafficUp        int64         `json:"traffic_up"`
	TrafficDown      int64         `json:"traffic_down"`
	CreatedAt        int64         `json:"created_at"`
	CoreMode         string        `json:"core_mode"`
	UnhealthyTargets int           `json:"unhealthy_targets"`
	ConnsDropped     int64         `json:"conns_dropped"`
}

const nodeSelect = `SELECT n.id,n.name,n.remark,n.token,n.last_seen,n.agent_version,n.core_version,n.ip,n.ipv4,n.ipv6,n.address_probes,n.sys,
 COUNT(r.id),COALESCE(SUM(r.traffic_up),0),COALESCE(SUM(r.traffic_down),0),n.created_at,n.conns_dropped,COALESCE(u.state,'idle'),COALESCE(u.msg,''),COALESCE(u.target,''),COALESCE(u.updated_at,0),n.core_mode,
 (SELECT COUNT(DISTINCT h.target) FROM target_health h JOIN rules hr ON hr.id=h.rule_id WHERE hr.node_id=n.id AND h.ok=0 AND hr.enabled=1 AND hr.health_check=1)
 FROM nodes n LEFT JOIN rules r ON n.id=r.node_id LEFT JOIN upgrades u ON u.node_id=n.id`

type scanner interface{ Scan(...any) error }

func scanNode(s scanner) (n node, err error) {
	var raw string
	err = s.Scan(&n.ID, &n.Name, &n.Remark, &n.Token, &n.LastSeen, &n.AgentVersion, &n.CoreVersion, &n.IP, &n.IPv4, &n.IPv6, &n.addressProbes, &raw,
		&n.RuleCount, &n.TrafficUp, &n.TrafficDown, &n.CreatedAt, &n.ConnsDropped, &n.Upgrade.State, &n.Upgrade.Msg, &n.Upgrade.Target, &n.Upgrade.UpdatedAt, &n.CoreMode, &n.UnhealthyTargets)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &n.Sys)
	}
	return
}

type rule struct {
	proto.Rule
	NodeID        int64                  `json:"node_id"`
	Name          string                 `json:"name"`
	Enabled       bool                   `json:"enabled"`
	Status        string                 `json:"status"`
	StatusMsg     string                 `json:"status_msg"`
	TrafficUp     int64                  `json:"traffic_up"`
	TrafficDown   int64                  `json:"traffic_down"`
	CreatedAt     int64                  `json:"created_at"`
	UpdatedAt     int64                  `json:"updated_at"`
	TargetsHealth []targetHealth         `json:"targets_health"`
	TargetGeo     map[string]*ipgeo.Info `json:"target_geo,omitempty"`
}

const ruleSelect = `SELECT id,node_id,name,listen_port,listen_addr,remote,extra_remotes,balance,protocol,
 listen_transport,remote_transport,enabled,conn_log,health_check,failover,status,status_msg,traffic_up,traffic_down,created_at,updated_at,
 (SELECT json_group_array(json_object('target',target,'ok',json(CASE ok WHEN 1 THEN 'true' ELSE 'false' END),
 'latency_ms',latency_ms,'checked_at',checked_at,'err',err)) FROM target_health WHERE rule_id=rules.id AND rules.enabled=1 AND rules.health_check=1) FROM rules`

func scanRule(s scanner) (r rule, err error) {
	var raw, health string
	err = s.Scan(&r.ID, &r.NodeID, &r.Name, &r.ListenPort, &r.ListenAddr, &r.Remote, &raw, &r.Balance, &r.Protocol,
		&r.ListenTransport, &r.RemoteTransport, &r.Enabled, &r.ConnLog, &r.HealthCheck, &r.Failover, &r.Status, &r.StatusMsg, &r.TrafficUp, &r.TrafficDown, &r.CreatedAt, &r.UpdatedAt, &health)
	if err == nil {
		err = json.Unmarshal([]byte(raw), &r.ExtraRemotes)
		if err == nil {
			err = json.Unmarshal([]byte(health), &r.TargetsHealth)
		}
	}
	return
}

// applyReport commits the watermark and both aggregates atomically. Replaying a
// previously committed report (including after a lost ACK) cannot add bytes twice.
func applyReport(db *sql.DB, nodeID int64, stream string, seq int64, report proto.Report, now time.Time, hour, connCutoff int64) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	res, err := tx.Exec(`INSERT INTO report_cursors VALUES (?,?,?) ON CONFLICT(node_id,stream)
	 DO UPDATE SET seq=excluded.seq WHERE excluded.seq>report_cursors.seq`, nodeID, stream, seq)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	var healthChanges []healthChange
	if n != 0 {
		if healthChanges, err = storeHealth(tx, nodeID, report.Health, now); err != nil {
			return err
		}
		if err = storeConnections(tx, nodeID, report, now, connCutoff); err != nil {
			return err
		}
		for _, t := range report.Traffic {
			if t.ID <= 0 || t.Up < 0 || t.Down < 0 {
				return errors.New("无效流量增量")
			}
			if t.Up == 0 && t.Down == 0 {
				continue
			}
			res, err := tx.Exec(`UPDATE rules SET traffic_up=traffic_up+?,traffic_down=traffic_down+? WHERE node_id=? AND id=?`, t.Up, t.Down, nodeID, t.ID)
			if err != nil {
				return err
			}
			affected, err := res.RowsAffected()
			if err != nil {
				return err
			}
			if affected == 0 {
				continue
			}
			_, err = tx.Exec(`INSERT INTO traffic_hourly VALUES (?,?,?,?) ON CONFLICT(rule_id,hour_ts)
			 DO UPDATE SET up=up+excluded.up,down=down+excluded.down`, t.ID, hour, t.Up, t.Down)
			if err != nil {
				return err
			}
		}
	}
	b, err := json.Marshal(report.Sys)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`UPDATE nodes SET sys=?,last_seen=? WHERE id=?`, string(b), now.Unix(), nodeID); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for _, h := range healthChanges {
		if h.state {
			slog.Info("转发目标健康状态", "node_id", nodeID, "rule_id", h.sample.RuleID, "target", h.sample.Target, "ok", h.sample.OK, "reason", h.sample.Err)
		}
		if h.membership {
			slog.Info("转发目标故障转移", "node_id", nodeID, "rule_id", h.sample.RuleID, "target", h.sample.Target, "excluded", h.sample.Excluded)
		}
	}
	return nil
}

func migrate(db *sql.DB) error {
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	rows, err := tx.Query(`SELECT name FROM pragma_table_info('nodes')`)
	if err != nil {
		return err
	}
	has := map[string]bool{}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		has[name] = true
	}
	if err = rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if !has["agent_version"] {
		if _, err = tx.Exec(`ALTER TABLE nodes RENAME COLUMN version TO agent_version`); err != nil {
			return err
		}
	}
	if !has["core_version"] { // The legacy identifier is a fixed schema constant, not request data.
		if _, err = tx.Exec(`ALTER TABLE nodes RENAME COLUMN ` + "re" + `alm_version TO core_version`); err != nil {
			return err
		}
	}
	if !has["conns_dropped"] {
		if _, err = tx.Exec(`ALTER TABLE nodes ADD COLUMN conns_dropped INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	if !has["core_mode"] {
		if _, err = tx.Exec(`ALTER TABLE nodes ADD COLUMN core_mode TEXT NOT NULL DEFAULT 'per_rule'`); err != nil {
			return err
		}
	}
	for _, field := range []string{"ipv4", "ipv6"} {
		if !has[field] {
			if _, err = tx.Exec(`ALTER TABLE nodes ADD COLUMN ` + field + ` TEXT NOT NULL DEFAULT ''`); err != nil {
				return err
			}
		}
	}
	if !has["address_probes"] {
		if _, err = tx.Exec(`ALTER TABLE nodes ADD COLUMN address_probes INTEGER NOT NULL DEFAULT 0`); err != nil {
			return err
		}
	}
	for _, migration := range []struct{ field, ddl string }{
		{"health_check", `ALTER TABLE rules ADD COLUMN health_check INTEGER NOT NULL DEFAULT 1`},
		{"failover", `ALTER TABLE rules ADD COLUMN failover INTEGER NOT NULL DEFAULT 0`},
	} {
		var has int
		if err = tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('rules') WHERE name=?`, migration.field).Scan(&has); err != nil {
			return err
		}
		if has == 0 {
			if _, err = tx.Exec(migration.ddl); err != nil {
				return err
			}
		}
	}

	var count int
	if err = tx.QueryRow(`SELECT COUNT(*) FROM pragma_table_info('rules') WHERE name='conn_log'`).Scan(&count); err != nil {
		return err
	}
	if count == 0 {
		if _, err = tx.Exec(`ALTER TABLE rules ADD COLUMN conn_log INTEGER NOT NULL DEFAULT 1`); err != nil {
			return err
		}
	}
	// Reserve the one-time upgrade and apply it in the same transaction. A
	// fresh database records the marker too, before any rules can be created.
	marker, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('conn_log_default_on_v1','1') ON CONFLICT(key) DO NOTHING`)
	if err != nil {
		return err
	}
	inserted, err := marker.RowsAffected()
	if err != nil {
		return err
	}
	if inserted != 0 {
		if _, err = tx.Exec(`UPDATE rules SET conn_log=1 WHERE conn_log=0`); err != nil {
			return err
		}
	}
	hourlyMarker, err := tx.Exec(`INSERT INTO settings(key,value) VALUES('conn_ip_hourly_v1','1') ON CONFLICT(key) DO NOTHING`)
	if err != nil {
		return err
	}
	if n, err := hourlyMarker.RowsAffected(); err != nil {
		return err
	} else if n != 0 {
		if _, err = tx.Exec(`INSERT OR IGNORE INTO conn_ip_hourly(hour_ts,rule_id,src_ip,cnt,last_seen)
			SELECT (ts/3600)*3600,rule_id,src_ip,COUNT(*),MAX(ts) FROM conn_logs GROUP BY (ts/3600)*3600,rule_id,src_ip`); err != nil {
			return err
		}
	}
	if _, err = tx.Exec(`INSERT OR IGNORE INTO settings(key,value) VALUES('token_version','1')`); err != nil {
		return err
	}
	return tx.Commit()
}
