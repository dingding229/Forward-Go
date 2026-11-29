package agent

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"forward-go/internal/proto"
)

func tomlString(s string) string {
	// TOML basic strings use Unicode escapes for control characters; unlike
	// Go string literals, they do not support \xNN or \v.
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		default:
			if r < 32 || r == 127 {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
func coreConfig(r proto.Rule) []byte {
	var b strings.Builder
	switch r.Protocol {
	case "udp":
		b.WriteString("[network]\nno_tcp = true\nuse_udp = true\n\n")
	case "tcp+udp":
		b.WriteString("[network]\nuse_udp = true\n\n")
	}
	writeEndpoint(&b, r)
	return []byte(b.String())
}

func writeEndpoint(b *strings.Builder, r proto.Rule) {
	b.WriteString("[[endpoints]]\n")
	field := func(k, v string) { fmt.Fprintf(b, "%s = %s\n", k, tomlString(v)) }
	field("listen", net.JoinHostPort(r.ListenAddr, strconv.Itoa(r.ListenPort)))
	field("remote", r.Remote)
	if len(r.ExtraRemotes) > 0 {
		extras := make([]string, len(r.ExtraRemotes))
		for i, v := range r.ExtraRemotes {
			extras[i] = tomlString(v)
		}
		fmt.Fprintf(b, "extra_remotes = [%s]\n", strings.Join(extras, ", "))
		if r.Balance != "" {
			field("balance", r.Balance)
		}
	}
	if r.ListenTransport != "" {
		field("listen_transport", r.ListenTransport)
	}
	if r.RemoteTransport != "" {
		field("remote_transport", r.RemoteTransport)
	}
}

type worker struct {
	spec     coreSpec
	cancel   context.CancelCauseFunc
	core     string
	done     chan struct{}
	status   proto.Status
	reuse    bool
	legacy   *coreRecord
	retiring atomic.Bool
}
type workerEvent struct {
	worker *worker
	status proto.Status
}

func (a *agent) startWorker(spec coreSpec, adopted *coreProcess) *worker {
	ctx, cancel := context.WithCancelCause(context.Background())
	w := &worker{spec: spec, cancel: cancel, done: make(chan struct{}), status: proto.Status{ID: spec.id, Status: "pending"}, core: a.coreHash, reuse: a.coreReuse && spec.listeners > 0}
	if adopted != nil {
		w.status.Status = "running"
		w.core = adopted.rec.Core
		w.reuse = adopted.rec.Reuse
		if uid, err := processUID(adopted.rec.PID); err == nil && uid == 0 && a.scope.identity.uid != 0 {
			legacy := adopted.rec
			w.legacy = &legacy
		}
	}
	go func() { defer close(w.done); a.supervise(ctx, w, adopted) }()
	return w
}
func (a *agent) supervise(ctx context.Context, w *worker, adopted *coreProcess) {
	id := w.spec.id
	failures := 0
	emit := func(status, msg string) {
		select {
		case a.work <- workerEvent{w, proto.Status{ID: id, Status: status, Msg: msg}}:
		case <-ctx.Done():
		}
	}
	for adopted != nil || (ctx.Err() == nil && !w.retiring.Load()) {
		start := time.Now()
		var err error
		var message string
		if adopted != nil {
			message, err = adopted.watch(ctx, nil, nil, 0)
			adopted = nil
		} else {
			var p coreProcess
			var offset int64
			var done <-chan error
			ready := 0
			if w.reuse {
				ready = w.spec.listeners
			}
			p, offset, done, err = a.scope.spawn(ctx, id, w.spec.config, ready)
			if err == nil {
				message, err = p.watch(ctx, done, func() { emit("running", "") }, offset)
			} else {
				message = coreDiagnostic(a.scope.log(id), offset)
			}
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) > 15*time.Second {
			failures = 0
		}
		failures++
		if message == "" && err != nil {
			message = err.Error()
		}
		if message == "" {
			message = "fwd-core 进程已退出"
		}
		if failures >= 3 {
			emit("error", message)
		} else {
			emit("pending", message)
		}
		delay := time.Duration(1<<min(failures-1, 5)) * time.Second
		select {
		case <-ctx.Done():
			return
		case <-time.After(min(delay, 30*time.Second)):
		}
	}
}

// tail retains only recent output; a verbose child cannot grow agent memory.
type tail struct {
	mu sync.Mutex
	b  []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	const limit = 4096
	if len(p) >= limit {
		t.b = append(t.b[:0], p[len(p)-limit:]...)
	} else {
		if n := len(t.b) + len(p) - limit; n > 0 {
			t.b = append(t.b[:0], t.b[n:]...)
		}
		t.b = append(t.b, p...)
	}
	return len(p), nil
}

// Normalize upstream build identifiers in diagnostics without injecting them
// into the native service's own visible names.
var coreBuildName = regexp.MustCompile(`(?i)[r]ealm(?:_core)?`)

func (t *tail) diagnostic() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	var best string
	bestScore := 0
	for _, line := range bytes.Split(t.b, []byte{'\n'}) {
		text := strings.TrimSpace(strings.ToValidUTF8(string(line), "�"))
		lower := strings.ToLower(text)
		if strings.Contains(lower, "rust_backtrace") || strings.HasPrefix(lower, "stack backtrace:") || strings.HasPrefix(lower, "note:") {
			continue
		}
		prefix := diagnosticPrefix(lower)
		var score int
		switch {
		case prefix != "":
			score = 3
		case strings.Contains(lower, "error"), strings.Contains(lower, "failed"), strings.Contains(lower, "fatal"), strings.Contains(lower, "invalid"):
			score = 2
		case strings.Contains(lower, "panicked"):
			score = 1
		default:
			continue
		}
		if score >= bestScore {
			bestScore = score
			best = prefix + coreBuildName.ReplaceAllString(text, "fwd-core")
		}
	}
	// Bound the panel/status payload; truncation must not split a rune.
	const limit = 512
	if len(best) > limit {
		i := limit - len("…")
		for !utf8.RuneStart(best[i]) {
			i--
		}
		return best[:i] + "…"
	}
	return best
}

func diagnosticPrefix(lower string) string {
	for _, issue := range []struct {
		prefix   string
		patterns []string
	}{
		{"监听端口被占用：", []string{"address already in use", "address in use", "eaddrinuse"}},
		{"监听地址未配置在被控机上：", []string{"cannot assign requested address", "eaddrnotavail"}},
		{"权限不足：", []string{"permission denied", "operation not permitted", "eacces", "eperm"}},
		{"DNS 解析失败：", []string{"failed to resolve", "name or service not known", "temporary failure in name resolution", "no such host", "nodename nor servname provided", "dns error", "nxdomain"}},
		{"配置解析失败：", []string{"failed to parse", "failed to read config"}},
	} {
		for _, pattern := range issue.patterns {
			if strings.Contains(lower, pattern) {
				return issue.prefix
			}
		}
	}
	return ""
}

var coreVersionPattern = regexp.MustCompile(`\b[0-9]+\.[0-9]+\.[0-9]+\b`)

func readCoreVersion(ctx context.Context, bin string, ids ...coreIdentity) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd, close, err := coreCommand(ctx, bin, "--version", ids...)
	if err != nil {
		return "", err
	}
	defer close()
	out, err := cmd.CombinedOutput()
	if err != nil {
		return "", fmt.Errorf("读取 fwd-core 版本失败: %w", err)
	}
	return parseCoreVersion(out)
}

