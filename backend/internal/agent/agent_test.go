package agent

import (
	"reflect"
	"strings"
	"testing"

	"forward-go/internal/proto"
)

func TestCoreConfig(t *testing.T) {
	for _, tt := range []struct {
		name, protocol string
		want, not      []string
	}{
		{"tcp", "tcp", []string{`[[tunnels]]`, `bind = "[::]:30001"`, `target = "example.com:443"`}, []string{"[proto]", "enable_udp", "disable_tcp", "extra_targets", "lb_policy", "obfs", "endpoints", "listen_transport"}},
		{"udp", "udp", []string{"[proto]\ndisable_tcp = true\nenable_udp = true", `bind = "[::]:30001"`}, nil},
		{"dual", "tcp+udp", []string{"[proto]\nenable_udp = true"}, []string{"disable_tcp"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := proto.Rule{ListenAddr: "::", ListenPort: 30001, Remote: "example.com:443", Protocol: tt.protocol}
			got := string(coreConfig(r))
			for _, v := range tt.want {
				if !strings.Contains(got, v) {
					t.Errorf("missing %q in %s", v, got)
				}
			}
			for _, v := range tt.not {
				if strings.Contains(got, v) {
					t.Errorf("unexpected %q in %s", v, got)
				}
			}
		})
	}
	got := string(coreConfig(proto.Rule{ListenAddr: "127.0.0.1", ListenPort: 443, Protocol: "tcp", Remote: "a:443",
		ExtraRemotes: []string{"b:443", "[::1]:443"}, Balance: "roundrobin: 4, 2, 1", ListenTransport: "ws;path=\"x\"", RemoteTransport: "tls;sni=x\ny"}))
	for _, want := range []string{`extra_targets = ["b:443", "[::1]:443"]`, `lb_policy = "roundrobin: 4, 2, 1"`,
		`inbound_obfs = "ws;path=\"x\""`, `outbound_obfs = "tls;sni=x\u000Ay"`} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %s", want, got)
		}
	}
	if strings.Contains(string(coreConfig(proto.Rule{Balance: "roundrobin: 1"})), "lb_policy") {
		t.Fatal("lb_policy without extra targets must be omitted")
	}
}

func TestCounterDelta(t *testing.T) {
	raw := `{"nftables":[{"metainfo":{}},{"rule":{"chain":"input","handle":4,"comment":"r1-in","expr":[{"match":{}},{"counter":{"packets":2,"bytes":70}}]}},{"rule":{"chain":"input","handle":5,"comment":"r1-in","expr":[{"counter":{"bytes":60}}]}},{"rule":{"chain":"output","handle":6,"comment":"r1-out","expr":[{"counter":{"bytes":90}}]}}]}`
	c, err := parseCounters([]byte(raw))
	if err != nil || len(c) != 3 {
		t.Fatalf("counters: %+v %v", c, err)
	}
	base, d := counterDelta(map[string]uint64{"r1-in/4": 40, "r1-in/5": 50, "r1-out/6": 100, "r2-in/7": 42}, c)
	if want := (proto.Traffic{ID: 1, Up: 40, Down: 90}); d[1] != want {
		t.Fatalf("delta: %+v want %+v", d[1], want)
	}
	if len(base) != 3 {
		t.Fatalf("obsolete counter leaked into baseline: %+v", base)
	}
	if _, d := counterDelta(base, c); len(d) > 0 {
		t.Fatalf("same sample counted twice: %+v", d)
	}
	// Rebuilding a table may reuse handles and surpass previous bytes before the first read.
	_, d = counterDelta(nil, c)
	if want := (proto.Traffic{ID: 1, Up: 130, Down: 90}); d[1] != want {
		t.Fatalf("after rebuild: %+v want %+v", d[1], want)
	}
	c[0].key = "r1-in/10"
	if _, d := counterDelta(base, c); d[1].Up != 70 {
		t.Fatalf("independently recreated counter: %+v", d)
	}
}

func TestDurableOutbox(t *testing.T) {
	a := agent{dir: t.TempDir()}
	if err := a.load("node"); err != nil {
		t.Fatal(err)
	}
	add := func(v int64) {
		t.Helper()
		if err := a.recordCounters(nil, map[int64]proto.Traffic{1: {ID: 1, Up: v}}, ""); err != nil {
			t.Fatal(err)
		}
	}
	add(11)
	b, err := a.stage(proto.System{})
	if err != nil {
		t.Fatal(err)
	}
	add(22)
	a = agent{dir: a.dir}
	if err = a.load("node"); err != nil {
		t.Fatal(err)
	}
	retry, err := a.stage(proto.System{CPU: 10})
	if err != nil || !reflect.DeepEqual(retry, b) {
		t.Fatalf("replay changed: %+v %v", retry, err)
	}
	if ok, err := a.ack(b.Seq + 1); ok || err != nil {
		t.Fatalf("wrong ack accepted: %v %v", ok, err)
	}
	if ok, err := a.ack(b.Seq); !ok || err != nil {
		t.Fatalf("right ack rejected: %v %v", ok, err)
	}
	following, err := a.stage(proto.System{})
	if err != nil || following.Seq != b.Seq+1 || following.Report.Traffic[0].Up != 22 {
		t.Fatalf("following batch: %+v %v", following, err)
	}
}

func TestParseCoreVersion(t *testing.T) {
	v, err := parseCoreVersion([]byte("fwd-core 3.0.0\n"))
	if err != nil || v != "3.0.0" {
		t.Fatalf("version=%q error=%v", v, err)
	}
	if _, err := parseCoreVersion([]byte("no version")); err == nil {
		t.Fatal("expected parse error")
	}
}
