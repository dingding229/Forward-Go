package panel

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
	"github.com/gorilla/websocket"
)

func TestAuditNeverCopiesSensitiveValues(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	body := `{"username":"test","password":"sensitive-password-3"}`
	request(t, h, "POST", "/api/auth/login", "", body, 401)
	request(t, h, "POST", "/api/auth/register", "", `{"setup_key":"sensitive-setup-3","password":"sensitive-password-3"}`, 409)
	request(t, h, "POST", "/api/auth/reset", "", `{"code":"sensitive-reset-3","new_password":"sensitive-password-3"}`, 401)
	w := request(t, h, "POST", "/api/nodes", token, `{"name":"sensitive-name-3","remark":"sensitive-notes-3"}`, 201)
	var n node
	json.Unmarshal(w.Body.Bytes(), &n)
	request(t, h, "POST", "/api/nodes/1/reset-token", token, "", 200)
	request(t, h, "POST", "/api/backup/export", token, `{"password":"test-pass","include_traffic":true}`, 200)
	w = request(t, h, "GET", "/api/logs/audit?size=50", token, "", 200)
	var q paged[auditRow]
	if err := json.Unmarshal(w.Body.Bytes(), &q); err != nil {
		t.Fatal(err)
	}
	found := map[string]bool{}
	for _, row := range q.Items {
		for _, v := range []string{"sensitive-", "test-pass", n.Token, token} {
			if v != "" && strings.Contains(row.Detail, v) {
				t.Fatal("audit detail contains a secret")
			}
		}
		found[row.Action] = true
	}
	for _, action := range []string{"auth.login", "auth.register", "auth.reset", "node.create", "node.reset_token", "backup.export"} {
		if !found[action] {
			t.Fatal(action)
		}
	}
	request(t, h, "DELETE", "/api/logs/audit?before=253402300799", token, "", 200)
	w = request(t, h, "GET", "/api/logs/audit", token, "", 200)
	if !strings.Contains(w.Body.String(), `"total":1`) || !strings.Contains(w.Body.String(), "logs.clear_audit") {
		t.Fatal(w.Body.String())
	}
	request(t, h, "GET", "/api/logs/audit?size=201", token, "", 400)
	request(t, h, "GET", "/api/logs/audit", "", "", 401)
}
func TestAuditRegistrationAndResetFailure(t *testing.T) {
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &server{db: db, setupReady: true, setupHash: sha256.Sum256([]byte("valid-secret"))}
	request(t, s.handler(), "POST", "/api/auth/register", "", `{"setup_key":"private-wrong","username":"someone","password":"private-pass-value"}`, 401)
	var detail string
	var success bool
	if err = db.QueryRow(`SELECT detail,success FROM audit_logs WHERE action='auth.register'`).Scan(&detail, &success); err != nil || success || strings.Contains(detail, "private") {
		t.Fatal(detail, success, err)
	}
}
func TestSystemLogsFilters(t *testing.T) {
	s, token := testPanel(t)
	s.systemLog = logbuf.New[logbuf.Entry](2000)
	log := slog.New(logbuf.Tee(slog.NewTextHandler(io.Discard, nil), s.systemLog))
	log.Info("[Forward-Go] 首次注册密钥: hidden-key")
	log.Warn("probe message", "node_id", 7)
	h := s.handler()
	w := request(t, h, "GET", "/api/logs/system?q=hidden-key", token, "", 200)
	if w.Body.String() != "[]\n" {
		t.Fatal(w.Body.String())
	}
	w = request(t, h, "GET", "/api/logs/system?q=probe&level=warn&limit=1", token, "", 200)
	if !bytes.Contains(w.Body.Bytes(), []byte(`"node_id":7`)) {
		t.Fatal(w.Body.String())
	}
	request(t, h, "GET", "/api/logs/system?level=invalid", token, "", 400)
}
func TestConnectionLogsAndRetention(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	request(t, h, "POST", "/api/nodes", token, `{"name":"B"}`, 201)
	for _, id := range []string{"1", "2"} {
		request(t, h, "POST", "/api/rules", token, `{"node_id":`+id+`,"name":"Probe","listen_port":30001,"remote":"127.0.0.1:80","conn_log":true}`, 201)
	}
	now := time.Now()
	events := []proto.ConnEvent{{TS: now.Unix(), RuleID: 1, Proto: "tcp", SrcIP: "192.0.2.1", SrcPort: 123}, {TS: now.Unix(), RuleID: 2, Proto: "tcp", SrcIP: "192.0.2.2", SrcPort: 123}, {TS: now.Unix(), RuleID: 1, Proto: "udp", SrcIP: "192.0.2.3", SrcPort: 123}}
	report := proto.Report{Conns: events, ConnsDropped: 46}
	for i := 0; i < 2; i++ {
		if err := applyReport(s.db, 1, "peer", 1, report, now, now.Unix(), now.Add(-days(7)).Unix()); err != nil {
			t.Fatal(err)
		}
	}
	w := request(t, h, "GET", "/api/logs/connections?node_id=1&size=1&ip=192.0.2.1", token, "", 200)
	var cp connPage
	if err := json.Unmarshal(w.Body.Bytes(), &cp); err != nil || len(cp.Items) != 1 || cp.HasMore || cp.Items[0].SrcIP != "192.0.2.1" {
		t.Fatal(w.Body.String(), err)
	}
	request(t, h, "GET", "/api/logs/connections?cursor=bad", token, "", 400)
	request(t, h, "GET", "/api/logs/connections?from=bad", token, "", 400)
	request(t, h, "GET", "/api/logs/connections?to=bad", token, "", 400)
	request(t, h, "GET", "/api/logs/connections?from=2000&to=1000", token, "", 400)
	w = request(t, h, "GET", "/api/logs/connections/top-ips?rule_id=1&range=24h", token, "", 200)
	if !strings.Contains(w.Body.String(), `"ip":"192.0.2.1"`) {
		t.Fatal(w.Body.String())
	}
	n, err := s.nodeByID(1, false)
	if err != nil || n.ConnsDropped != 46 {
		t.Fatal(n.ConnsDropped, err)
	}
	b, err := s.snapshot(false)
	if err != nil || !b.Rules[0].ConnLog {
		t.Fatal(err)
	}
	tx, err := s.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if _, err = tx.Exec(`INSERT INTO conn_logs(ts,rule_id,proto,src_ip,src_port) VALUES(?,1,'tcp','192.0.2.1',80)`, now.Unix()-int64(i)-1); err != nil {
			t.Fatal(err)
		}
	}
	if err = trimRuleConnections(tx, 1, 3); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM conn_logs`).Scan(&count); err != nil || count != 3 {
		t.Fatal(count, err)
	}
	s.expireHistory(context.Background(), now.Add(8*24*time.Hour))
	if err = s.db.QueryRow(`SELECT COUNT(*) FROM conn_logs`).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
	request(t, h, "DELETE", "/api/logs/connections?before=0", token, "", 400)
}
func TestNodeLogsRequireMatchingResponse(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	w := request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	var n node
	json.Unmarshal(w.Body.Bytes(), &n)
	request(t, h, "GET", "/api/nodes/1/logs", token, "", 409)
	live := httptest.NewServer(h)
	defer live.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(live.URL, "http")+"/api/agent/ws", http.Header{"Authorization": {"Bearer " + n.Token}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(8 * time.Second))
	if err = c.WriteJSON(proto.New("hello", proto.Hello{LogsSupported: true})); err != nil {
		t.Fatal(err)
	}
	var m proto.Message
	if err = c.ReadJSON(&m); err != nil || m.Type != "sync" {
		t.Fatal(m, err)
	}
	result := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		r := httptest.NewRequest("GET", "/api/nodes/1/logs?lines=1", nil)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		result <- w
	}()
	if err = c.ReadJSON(&m); err != nil || m.Type != "logs_request" {
		t.Fatal(m, err)
	}
	var rq proto.LogsRequest
	json.Unmarshal(m.Data, &rq)
	c.WriteJSON(proto.New("logs_response", proto.LogsResponse{ReqID: strings.Repeat("a", 32), Lines: []proto.NodeLine{{Source: "agent", Text: "wrong response"}}}))
	c.WriteJSON(proto.New("logs_response", proto.LogsResponse{ReqID: rq.ReqID, Lines: []proto.NodeLine{{Source: "agent", Text: "matched"}}}))
	select {
	case got := <-result:
		if got.Code != 200 || !strings.Contains(got.Body.String(), "matched") || strings.Contains(got.Body.String(), "wrong") {
			t.Fatal(got.Code, got.Body.String())
		}
	case <-time.After(4 * time.Second):
		t.Fatal("matching response not received")
	}
}
