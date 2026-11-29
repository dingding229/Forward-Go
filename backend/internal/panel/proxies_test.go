package panel

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"testing/fstest"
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
	s.publishAutoProxies([]netip.Addr{netip.MustParseAddr("172.31.0.1"), netip.MustParseAddr("fe80::1")})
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
	refresh := func(gateway string) {
		t.Helper()
		if errs := s.updateAutoProxies(fstest.MapFS{"route": ipv4Route(gateway), "ipv6_route": ipv6Route()}); errs != (routeReadErrors{}) {
			t.Fatal(errs)
		}
	}
	check := func(peer, want string) {
		t.Helper()
		r.RemoteAddr = peer + ":80"
		if got := s.clientIP(r); got != want {
			t.Fatalf("peer %s: client IP = %s, want %s", peer, got, want)
		}
	}
	refresh("172.31.0.1")
	check("172.31.0.1", "198.51.100.3")
	refresh("172.31.0.2")
	check("172.31.0.1", "172.31.0.1")
	check("172.31.0.2", "198.51.100.3")
	p := request(t, h, "GET", "/api/settings/panel", token, "", 200)
	if !strings.Contains(p.Body.String(), `"detected_proxies":["127.0.0.1","::1","172.31.0.2","fe80::1"]`) {
		t.Fatalf("endpoint did not expose current snapshot: %s", p.Body.String())
	}
	// Lose the IPv6 table to a parse error, but retain the working IPv4 route.
	errs := s.updateAutoProxies(fstest.MapFS{"route": ipv4Route("172.31.0.2"), "ipv6_route": {Data: []byte("bad route\n")}})
	if errs[0] != nil || errs[1] == nil {
		t.Fatalf("expected only IPv6 failure, got %v", errs)
	}
	check("172.31.0.2", "198.51.100.3")
	check("[fe80::1]", "fe80::1")
	// If the other family also goes away, no stale IPv4 gateway should remain.
	errs = s.updateAutoProxies(fstest.MapFS{})
	if !errors.Is(errs[0], fs.ErrNotExist) || errs[1] != nil {
		t.Fatalf("expected only IPv4 failure, got %v", errs)
	}
	check("172.31.0.2", "172.31.0.2")
	check("127.7.0.2", "198.51.100.3")
	if !slices.Equal(s.detectedProxies(), loopbackProxyDisplay) {
		t.Fatalf("expected only loopback in automatic list, got %v", s.detectedProxies())
	}
}

func ipv4Route(gateway string) *fstest.MapFile {
	ip := netip.MustParseAddr(gateway).As4()
	return &fstest.MapFile{Data: fmt.Appendf(nil, "eth0 00000000 %08X 0003 0 0 0 00000000 0 0 0\n", binary.NativeEndian.Uint32(ip[:]))}
}

func ipv6Route() *fstest.MapFile {
	return &fstest.MapFile{Data: []byte("00000000000000000000000000000000 00 00000000000000000000000000000000 00 fe800000000000000000000000000001 00000000 00000000 00000000 00000003 eth0\n")}
}

func TestDefaultGatewayTablesAreIndependent(t *testing.T) {
	v4 := ipv4Route("172.31.0.1")
	v6 := ipv6Route()
	broken := &fstest.MapFile{Data: []byte("malformed\n")}
	for _, tc := range []struct {
		name       string
		routes     fstest.MapFS
		want       string
		bad4, bad6 bool
	}{
		{"IPv6 table absent", fstest.MapFS{"route": v4}, "172.31.0.1", false, false},
		{"IPv6 table corrupt", fstest.MapFS{"route": v4, "ipv6_route": broken}, "172.31.0.1", false, true},
		{"IPv4 table absent", fstest.MapFS{"ipv6_route": v6}, "fe80::1", true, false},
		{"IPv4 table corrupt", fstest.MapFS{"route": broken, "ipv6_route": v6}, "fe80::1", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, errs := readDefaultGateways(tc.routes)
			if !slices.Equal(got, []netip.Addr{netip.MustParseAddr(tc.want)}) || (errs[0] != nil) != tc.bad4 || (errs[1] != nil) != tc.bad6 {
				t.Fatalf("gateways = %v, errors = %v; want %s, bad IPv4 = %v, bad IPv6 = %v", got, errs, tc.want, tc.bad4, tc.bad6)
			}
		})
	}
}

func TestGatewayWarningsPerFamily(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	var warnings routeWarningState
	err := errors.New("unreadable")
	warnings.report(logger, routeReadErrors{nil, err})
	warnings.report(logger, routeReadErrors{nil, err})
	warnings.report(logger, routeReadErrors{err, err})
	warnings.report(logger, routeReadErrors{err, nil})
	warnings.report(logger, routeReadErrors{err, err}) // new IPv6 outage, continuous IPv4 outage
	if log := out.String(); strings.Count(log, "table=/proc/net/route ") != 1 || strings.Count(log, "table=/proc/net/ipv6_route ") != 2 {
		t.Fatalf("unexpected warnings: %s", log)
	}
}
