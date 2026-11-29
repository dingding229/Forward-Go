package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "fwd-core" && len(os.Args) == 3 && os.Args[1] == "-c" {
		if config, err := os.ReadFile(os.Args[2]); err == nil && string(config) == "test config" {
			_, _ = os.Stdout.WriteString("forwarding worker ready\n")
			for {
				time.Sleep(time.Second)
			}
		}
	}
	os.Exit(m.Run())
}

func TestProcStatAndSystemdJob(t *testing.T) {
	raw := "12 (a b) weird\ncomm) S " + strings.Repeat("0 ", 18) + "42 0"
	if got, err := statStart([]byte(raw)); err != nil || got != 42 {
		t.Fatalf("start=%d err=%v", got, err)
	}
	for _, bad := range []string{"12 (bad", strings.Replace(raw, ") S ", ") Z ", 1)} {
		if _, err := statStart([]byte(bad)); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if hasStopJob("23 fwd-agent.service start running\n22 other.service stop running") ||
		!hasStopJob("43 fwd-agent.service stop running") || !hasStopJob("43 fwd-agent.service restart running") {
		t.Fatal("misclassified jobs")
	}
}

func TestHandoffAndFalsePID(t *testing.T) {
	dir := t.TempDir()
	bin := filepath.Join(dir, "fwd-core")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, raw, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := getCoreScope(dir, bin)
	if err != nil {
		t.Fatal(err)
	}
	for _, sub := range []string{"run", "logs", "rules"} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		if err := s.stopAll(); err != nil {
			t.Error(err)
		}
	})
	cfg := []byte("test config")
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	launched, done := make(chan struct{}), make(chan struct{})
	go func() { defer close(done); _, _ = s.launch(ctx, 1, cfg, func() { close(launched) }) }()
	select {
	case <-launched:
	case <-done:
		t.Fatal("core exited before ready")
	case <-time.After(5 * time.Second):
		t.Fatal("core not ready")
	}
	cancel(ErrHandoff)
	<-done
	var record coreRecord
	b, err := os.ReadFile(s.record(1))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &record); err != nil {
		t.Fatal(err)
	}
	pinned, ok := s.pin(1, record.PID, record.Start)
	if !ok {
		t.Fatal("core not retained")
	}
	defer pinned.close()
	if _, ok := s.match(pinned, configSHA(cfg)); !ok {
		t.Fatal("valid record was rejected")
	}
	if _, ok := s.match(pinned, configSHA([]byte("changed"))); ok {
		t.Fatal("changed configuration was accepted")
	}
	unrelated := exec.Command("sleep", "30")
	if err := unrelated.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unrelated.Process.Kill(); _ = unrelated.Wait() }()
	record.PID = unrelated.Process.Pid
	b, _ = json.Marshal(record)
	if err = atomicFile(s.record(1), b); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.match(pinned, configSHA(cfg)); ok {
		t.Fatal("forged PID was accepted")
	}
	if err := s.stopAll(); err != nil {
		t.Fatal(err)
	}
	if pinned.alive() {
		t.Fatal("orphan with mismatched record still alive")
	}
	if _, err := processStart(record.PID); err != nil {
		t.Fatal("unrelated process was killed")
	}
}

func TestCoreLogRotationRetainsAppendDescriptor(t *testing.T) {
	path := filepath.Join(t.TempDir(), "core.log")
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	_, _ = f.Write(bytes.Repeat([]byte("line\n"), coreLogLimit/4))
	_, _ = f.WriteString("before\n")
	if rotated, err := rotateCoreLog(path); !rotated || err != nil {
		t.Fatalf("rotate: %v %v", rotated, err)
	}
	_, _ = f.WriteString("after\n")
	b, err := os.ReadFile(path)
	if err != nil || len(b) > coreLogKeep+6 || !bytes.HasSuffix(b, []byte("before\nafter\n")) {
		t.Fatalf("bad tail bytes=%d err=%v", len(b), err)
	}
}

func TestNftIdentity(t *testing.T) {
	sample := `{"nftables":[{"metainfo":{"version":"1.0.6"}},{"chain":{"name":"generation_a"}},{"rule":{"handle":4,"chain":"input","comment":"r1-in","expr":[{"match":{"right":30000}},{"counter":{"packets":7,"bytes":21}}]}}]}`
	gen, shape, err := nftIdentity([]byte(sample))
	if err != nil || gen != "generation_a" {
		t.Fatal(gen, err)
	}
	for _, tc := range []struct {
		before, after      string
		sameGen, sameShape bool
	}{
		{`"bytes":21`, `"bytes":777`, true, true},
		{`"version":"1.0.6"`, `"version":"1.1.0"`, true, true},
		{`"right":30000`, `"right":30001`, true, false},
		{`"handle":4`, `"handle":5`, true, false},
		{"generation_a", "generation_b", false, false},
	} {
		g, s, err := nftIdentity([]byte(strings.Replace(sample, tc.before, tc.after, 1)))
		if err != nil || (g == gen) != tc.sameGen || (s == shape) != tc.sameShape {
			t.Fatal(tc, g, s, err)
		}
	}
}
