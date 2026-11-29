package panel

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"forward-go/internal/proto"
	"github.com/gorilla/websocket"
)

func TestCloudflareOnlyFromTrustedChain(t *testing.T) {
	s := &server{}
	s.publishAutoProxies([]netip.Addr{netip.MustParseAddr("172.31.0.1")})
	for _, tc := range []struct{ peer, chain, cf, want string }{
		{"172.31.0.1:80", "1.1.1.1, 173.245.48.5", "8.8.8.8", "8.8.8.8"},
		{"172.31.0.1:80", "1.1.1.1, 173.245.48.5", "", "1.1.1.1"},
		{"172.31.0.1:80", "1.1.1.1, 2606:4700::5", "2606:4700:4700::1111", "2606:4700:4700::1111"},
		{"[2606:4700::5]:80", "", "8.8.8.8", "8.8.8.8"},
		{"9.9.9.9:80", "1.1.1.1, 173.245.48.5", "8.8.8.8", "9.9.9.9"},
		{"172.31.0.1:80", "1.1.1.1, 173.245.48.5, 9.9.9.9", "8.8.8.8", "9.9.9.9"},
		{"172.31.0.1:80", "1.1.1.1, 173.245.48.5", "8.8.8.8, 9.9.9.9", "1.1.1.1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tc.peer
		if tc.chain != "" {
			r.Header.Set("X-Forwarded-For", tc.chain)
		}
		if tc.cf != "" {
			r.Header.Set("CF-Connecting-IP", tc.cf)
		}
		if got := s.clientIP(r); got != tc.want {
			t.Fatalf("%+v: got %s", tc, got)
		}
	}
}

func TestCloudflareHeadersFromWebSocketAndLogin(t *testing.T) {
	s, token := testPanel(t)
	s.publishAutoProxies([]netip.Addr{netip.MustParseAddr("172.31.0.1")})
	h := s.handler()
	var n node
	if err := json.Unmarshal(request(t, h, "POST", "/api/nodes", token, `{"name":"Cloudflare fixture"}`, 201).Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	live := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { r.RemoteAddr = "172.31.0.1:443"; h.ServeHTTP(w, r) }))
	defer live.Close()
	c, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(live.URL, "http")+"/api/agent/ws", http.Header{
		"Authorization": {"Bearer " + n.Token}, "X-Forwarded-For": {"8.8.8.8, 173.245.48.5"}, "CF-Connecting-Ip": {"1.1.1.1"},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(3 * time.Second))
	if err = c.WriteJSON(proto.New("hello", proto.Hello{Arch: "amd64", Stream: "cf-test"})); err != nil {
		t.Fatal(err)
	}
	var msg proto.Message
	if err = c.ReadJSON(&msg); err != nil || msg.Type != "sync" {
		t.Fatalf("handshake: %s, %v", msg.Type, err)
	}
	if n, err = s.nodeByID(n.ID, false); err != nil || n.IP != "1.1.1.1" {
		t.Fatalf("node IP %q: %v", n.IP, err)
	}
	r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"username":"test","password":"test-pass"}`))
	r.RemoteAddr = "172.31.0.1:443"
	r.Header.Set("X-Forwarded-For", "1.1.1.1, 173.245.48.5")
	r.Header.Set("CF-Connecting-IP", "8.8.8.8")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var ip string
	if err := s.db.QueryRow(`SELECT ip FROM audit_logs WHERE action='auth.login' ORDER BY id DESC LIMIT 1`).Scan(&ip); err != nil || ip != "8.8.8.8" {
		t.Fatalf("audit IP %q: %v", ip, err)
	}
}

func TestRuleProtocolDefaultsAndLiteralTargetGeo(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"fixture"}`, 201)
	out := request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"new","listen_port":30001,"remote":"[::1]:443","extra_remotes":["example.test:443"]}`, 201)
	var r rule
	if err := json.Unmarshal(out.Body.Bytes(), &r); err != nil || r.Protocol != "tcp" || r.TargetGeo["[::1]:443"] == nil || r.TargetGeo["[::1]:443"].Region != "本机" || len(r.TargetGeo) != 1 {
		t.Fatalf("rule defaults/target metadata: %v, %s", err, out.Body.String())
	}
	request(t, h, "PUT", "/api/rules/1", token, `{"protocol":"udp"}`, 200)
	request(t, h, "PUT", "/api/rules/1", token, `{"name":"renamed"}`, 200)
	if r, err := s.ruleByID(1); err != nil || r.Protocol != "udp" {
		t.Fatal(r.Protocol, err)
	}
}
