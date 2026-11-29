package panel

import (
	"encoding/binary"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestParseDefaultGatewaysV4(t *testing.T) {
	word := func(text string) uint32 {
		ip := netip.MustParseAddr(text).As4()
		return binary.NativeEndian.Uint32(ip[:])
	}
	routes := fmt.Sprintf(`Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT
eth0 00000000 %08X 0003 0 0 50 00000000 0 0 0
eth1 00000000 %08X 0003 0 0 2 00000000 0 0 0
eth1 00000000 %08X 0003 0 0 2 00000000 0 0 0
eth1 00000000 %08X 0001 0 0 0 00000000 0 0 0
eth2 00000000 %08X 0203 0 0 0 00000000 0 0 0
eth2 00101FAC %08X 0003 0 0 0 00FFFFFF 0 0 0
eth2 00000000 %08X 0003 0 0 0 00000080 0 0 0
eth2 00000000 00000000 0001 0 0 0 00000000 0 0 0
`, word("172.29.0.1"), word("172.31.0.1"), word("172.30.0.1"), word("172.21.0.1"), word("172.22.0.1"), word("172.23.0.1"), word("172.24.0.1"))
	got, err := parseDefaultGateways(strings.NewReader(routes), false)
	want := []netip.Addr{netip.MustParseAddr("172.31.0.1"), netip.MustParseAddr("172.30.0.1")}
	if err != nil || !slices.Equal(got, want) {
		t.Fatalf("IPv4 gateways = %v, err = %v; want %v", got, err, want)
	}
}

func TestParseDefaultGatewaysV6(t *testing.T) {
	const zero = "00000000000000000000000000000000"
	const one = "fe800000000000000000000000000001"
	const two = "fe800000000000000000000000000002"
	const three = "fe800000000000000000000000000003"
	const src = "20010db8000000000000000000000000"
	row := func(next, metric, flags string) string {
		return fmt.Sprintf("%s 00 %s 00 %s %s 00000000 00000000 %s eth0\n", zero, zero, next, metric, flags)
	}
	routes := row(zero, "ffffffff", "00200200") + row(two, "00000100", "00000003") +
		row(one, "0000000a", "00000003") + row(three, "00000000", "00000203") +
		fmt.Sprintf("%s 00 %s 40 %s 00000000 00000000 00000000 00000003 eth1\n", zero, src, three)
	got, err := parseDefaultGateways(strings.NewReader(routes), true)
	if err != nil || !slices.Equal(got, []netip.Addr{netip.MustParseAddr("fe80::1")}) {
		t.Fatalf("IPv6 gateways = %v, err = %v", got, err)
	}
	if _, err = parseDefaultGateways(strings.NewReader("malformed\n"), true); err == nil {
		t.Fatal("malformed input did not fail closed")
	}
}

func TestClientIPAutoAndExtraProxies(t *testing.T) {
	s := &server{}
	cfg := *s.settings()
	cfg.trusted, _ = proxyPrefixes("192.0.2.0/24")
	s.liveSettings.Store(&cfg)
	if err := s.updateAutoProxies(func() ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("172.31.0.1"), netip.MustParseAddr("fe80::1")}, nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, peer string
		xff, real  []string
		want       string
	}{
		{"gateway uses chain right to left", "172.31.0.1:80", []string{"203.0.113.1, 198.51.100.2", "192.0.2.7"}, []string{"203.0.113.8"}, "198.51.100.2"},
		{"real IP if XFF absent", "172.31.0.1:80", nil, []string{" 198.51.100.3 "}, "198.51.100.3"},
		{"present empty XFF wins", "172.31.0.1:80", []string{""}, []string{"198.51.100.3"}, "172.31.0.1"},
		{"invalid chain stops at prior hop", "172.31.0.1:80", []string{"198.51.100.2, invalid, 192.0.2.8"}, nil, "192.0.2.8"},
		{"no forwarding headers", "172.31.0.1:80", nil, nil, "172.31.0.1"},
		{"non-gateway private peer", "172.31.0.2:80", []string{"198.51.100.3"}, []string{"198.51.100.4"}, "172.31.0.2"},
		{"multiple real IP headers ignored", "172.31.0.1:80", nil, []string{"198.51.100.3", "198.51.100.4"}, "172.31.0.1"},
		{"real IP list ignored", "172.31.0.1:80", nil, []string{"198.51.100.3,198.51.100.4"}, "172.31.0.1"},
		{"real IP with port ignored", "172.31.0.1:80", nil, []string{"198.51.100.3:80"}, "172.31.0.1"},
		{"IPv4 loopback subnet", "127.42.0.2:80", []string{"198.51.100.3"}, nil, "198.51.100.3"},
		{"IPv6 loopback", "[::1]:80", []string{"198.51.100.3"}, nil, "198.51.100.3"},
		{"IPv6 default next-hop", "[fe80::1%eth0]:80", nil, []string{"2001:db8::35"}, "2001:db8::35"},
		{"IPv4-mapped peer", "[::ffff:172.31.0.1]:80", nil, []string{"2001:db8::35"}, "2001:db8::35"},
		{"explicit extra proxy", "192.0.2.7:80", []string{"198.51.100.3"}, nil, "198.51.100.3"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tc.peer
			for _, v := range tc.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			for _, v := range tc.real {
				r.Header.Add("X-Real-IP", v)
			}
			if got := s.clientIP(r); got != tc.want {
				t.Fatalf("client IP = %s, want %s", got, tc.want)
			}
		})
	}
}

func TestAutoProxiesRefreshAndFailure(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("X-Forwarded-For", "198.51.100.3")
	refresh := func(gateway string, readErr error) {
		t.Helper()
		err := s.updateAutoProxies(func() ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr(gateway)}, readErr
		})
		if err != readErr {
			t.Fatal(err)
		}
	}
	check := func(peer, want string) {
		t.Helper()
		r.RemoteAddr = peer + ":80"
		if got := s.clientIP(r); got != want {
			t.Fatalf("peer %s: client IP = %s, want %s", peer, got, want)
		}
	}
	refresh("172.31.0.1", nil)
	check("172.31.0.1", "198.51.100.3")
	refresh("172.31.0.2", nil)
	check("172.31.0.1", "172.31.0.1")
	check("172.31.0.2", "198.51.100.3")
	p := request(t, h, "GET", "/api/settings/panel", token, "", 200)
	if !strings.Contains(p.Body.String(), `"detected_proxies":["127.0.0.1","::1","172.31.0.2"]`) {
		t.Fatalf("endpoint did not expose current snapshot: %s", p.Body.String())
	}
	refresh("172.31.0.2", errors.New("unreadable"))
	check("172.31.0.2", "172.31.0.2")
	check("127.7.0.2", "198.51.100.3")
	if !slices.Equal(s.detectedProxies(), loopbackProxyDisplay) {
		t.Fatalf("expected only loopback in automatic list, got %v", s.detectedProxies())
	}
}
