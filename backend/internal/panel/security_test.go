package panel

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"mime/multipart"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestSecurityAndReset(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	for _, key := range []string{"Content-Security-Policy", "X-Content-Type-Options", "X-Frame-Options", "Referrer-Policy"} {
		if request(t, h, "GET", "/api/auth/status", "", "", 200).Header().Get(key) == "" {
			t.Fatalf("missing %s", key)
		}
	}
	request(t, h, "POST", "/api/auth/register", "", `{"setup_key":"setup"}`, 409)
	request(t, h, "GET", "/api/agent/ws?token=ignored", strings.Repeat("0", 32), "", 401)
	request(t, h, "POST", "/api/auth/login", "", `{"username":"`+strings.Repeat("x", 1<<20)+`"}`, 413)
	s.code = resetCode{hash: sha256.Sum256([]byte("2A3B-4C5D")), expires: time.Now().Add(time.Minute), version: 1}
	request(t, h, "POST", "/api/auth/reset", "", `{"code":"2A3B-4C5D","new_password":"new-pass"}`, 200)
	request(t, h, "GET", "/api/auth/me", token, "", 401)
	request(t, h, "POST", "/api/auth/reset", "", `{"code":"2A3B-4C5D","new_password":"again-pass"}`, 401)
	req := httptest.NewRequest("GET", "/", nil)
	req.RemoteAddr = "10.0.0.1:1234"
	req.Header.Set("X-Forwarded-For", "8.8.8.8, 192.0.2.3, 10.0.0.2")
	if ip := s.clientIP(req); ip != "10.0.0.1" {
		t.Fatal(ip)
	}
	s.trusted, _ = proxyPrefixes("10.0.0.0/24")
	if ip := s.clientIP(req); ip != "192.0.2.3" {
		t.Fatal(ip)
	}
	now := time.Now()
	for i := 0; i < maxAttempts; i++ {
		key := time.Unix(int64(i), 0).String()
		s.attempts[key] = attempt{5, now.Add(time.Minute)}
	}
	if s.allowed("new", now) {
		t.Fatal("unexpected capacity")
	}
	s.sweep(now.Add(time.Hour))
	if len(s.attempts) != 0 {
		t.Fatal("expiry sweep failed")
	}
}
func TestBackupTransactional(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	request(t, h, "POST", "/api/nodes", token, `{"name":"N"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"R","listen_port":30001,"remote":"example.com:80","listen_transport":"ws;path=/chat"}`, 201)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"R","listen_port":30002,"remote":"[bad]:80","balance":"random: 1"}`, 400)
	request(t, h, "POST", "/api/rules", token, `{"node_id":1,"name":"R","listen_port":30002,"remote":"localhost:80","listen_transport":"ws;host=\"evil\""}`, 400)
	w := request(t, h, "POST", "/api/backup/export", token, `{"password":"test-pass","include_traffic":true}`, 200)
	var b backup
	if err := json.Unmarshal(w.Body.Bytes(), &b); err != nil {
		t.Fatal(err)
	}
	if b.Nodes[0].Token == "" || b.Hourly == nil || len(b.Settings) != 0 {
		t.Fatal("incomplete backup")
	}
	upload := func(b backup) int {
		var body bytes.Buffer
		m := multipart.NewWriter(&body)
		m.WriteField("password", "test-pass")
		p, _ := m.CreateFormFile("file", "backup.json")
		json.NewEncoder(p).Encode(b)
		m.Close()
		r := httptest.NewRequest("POST", "/api/backup/import", &body)
		r.Header.Set("Authorization", "Bearer "+token)
		r.Header.Set("Content-Type", m.FormDataContentType())
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	saved := b.Rules[0].Remote
	b.Rules[0].Remote = "evil\n:80"
	if code := upload(b); code != 400 {
		t.Fatal(code)
	}
	if _, err := s.ruleByID(1); err != nil {
		t.Fatal(err)
	}
	request(t, h, "DELETE", "/api/rules/1", token, "", 200)
	b.Rules[0].Remote = saved
	if code := upload(b); code != 200 {
		t.Fatal(code)
	}
	if r, err := s.ruleByID(1); err != nil || r.Remote != saved {
		t.Fatal(r, err)
	}
}

func TestRegistrationLimit(t *testing.T) {
	db, err := openDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := &server{db: db, secret: "secret", attempts: map[string]attempt{}, setupReady: true, setupHash: sha256.Sum256([]byte("key"))}
	h := s.handler()
	request(t, h, "GET", "/api/auth/status", "", "", 200)
	for i := 0; i < 5; i++ {
		code := 401
		if i == 4 {
			code = 429
		}
		request(t, h, "POST", "/api/auth/register", "", `{"setup_key":"wrong","username":"tester","password":"test-pass"}`, code)
	}
	request(t, h, "POST", "/api/auth/register", "", `{"setup_key":"key","username":"tester","password":"test-pass"}`, 429)
}
