package agent

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
)

func TestHealthFailoverHysteresisAndAllDown(t *testing.T) {
	r := proto.Rule{ID: 1, HealthCheck: true, Failover: true, Remote: "a:443", ExtraRemotes: []string{"b:443", "c:443"}, Balance: "iphash:2,3,4"}
	var now int64 = 1000
	var current map[int64]targetHealthMap
	check := func(a, b, c bool) {
		t.Helper()
		now += 30
		values := map[string]proto.Health{}
		for i, v := range []bool{a, b, c} {
			h := proto.Health{OK: v, TS: now}
			if !v {
				h.Err = "refused"
			}
			values[proto.Targets(r)[i]] = h
		}
		current = updateHealth(current, []proto.Rule{r}, values)
	}
	for range 3 {
		check(false, false, false)
	}
	if got := effectiveRule(r, current[1]); got.Remote != r.Remote || len(got.ExtraRemotes) != 2 {
		t.Fatal("all down changed configuration", got)
	}
	check(true, true, true)
	for range 2 {
		check(false, true, true)
	}
	if got := effectiveRule(r, current[1]); got.Remote != r.Remote {
		t.Fatal("excluded too early", got)
	}
	check(false, true, true)
	if got := effectiveRule(r, current[1]); got.Remote != "b:443" || got.Balance != "iphash:3,4" {
		t.Fatal(got)
	}
	for range 3 {
		check(false, false, false)
	}
	if got := effectiveRule(r, current[1]); got.Remote != "b:443" || len(got.ExtraRemotes) != 1 {
		t.Fatal("all down replaced existing effective set", got)
	}
	check(true, true, true)
	if got := effectiveRule(r, current[1]); got.Remote != "b:443" {
		t.Fatal("restored too early", got)
	}
	check(true, true, true)
	if got := effectiveRule(r, current[1]); got.Remote != r.Remote || len(got.ExtraRemotes) != 2 {
		t.Fatal(got)
	}
}

func TestProbeDedupConcurrency(t *testing.T) {
	var running, peak, calls atomic.Int64
	var rules []proto.Rule
	for i := 1; i <= 65; i++ {
		rules = append(rules, proto.Rule{ID: int64(i), HealthCheck: true, Remote: fmt.Sprintf("test:%d", i), ExtraRemotes: []string{"EXAMPLE.COM:0080", "example.com:80"}})
	}
	dial := func(_ context.Context, network, address string) (net.Conn, error) {
		calls.Add(1)
		n := running.Add(1)
		defer running.Add(-1)
		for old := peak.Load(); n > old && !peak.CompareAndSwap(old, n); old = peak.Load() {
		}
		time.Sleep(3 * time.Millisecond)
		return nil, syscall.ECONNREFUSED
	}
	out := probeRound(context.Background(), rules, dial, 0)
	if calls.Load() != 66 || len(out) != 66 || peak.Load() > 32 || peak.Load() < 2 || out["example.com:80"].Err != "refused" {
		t.Fatalf("calls=%d targets=%d peak=%d", calls.Load(), len(out), peak.Load())
	}
}

func TestHealthOutboxAndHeartbeat(t *testing.T) {
	a := &agent{dir: t.TempDir(), conns: newConnCollector()}
	r := proto.Rule{ID: 1, HealthCheck: true, Remote: "host:80"}
	update := func(ts int64) {
		a.state.Health = updateHealth(a.state.Health, []proto.Rule{r}, map[string]proto.Health{"host:80": {OK: true, Latency: 2, TS: ts}})
	}
	update(301)
	first, err := a.stage(proto.System{})
	if err != nil || len(first.Report.Health) != 1 || hasPendingHealth(a.state.Health) {
		t.Fatal(first, err)
	}
	update(331)
	if hasPendingHealth(a.state.Health) {
		t.Fatal("unchanged sample queued")
	}
	update(601)
	if !hasPendingHealth(a.state.Health) {
		t.Fatal("missing heartbeat")
	}
	retry, err := a.stage(proto.System{})
	if err != nil || retry != first {
		t.Fatal("did not replay durable outbox", retry, err)
	}
	if ok, err := a.ack(first.Seq); !ok || err != nil {
		t.Fatal(ok, err)
	}
	next, err := a.stage(proto.System{})
	if err != nil || len(next.Report.Health) != 1 || next.Report.Health[0].TS != 601 {
		t.Fatal(next, err)
	}
}

func TestMergedConfigAndPortIsolation(t *testing.T) {
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	p := udp.LocalAddr().(*net.UDPAddr).Port
	r := proto.Rule{ID: 1, ListenAddr: "127.0.0.1", ListenPort: p, Remote: "example.com:80", Protocol: "tcp"}
	if err := preflight(r); err != nil {
		t.Fatal("UDP holder should not block TCP", err)
	}
	r.Protocol = "tcp+udp"
	if err := preflight(r); err == nil || !strings.Contains(preflightMessage(err), "占用") {
		t.Fatal("must require both protocols", err)
	}
	r2 := r
	r2.ID = 2
	r2.Protocol = "udp"
	r2.ListenPort++
	r3 := r2
	r3.ID = 3
	r3.Protocol = "tcp"
	r3.ListenPort++
	spec, ok := mergedSpec([]proto.Rule{r, r2, r3})
	text := string(spec.config)
	if !ok || len(spec.members) != 3 || strings.Count(text, "[[endpoints]]") != 3 || strings.Count(text, "[endpoints.network]") != 2 || !strings.Contains(text, "no_tcp = true") || strings.Contains(text, "\n[network]") {
		t.Fatal(text)
	}
}

func TestMergedNodeLogs(t *testing.T) {
	a := &agent{scope: coreScope{dir: t.TempDir()}, state: state{CoreMode: proto.ModeMerged}, agentLog: logbuf.New[logbuf.Entry](10)}
	if err := os.Mkdir(filepath.Join(a.scope.dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.scope.log(mergedWorkerID), []byte("shared log\n"), 0600); err != nil {
		t.Fatal(err)
	}
	a.agentLog.Add(logbuf.Entry{TS: 1, Msg: "agent log", Level: "info"})
	for _, req := range []proto.LogsRequest{
		{ReqID: strings.Repeat("0a", 16), Lines: 4},
		{ReqID: strings.Repeat("0a", 16), Lines: 4, RuleID: 1},
		{ReqID: strings.Repeat("0a", 16), Lines: 4, Merged: true},
	} {
		res, ok := a.logs(req)
		if !ok || len(res.Lines) == 0 {
			t.Fatal(res, ok)
		}
		last := res.Lines[len(res.Lines)-1]
		if last.Source != "core(merged)" || last.RuleID != 0 || last.Text != "shared log" {
			t.Fatal(last)
		}
	}
}
