package panel

import (
	"encoding/json"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
)

func TestNodeWhoamiTrustedFamiliesAndLegacy(t *testing.T) {
	s, auth := testPanel(t)
	var n node
	if err := json.Unmarshal(request(t, s.handler(), "POST", "/api/nodes", auth, `{"name":"dual stack"}`, 201).Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE nodes SET ip='8.8.8.8' WHERE id=?`, n.ID); err != nil {
		t.Fatal(err)
	}
	legacy, err := s.nodeByID(n.ID, false)
	if err != nil || legacy.IPv4 != "8.8.8.8" || legacy.IPv6 != "" {
		t.Fatalf("legacy: %+v %v", legacy, err)
	}
	s.publishAutoProxies([]netip.Addr{netip.MustParseAddr("172.31.0.1")})
	probe := func(method, path, remote, xff, cf, token, body string, want int) {
		t.Helper()
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.RemoteAddr = remote
		r.Header.Set("X-Forwarded-For", xff)
		r.Header.Set("CF-Connecting-IP", cf)
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		s.handler().ServeHTTP(w, r)
		if w.Code != want {
			t.Fatalf("%s %s: %d: %s", method, path, w.Code, w.Body)
		}
	}
	probe("GET", "/agent/whoami?family=4", "172.31.0.1:80", "1.1.1.1", "", n.Token, "", 200)
	probe("GET", "/agent/whoami?family=6", "172.31.0.1:80", "2606:4700::5", "2606:4700:4700::1111", n.Token, "", 200)
	probe("GET", "/agent/whoami?family=6", "8.8.4.4:80", "2606:4700::5", "2606:4700:4700::9999", n.Token, "", 204)
	probe("GET", "/agent/whoami?family=4", "9.9.9.9:80", "", "", auth, "", 401)
	check := func(ip6 string) {
		t.Helper()
		n, err := s.nodeByID(n.ID, false)
		if err != nil || n.IP != "8.8.8.8" || n.IPv4 != "1.1.1.1" || n.IPv6 != ip6 {
			t.Fatalf("%+v %v", n, err)
		}
	}
	check("2606:4700:4700::1111")
	probe("POST", "/agent/whoami", "1.1.1.1:80", "", "", n.Token, `{"ipv4":true,"ipv6":false}`, 204)
	check("")
	// A new agent's WebSocket may be using a proxy. Do not use that source
	// as a fallback for an address family the explicit probes could not reach.
	probe("POST", "/agent/whoami", "1.1.1.1:80", "", "", n.Token, `{"ipv4":false,"ipv6":false}`, 204)
	modern, err := s.nodeByID(n.ID, false)
	if err != nil || modern.IP != "8.8.8.8" || modern.IPv4 != "" || modern.IPv6 != "" {
		t.Fatalf("modern failed probes: %+v %v", modern, err)
	}
}
