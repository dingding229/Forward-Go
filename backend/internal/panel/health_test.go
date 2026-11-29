package panel

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"forward-go/internal/proto"
)

func TestHealthReportHistoryFailoverAndBackup(t *testing.T) {
	s, auth := testPanel(t)
	h := s.handler()
	w := request(t, h, "POST", "/api/nodes", auth, `{"name":"A"}`, 201)
	var n node
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil || n.CoreMode != proto.ModePerRule {
		t.Fatal(err, w.Body)
	}
	request(t, h, "PUT", "/api/nodes/1", auth, `{"core_mode":"wrong"}`, 400)
	request(t, h, "PUT", "/api/nodes/1", auth, `{"core_mode":"merged"}`, 200)
	request(t, h, "POST", "/api/nodes", auth, `{"name":"B"}`, 201)
	request(t, h, "POST", "/api/rules", auth, `{"node_id":1,"name":"primary","listen_port":30001,"remote":"a:80","failover":true}`, 400)
	request(t, h, "POST", "/api/rules", auth, `{"node_id":1,"name":"primary","listen_port":30001,"remote":"a:80","extra_remotes":["b:80"],"failover":true}`, 201)
	request(t, h, "POST", "/api/rules", auth, `{"node_id":2,"name":"other node","listen_port":30002,"remote":"a:80"}`, 201)
	now := time.Now()
	older := now.Unix()/300*300 - 299
	report := func(seq int64, samples ...proto.Health) {
		t.Helper()
		if err := applyReport(s.db, 1, "test", seq, proto.Report{Health: samples}, now, now.Unix(), now.Add(-days(7)).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	first := proto.Health{RuleID: 1, Target: "a:80", OK: true, Latency: 6, TS: older}
	report(1, first)
	wrong := first
	wrong.RuleID = 2
	unknown := first
	unknown.Target = "unknown:80"
	failure := proto.Health{RuleID: 1, Target: "a:80", Err: "refused", TS: older + 1, Excluded: true}
	report(2, failure, wrong, unknown)
	report(2, failure)
	request(t, h, "GET", "/api/rules/1/health?range=7d", auth, "", 400)
	request(t, h, "GET", "/api/rules/1/health", "", "", 401)
	w = request(t, h, "GET", "/api/rules/1/health?range=24h", auth, "", 200)
	var hist []struct {
		T       int64   `json:"t"`
		Latency int     `json:"latency_ms"`
		Ratio   float64 `json:"ok_ratio"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil || len(hist) != 1 || hist[0].Latency != 6 || hist[0].Ratio != .5 || hist[0].T%300 != 0 {
		t.Fatal(err, w.Body)
	}
	if n, err := s.nodeByID(1, false); err != nil || n.UnhealthyTargets != 1 || n.CoreMode != proto.ModeMerged {
		t.Fatal(n, err)
	}
	w = request(t, h, "GET", "/api/stats/overview", auth, "", 200)
	var overviewStats overview
	if err := json.Unmarshal(w.Body.Bytes(), &overviewStats); err != nil || overviewStats.UnhealthyTargets != 1 {
		t.Fatal(err, w.Body)
	}
	rr, err := s.ruleByID(1)
	if err != nil || !rr.HealthCheck || !rr.Failover || len(rr.TargetsHealth) != 1 || rr.TargetsHealth[0].OK {
		t.Fatal(rr, err)
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action='rule.failover.exclude'`).Scan(&count); err != nil || count != 1 {
		t.Fatal(count, err)
	}
	s.expireHistory(context.Background(), now.Add(25*time.Hour))
	request(t, h, "GET", "/api/rules/1/health?range=24h", auth, "", 200)
	snapshot, err := s.snapshot(false)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.restore(snapshot); err != nil {
		t.Fatal(err)
	}
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM health_history`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	rr, err = s.ruleByID(1)
	if err != nil || !rr.HealthCheck || !rr.Failover || len(rr.TargetsHealth) != 0 {
		t.Fatal(rr, err)
	}
	if n, err := s.nodeByID(1, false); err != nil || n.CoreMode != proto.ModeMerged {
		t.Fatal(n, err)
	}
}
