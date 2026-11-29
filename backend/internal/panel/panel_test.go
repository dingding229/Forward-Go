package panel

import (
	"crypto/sha256"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"forward-go/internal/proto"
	"github.com/gorilla/websocket"
)

func testPanel(t *testing.T) (*server, string) {
	t.Helper()
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	s := &server{db: db, secret: "unit-test", agentVersion: "0.2.0", zone: time.UTC, peers: map[int64]*peer{}, setupHash: sha256.Sum256([]byte("setup")), setupReady: true}
	w := request(t, s.handler(), "POST", "/api/auth/register", "", `{"setup_key":"setup","username":"test","password":"test-pass"}`, 200)
	var d struct{ Token string }
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	return s, d.Token
}
func request(t *testing.T, h http.Handler, method, path, token, body string, want int) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != want {
		t.Fatalf("%s %s: got %d want %d: %s", method, path, w.Code, want, w.Body.String())
	}
	return w
}
func TestPortsUniqueByNode(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	request(t, h, "POST", "/api/nodes", token, `{"name":"B"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"A1","listen_port":30001,"remote":"[::1]:443","enabled":false}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"overlap","listen_port":30001,"listen_addr":"::","remote":"example.com:443","protocol":"udp"}`, 409)
	request(t, h, "POST", "/api/rules", token, `{"node_id":2,"name":"B1","listen_port":30001,"remote":"example.com:443"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"A2","listen_port":30002,"remote":"host:80"}`, 201)
	request(t, h, "PUT", "/api/rules/3", token, `{"listen_port":30001}`, 409)
	request(t, h, "PUT", "/api/rules/3", token, `{"node_id":2}`, 400)
	request(t, h, "PUT", "/api/rules/3", token, `{"listen_port":65536}`, 400)
	request(t, h, "PUT", "/api/rules/3", token, `{"listen_port":30002}`, 200)
}
func TestReportDeduplicated(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	request(t, h, "POST", "/api/nodes", token, `{"name":"B"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"A1","listen_port":30001,"remote":"host:443"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":2,"name":"B1","listen_port":30001,"remote":"host:443"}`, 201)
	now := time.Now()
	hour := s.localHour(now).Unix()
	replay := func(stream string, seq int64) {
		t.Helper()
		err := applyReport(s.db, 1, stream, seq, proto.Report{Traffic: []proto.Traffic{{ID: 1, Up: 10, Down: 20}, {ID: 2, Up: 999}}}, now, hour, now.Add(-days(7)).Unix())
		if err != nil {
			t.Fatal(err)
		}
	}
	replay("initial", 1)
	replay("initial", 1)
	replay("initial", 2)
	replay("initial", 1)
	replay("new-outbox", 1)
	for _, q := range []string{`SELECT traffic_up,traffic_down FROM rules WHERE id=1`, `SELECT up,down FROM traffic_hourly WHERE rule_id=1`} {
		var up, down int64
		if err := s.db.QueryRow(q).Scan(&up, &down); err != nil || up != 30 || down != 60 {
			t.Fatalf("aggregates: %d %d %v", up, down, err)
		}
	}
	var up int64
	if err := s.db.QueryRow(`SELECT traffic_up FROM rules WHERE id=2`).Scan(&up); err != nil || up != 0 {
		t.Fatalf("cross-node write: %d %v", up, err)
	}
	w := request(t, h, "GET", "/api/stats/traffic?range=24h&node_id=1&rule_id=1", token, "", 200)
	var points []point
	if err := json.Unmarshal(w.Body.Bytes(), &points); err != nil || len(points) != 24 || points[23] != (point{hour, 30, 60}) {
		t.Fatalf("traffic: %v %s", err, w.Body.String())
	}
	request(t, h, "POST", "/api/rules/1/reset-traffic", token, "", 200)
	replay("initial", 2)
	if err := s.db.QueryRow(`SELECT traffic_up FROM rules WHERE id=1`).Scan(&up); err != nil || up != 0 {
		t.Fatalf("lost ACK replay after reset: %d %v", up, err)
	}
	request(t, h, "DELETE", "/api/nodes/1", token, "", 200)
	for _, q := range []string{`SELECT COUNT(*) FROM rules WHERE node_id=1`, `SELECT COUNT(*) FROM report_cursors WHERE node_id=1`, `SELECT COUNT(*) FROM traffic_hourly WHERE rule_id=1`} {
		var n int
		if err := s.db.QueryRow(q).Scan(&n); err != nil || n != 0 {
			t.Fatalf("failed cascade: %s: %d %v", q, n, err)
		}
	}
}
func TestAuthAndStats(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "GET", "/api/system/info", "", "", 401)
	request(t, h, "GET", "/api/agent/ws", token, "", 401)
	request(t, h, "GET", "/api/auth/me", token, "", 200)
	request(t, h, "POST", "/api/auth/login", "", `{"username":"test","password":"test-pass"}`, 200)
	request(t, h, "POST", "/api/auth/password", token, `{"old_password":"test-pass","new_password":"new-pass"}`, 200)
	request(t, h, "GET", "/api/auth/me", token, "", 401)
	w := request(t, h, "POST", "/api/auth/login", "", `{"username":"test","password":"new-pass"}`, 200)
	var fresh struct{ Token string }
	if err := json.Unmarshal(w.Body.Bytes(), &fresh); err != nil {
		t.Fatal(err)
	}
	token = fresh.Token
	for i := 0; i < 5; i++ {
		want := 401
		if i == 4 {
			want = 429
		}
		request(t, h, "POST", "/api/auth/login", "", `{"username":"test","password":"wrong"}`, want)
	}
	request(t, h, "POST", "/api/auth/login", "", `{"username":"test","password":"new-pass"}`, 429)
	for _, tt := range []struct {
		r string
		n int
	}{{"24h", 24}, {"7d", 168}, {"30d", 30}} {
		w := request(t, h, "GET", "/api/stats/traffic?range="+tt.r, token, "", 200)
		var p []point
		if err := json.Unmarshal(w.Body.Bytes(), &p); err != nil || len(p) != tt.n || p[0].Up != 0 {
			t.Fatalf("range %s: %v %d", tt.r, err, len(p))
		}
	}
}