func parseCoreVersion(out []byte) (string, error) {
	if v := coreVersionPattern.Find(out); v != nil {
		return string(v), nil
	}
	return "", fmt.Errorf("fwd-core 未返回可识别的版本号")
}

func coreSupportsReuse(ctx context.Context, bin string, ids ...coreIdentity) bool {
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	cmd, close, err := coreCommand(ctx, bin, "--capabilities", ids...)
	if err != nil {
		return false
	}
	defer close()
	raw, err := cmd.Output()
	return err == nil && strings.TrimSpace(string(raw)) == "reuse-port-v1"
}

// Execute version/capability probes without root or a readable update directory.
// Use the already-open executable as FD 3; the static core needs no loader.
func coreCommand(ctx context.Context, bin, arg string, ids ...coreIdentity) (*exec.Cmd, func(), error) {
	f, err := os.Open(bin)
	if err != nil {
		return nil, nil, err
	}
	cmd := exec.CommandContext(ctx, "/proc/self/fd/3", arg)
	cmd.Args[0] = filepath.Base(bin)
	cmd.ExtraFiles = []*os.File{f}
	var id coreIdentity
	if len(ids) != 0 {
		id = ids[0]
	}
	id.apply(cmd, false)
	return cmd, func() { _ = f.Close() }, nil
}

