package ipgeo

import (
	"container/list"
	"fmt"
	"net/netip"
	"strings"
	"testing"
)

func TestLookupRangesAndReserved(t *testing.T) {
	v4, err := readASN(strings.NewReader("1.1.1.0,1.1.1.255,13335,\"Cloudflare, Inc.\"\n8.8.8.0,8.8.8.255,15169,Google\n"), 32)
	if err != nil {
		t.Fatal(err)
	}
	v6, err := readASN(strings.NewReader("2606:4700::,2606:4700:ffff:ffff:ffff:ffff:ffff:ffff,13335,Cloudflare\n"), 128)
	if err != nil {
		t.Fatal(err)
	}
	r := &Resolver{families: [2]family{{asn: v4}, {asn: v6}}, cache: make(map[netip.Addr]*list.Element)}
	for _, tc := range []struct {
		ip           string
		asn          uint32
		region, name string
	}{
		{"1.1.1.255", 13335, "", "Cloudflare, Inc."}, {"::ffff:8.8.8.8", 15169, "", "Google"}, {"2606:4700::1111", 13335, "", "Cloudflare"},
		{"127.4.5.6", 0, "本机", ""}, {"::1", 0, "本机", ""}, {"10.20.30.40", 0, "内网", ""}, {"192.0.2.4", 0, "内网", ""}, {"2001:db8::1", 0, "内网", ""},
	} {
		got := r.Lookup(tc.ip)
		if got == nil || *got != (Info{tc.region, tc.asn, tc.name}) {
			t.Fatalf("%s: %+v", tc.ip, got)
		}
	}
	if r.Lookup("1.1.2.0") != nil || r.Lookup("example.test") != nil || formatRegion("中国|0|广东省|广州市|电信") != "中国 广东省 广州市 电信" {
		t.Fatal("unexpected gap/domain/format result")
	}
	_ = r.Lookup("1.1.1.255")
	for i := 0; i < cacheSize; i++ {
		r.Lookup(fmt.Sprintf("11.0.%d.%d", i/256, i%256))
	}
	if r.lru.Len() != cacheSize || r.cache[netip.MustParseAddr("1.1.1.255")] != nil {
		t.Fatal("cache eviction is not bounded")
	}
}

func TestASNRangesRejectOverlap(t *testing.T) {
	if _, err := readASN(strings.NewReader("1.1.1.0,1.1.1.100,1,A\n1.1.1.100,1.1.1.200,2,B"), 32); err == nil {
		t.Fatal("overlap accepted")
	}
}

func TestLocalizedRegionFormatting(t *testing.T) {
	for raw, want := range map[string]string{
		"United States|California|Mountain View|Google LLC|US": "美国 California Mountain View Google LLC",
		"China|Hong Kong|Hong Kong|0|HK":                       "中国香港 Hong Kong",
		"Hong Kong|Hong Kong|0|0|HK":                           "中国香港",
		"中国|北京市|北京市|百度|CN":                                     "中国 北京市 百度",
	} {
		if got := formatRegion(raw); got != want {
			t.Errorf("%q: %q, want %q", raw, got, want)
		}
	}
}