func TestAgentSession(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	w := request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	var n node
	if err := json.Unmarshal(w.Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"A1","listen_port":30001,"remote":"host:443"}`, 201)
	live := httptest.NewServer(h)
	defer live.Close()
	dial := func(n string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(live.URL, "http")+"/api/agent/ws", http.Header{"Authorization": {"Bearer " + n}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
		return c
	}
	write := func(c *websocket.Conn, m proto.Message) {
		t.Helper()
		if err := c.WriteJSON(m); err != nil {
			t.Fatal(err)
		}
	}
	read := func(c *websocket.Conn, kind string) proto.Message {
		t.Helper()
		var m proto.Message
		if err := c.ReadJSON(&m); err != nil || m.Type != kind {
			t.Fatalf("want %s: %+v %v", kind, m, err)
		}
		return m
	}
	c := dial(n.Token)
	write(c, proto.New("hello", proto.Hello{CoreVersion: "2.9.6", Arch: "amd64", Stream: "test"}))
	initial := read(c, "sync")
	if n, err := s.nodeByID(1, false); err != nil || n.CoreVersion != "2.9.6" {
		t.Fatalf("hello version: %+v %v", n, err)
	}
	request(t, h, "PUT", "/api/rules/1", token, `{"listen_port":30002}`, 200)
	updated := read(c, "sync")
	if updated.Revision <= initial.Revision {
		t.Fatal("sync revision didn't advance")
	}
	report := proto.New("report", proto.Report{Traffic: []proto.Traffic{{ID: 1, Up: 5}}})
	report.Seq = 1
	st := proto.New("status", proto.Statuses{Rules: []proto.Status{{ID: 1, Status: "running"}}})
	st.Revision = initial.Revision
	write(c, st)
	write(c, report)
	read(c, "ack")
	if r, err := s.ruleByID(1); err != nil || r.Status != "pending" {
		t.Fatalf("stale status applied: %+v %v", r, err)
	}
	st.Revision = updated.Revision
	write(c, st)
	write(c, report)
	read(c, "ack")
	if r, err := s.ruleByID(1); err != nil || r.Status != "running" || r.TrafficUp != 5 {
		t.Fatalf("status or report replay: %+v %v", r, err)
	}
	request(t, h, "DELETE", "/api/nodes/1", token, "", 200)
	terminal := read(c, "sync")
	var sync proto.Sync
	if err := json.Unmarshal(terminal.Data, &sync); err != nil || len(sync.Rules) != 0 {
		t.Fatalf("terminal sync: %+v %v", sync, err)
	}
	end := proto.New("status", proto.Statuses{Rules: []proto.Status{}})
	end.Revision = terminal.Revision
	write(c, end)
	if _, _, err := c.ReadMessage(); err == nil {
		t.Fatal("node socket remained connected")
	}
}

func TestInstallAgentCommands(t *testing.T) {
	s, token := testPanel(t)
	cfg := *s.settings()
	cfg.PanelURL = "https://panel.example.com/path'quote"
	s.liveSettings.Store(&cfg)
	h := s.handler()
	created := request(t, h, "POST", "/api/nodes", token, `{"name":"A"}`, 201)
	var n node
	if err := json.Unmarshal(created.Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	request(t, h, "GET", "/api/nodes/1/install", "", "", 401)
	w := request(t, h, "GET", "/api/nodes/1/install", token, "", 200)
	var install struct {
		Install   string   `json:"install"`
		Uninstall string   `json:"uninstall"`
		Arch      []string `json:"arch"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &install); err != nil {
		t.Fatal(err)
	}
	prefix := `curl -fsSL 'https://panel.example.com/path'"'"'quote/agent/install.sh' | bash -s -- `
	if install.Install != prefix+`--panel 'https://panel.example.com/path'"'"'quote' --token '`+n.Token+`'` ||
		install.Uninstall != prefix+`--uninstall` || strings.Join(install.Arch, ",") != "amd64,arm64" {
		t.Fatal("invalid installation response")
	}
}