func (s coreScope) launch(ctx context.Context, id int64, config []byte, running func()) (string, error) {
	p, offset, done, err := s.spawn(ctx, id, config, 0)
	if err != nil {
		return coreDiagnostic(s.log(id), offset), err
	}
	return p.watch(ctx, done, running, offset)
}

func (s coreScope) spawn(ctx context.Context, id int64, config []byte, listeners int) (coreProcess, int64, <-chan error, error) {
	var p coreProcess
	var readyPath string
	if listeners > 0 {
		f, err := os.CreateTemp(filepath.Join(s.dir, "ready"), ".ready-*")
		if err != nil {
			return p, 0, nil, err
		}
		readyPath = f.Name()
		defer os.Remove(readyPath)
		if s.identity.uid != 0 {
			if err := f.Chown(0, int(s.identity.gid)); err != nil {
				f.Close()
				return p, 0, nil, err
			}
			if err := f.Chmod(0620); err != nil {
				f.Close()
				return p, 0, nil, err
			}
		}
		_ = f.Close()
	}

	path, logPath := s.config(id), s.log(id)
	if err := atomicFile(path, config); err != nil {
		return p, 0, nil, err
	}
	if s.identity.uid != 0 {
		if err := os.Chown(path, 0, int(s.identity.gid)); err != nil {
			return p, 0, nil, err
		}
		if err := os.Chmod(path, 0640); err != nil {
			return p, 0, nil, err
		}
	}
	log, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return p, 0, nil, err
	}
	defer log.Close()
	var offset int64
	if info, err := log.Stat(); err == nil {
		offset = info.Size()
	}
	// systemctl kill defaults to signalling the whole service. Ignore the
	// handoff signal in the forwarding process, including across exec.
	cmd := exec.Command("/bin/sh", "-c", `trap '' USR2; exec "$@"`, "fwd-core-launch", s.bin, "-c", path)
	s.identity.apply(cmd, true)
	if listeners > 0 {
		cmd.Env = append(cmd.Env, "FWD_CORE_READY_FILE="+readyPath, "FWD_CORE_REUSE_PORT=1")
	}
	cmd.Stdout, cmd.Stderr = log, log
	if err = cmd.Start(); err != nil {
		return p, 0, nil, err
	}
	_ = log.Close() // child's regular file stays writable across handoff
	pid := cmd.Process.Pid
	pinned := false
	for deadline := time.Now().Add(350 * time.Millisecond); time.Now().Before(deadline); {
		if _, err := processStart(pid); err != nil {
			break
		}
		if _, start, ok := s.owns(pid); ok {
			p, pinned = s.pin(id, pid, start)
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !pinned {
		_ = cmd.Process.Kill() // still our unreaped child
		_ = cmd.Wait()
		return p, offset, nil, fmt.Errorf("fwd-core 启动后立即退出")
	}
	p.rec.Config = configSHA(config)
	p.rec.Core, err = fileSHA(procPath(pid, "exe"))
	if err == nil && listeners > 0 {
		err = waitListeners(ctx, p, readyPath, listeners)
		p.rec.Reuse = err == nil
	}
	if err == nil {
		err = p.persist()
	}
	if err != nil {
		p.close()
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return p, offset, nil, err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	return p, offset, done, nil
}

func waitListeners(ctx context.Context, p coreProcess, path string, expected int) error {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	ticker := time.NewTicker(5 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !p.alive() {
			return fmt.Errorf("候选内核在就绪前退出")
		}
		b, err := os.ReadFile(path)
		if err == nil && bytes.Count(b, []byte("ready\n")) == expected {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}
