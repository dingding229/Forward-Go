package panel

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"forward-go/internal/proto"
)

const healthBucket = 300
const healthAge = 24 * time.Hour

type targetHealth struct {
	Target    string `json:"target"`
	OK        bool   `json:"ok"`
	Latency   int    `json:"latency_ms"`
	CheckedAt int64  `json:"checked_at"`
	Err       string `json:"err"`
}

type healthChange struct {
	sample            proto.Health
	state, membership bool
}

// Store latest state and reported samples under the same report watermark as
// traffic; only configured targets of this authenticated node are accepted.
func storeHealth(tx *sql.Tx, id int64, samples []proto.Health, now time.Time) ([]healthChange, error) {
	if len(samples) > proto.MaxHealthBatch {
		return nil, bad("健康检查报告过长")
	}
	type ruleTargets struct {
		targets  []string
		failover bool
	}
	cache := map[int64]ruleTargets{}
	var changes []healthChange
	for _, h := range samples {
		if h.RuleID < 1 || h.Latency < 0 || h.Latency > 3000 || len(h.Target) > 261 || !proto.ValidHealthError(h.OK, h.Err) {
			return nil, bad("健康检查结果无效")
		}
		if h.TS < now.Add(-healthAge).Unix() || h.TS > now.Add(30*time.Second).Unix() {
			continue
		}
		r, known := cache[h.RuleID]
		if !known {
			var remote, raw string
			err := tx.QueryRow(`SELECT remote,extra_remotes,failover FROM rules WHERE id=? AND node_id=? AND enabled=1 AND health_check=1`, h.RuleID, id).Scan(&remote, &raw, &r.failover)
			if err == nil {
				if err = json.Unmarshal([]byte(raw), &r.targets); err != nil {
					return nil, err
				}
				r.targets = append(r.targets, remote)
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
			cache[h.RuleID] = r
		}
		if !slices.Contains(r.targets, h.Target) {
			continue
		}
		h.Excluded = h.Excluded && r.failover
		var wasOK, wasExcluded bool
		var previous int64
		err := tx.QueryRow(`SELECT ok,excluded,checked_at FROM target_health WHERE rule_id=? AND target=?`, h.RuleID, h.Target).Scan(&wasOK, &wasExcluded, &previous)
		known = err == nil
		if !known && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		if known && h.TS <= previous {
			continue
		}
		if _, err = tx.Exec(`INSERT INTO target_health(rule_id,target,ok,latency_ms,checked_at,err,excluded) VALUES(?,?,?,?,?,?,?)
    ON CONFLICT(rule_id,target) DO UPDATE SET ok=excluded.ok,latency_ms=excluded.latency_ms,checked_at=excluded.checked_at,err=excluded.err,excluded=excluded.excluded`, h.RuleID, h.Target, h.OK, h.Latency, h.TS, h.Err, h.Excluded); err != nil {
			return nil, err
		}
		var count, latency int
		if h.OK {
			count, latency = 1, h.Latency
		}
		if _, err = tx.Exec(`INSERT INTO health_history(rule_id,target,bucket,samples,successes,latency_sum) VALUES(?,?,?,1,?,?)
    ON CONFLICT(rule_id,bucket,target) DO UPDATE SET samples=samples+1,successes=successes+excluded.successes,latency_sum=latency_sum+excluded.latency_sum`, h.RuleID, h.Target, h.TS/healthBucket*healthBucket, count, latency); err != nil {
			return nil, err
		}
		change := healthChange{h, !known || wasOK != h.OK, wasExcluded != h.Excluded}
		if change.membership {
			action, detail := "rule.failover.restore", "健康检查恢复目标"
			if h.Excluded {
				action, detail = "rule.failover.exclude", "健康检查摘除目标"
			}
			if _, err = tx.Exec(`INSERT INTO audit_logs(ts,ip,username,action,target_type,target_id,detail,success) VALUES(?,'','',?,'rule',CAST(? AS TEXT),?,1)`, now.Unix(), action, h.RuleID, detail); err != nil {
				return nil, err
			}
		}
		if change.state || change.membership {
			changes = append(changes, change)
		}
	}
	return changes, nil
}

func (s *server) ruleHealth(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	for key, val := range r.URL.Query() {
		if key != "range" || len(val) != 1 || val[0] != "24h" {
			return bad("range 仅支持 24h")
		}
	}
	if _, err = s.ruleByID(id); err != nil {
		return err
	}
	now := time.Now().Unix() / healthBucket * healthBucket
	rows, err := s.db.QueryContext(r.Context(), `SELECT bucket,target,CASE WHEN successes>0 THEN latency_sum/successes ELSE 0 END,
  CAST(successes AS REAL)/samples FROM health_history WHERE rule_id=? AND bucket>? AND bucket<=? ORDER BY bucket,target`, id, now-int64(healthAge/time.Second), now)
	if err != nil {
		return err
	}
	defer rows.Close()
	type point struct {
		T       int64   `json:"t"`
		Target  string  `json:"target"`
		Latency int     `json:"latency_ms"`
		Ratio   float64 `json:"ok_ratio"`
	}
	out := []point{}
	for rows.Next() {
		var p point
		if err = rows.Scan(&p.T, &p.Target, &p.Latency, &p.Ratio); err != nil {
			return err
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		return err
	}
	output(w, 200, out)
	return nil
}
