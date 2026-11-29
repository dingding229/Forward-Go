package agent

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/sys/unix"
)

const defaultData = "/var/lib/fwd-agent"
const defaultCore = "/usr/local/bin/fwd-core"

type coreRecord struct {
	PID    int    `json:"pid"`
	Start  uint64 `json:"start_time"`
	Config string `json:"config_sha256"`
	Core   string `json:"core_sha256"`
	Boot   string `json:"boot_id"`
	Reuse  bool   `json:"reuse_port,omitempty"`
}

type coreScope struct {
	dir, bin, cgroup, boot string
	identity               coreIdentity
}

func getCoreScope(dir, bin string) (coreScope, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return coreScope{}, err
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return coreScope{}, err
	}
	cg, err := os.ReadFile("/proc/self/cgroup")
	if err != nil {
		return coreScope{}, err
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return coreScope{}, err
	}
	return coreScope{dir: dir, bin: bin, cgroup: string(cg), boot: strings.TrimSpace(string(boot))}, nil
}

func (s coreScope) config(id int64) string {
	return filepath.Join(s.dir, "rules", fmt.Sprintf("%d.toml", id))
}
func (s coreScope) record(id int64) string {
	return filepath.Join(s.dir, "run", fmt.Sprintf("%d.json", id))
}
func (s coreScope) log(id int64) string {
	return filepath.Join(s.dir, "logs", fmt.Sprintf("%d.log", id))
}
func procPath(pid int, name string) string { return "/proc/" + strconv.Itoa(pid) + "/" + name }

// comm is parenthesized, may contain spaces, newlines and literal ')'.
func statStart(raw []byte) (uint64, error) {
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return 0, errors.New("invalid process stat")
	}
	fields := bytes.Fields(raw[end+1:])
	if len(fields) < 20 || bytes.Equal(fields[0], []byte("Z")) || bytes.Equal(fields[0], []byte("X")) {
		return 0, errors.New("process exited or invalid stat")
	}
	return strconv.ParseUint(string(fields[19]), 10, 64)
}

func processStart(pid int) (uint64, error) {
	b, err := os.ReadFile(procPath(pid, "stat"))
	if err != nil {
		return 0, err
	}
	return statStart(b)
}

func (s coreScope) owns(pid int) (int64, uint64, bool) {
	if pid <= 1 || pid == os.Getpid() {
		return 0, 0, false
	}
	exe, err := os.Readlink(procPath(pid, "exe"))
	path := strings.TrimSuffix(exe, " (deleted)")
	if err != nil || (path != s.bin && !(s.bin == managedCore && path == defaultCore)) {
		return 0, 0, false
	}
	start, err := processStart(pid)
	if err != nil {
		return 0, 0, false
	}
	cg, err := os.ReadFile(procPath(pid, "cgroup"))
	if err != nil || string(cg) != s.cgroup {
		return 0, 0, false
	}
	argv, err := os.ReadFile(procPath(pid, "cmdline"))
	args := strings.Split(string(argv), "\x00")
	if err != nil || len(args) != 4 || args[3] != "" || (args[0] != filepath.Base(s.bin) && args[0] != path) || args[1] != "-c" {
		return 0, 0, false
	}
	id, err := strconv.ParseInt(strings.TrimSuffix(filepath.Base(args[2]), ".toml"), 10, 64)
	if err != nil || id < 1 || args[2] != s.config(id) {
		return 0, 0, false
	}
	current, err := processStart(pid)
	return id, start, err == nil && start == current
}

func fileSHA(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}
func configSHA(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Only ever signal a process discovered independently in /proc, never a PID
// supplied by a record. On older kernels recheck ownership before signalling.
type coreProcess struct {
	scope coreScope
	id    int64
	rec   coreRecord
	fd    int
}

func (s coreScope) pin(id int64, pid int, start uint64) (coreProcess, bool) {
	fd, err := unix.PidfdOpen(pid, 0)
	if err != nil {
		fd = -1
	}
	p := coreProcess{s, id, coreRecord{PID: pid, Start: start, Boot: s.boot}, fd}
	if !p.same() {
		p.close()
		return p, false
	}
	return p, true
}
func (p coreProcess) same() bool {
	id, start, ok := p.scope.owns(p.rec.PID)
	return ok && id == p.id && start == p.rec.Start
}
func (p coreProcess) close() {
	if p.fd >= 0 {
		_ = unix.Close(p.fd)
	}
}
func (p coreProcess) alive() bool {
	if p.fd >= 0 {
		fds := []unix.PollFd{{Fd: int32(p.fd), Events: unix.POLLIN}}
		n, err := unix.Poll(fds, 0)
		return err == unix.EINTR || (err == nil && n == 0)
	}
	return unix.Kill(p.rec.PID, 0) == nil && p.same()
}
func (p coreProcess) signal(sig unix.Signal) error {
	if p.fd >= 0 {
		err := unix.PidfdSendSignal(p.fd, sig, nil, 0)
		if !errors.Is(err, unix.ENOSYS) && !errors.Is(err, unix.EPERM) {
			return err
		}
	}
	if p.same() {
		return unix.Kill(p.rec.PID, sig)
	}
	return unix.ESRCH
}
func (p coreProcess) stop() error { return stopProcesses([]coreProcess{p}) }

func stopProcesses(procs []coreProcess) error {
	var errs error
	signalAll := func(signal unix.Signal) {
		for _, p := range procs {
			if err := p.signal(signal); err != nil && !errors.Is(err, unix.ESRCH) {
				errs = errors.Join(errs, fmt.Errorf("停止 fwd-core %d: %w", p.rec.PID, err))
			}
		}
	}
	wait := func(d time.Duration) {
		for end := time.Now().Add(d); len(procs) > 0; {
			procs = appendLive(procs)
			if len(procs) == 0 || !time.Now().Before(end) {
				return
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
	signalAll(unix.SIGTERM)
	wait(2 * time.Second)
	signalAll(unix.SIGKILL)
	wait(time.Second)
	for _, p := range procs {
		errs = errors.Join(errs, fmt.Errorf("fwd-core %d 未退出", p.rec.PID))
	}
	return errs
}

func appendLive(procs []coreProcess) []coreProcess {
	out := procs[:0]
	for _, p := range procs {
		if p.alive() {
			out = append(out, p)
		}
	}
	return out
}

func (s coreScope) scan(visit func(coreProcess) error) error {
	proc, err := os.ReadDir("/proc")
	if err != nil {
		return err
	}
	var result error
	for _, e := range proc {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		id, start, ok := s.owns(pid)
		if !ok {
			continue
		}
		p, ok := s.pin(id, pid, start)
		if !ok {
			continue
		}
		result = errors.Join(result, visit(p)) // visitor owns the descriptor
	}
	return result
}

func (s coreScope) readRecord(id int64) (r coreRecord, err error) {
	var raw []byte
	if raw, err = os.ReadFile(s.record(id)); err == nil {
		err = json.Unmarshal(raw, &r)
	}
	return
}

func (s coreScope) match(p coreProcess, config string) (coreRecord, bool) {
	rec, err := s.readRecord(p.id)
	if err != nil || rec.PID != p.rec.PID || rec.Start != p.rec.Start || rec.Boot != s.boot || rec.Config != config {
		return rec, false
	}

	if disk, err := fileSHA(s.config(p.id)); err != nil || disk != config {
		return rec, false
	}
	actual, err := fileSHA(procPath(rec.PID, "exe"))
	return rec, err == nil && actual == rec.Core && p.alive()
}

var ErrHandoff = errors.New("agent handoff")

func handoff(ctx context.Context) bool { return errors.Is(context.Cause(ctx), ErrHandoff) }

var recordsMu sync.Mutex

func (p coreProcess) persist() error {
	recordsMu.Lock()
	defer recordsMu.Unlock()
	raw, err := json.Marshal(p.rec)
	if err != nil {
		return err
	}
	return atomicFile(p.scope.record(p.id), raw)
}

func (p coreProcess) watch(ctx context.Context, child <-chan error, stable func(), offset int64) (string, error) {
	defer p.close()
	keep := false
	defer func() {
		if !keep {
			recordsMu.Lock()
			if last, err := p.scope.readRecord(p.id); err == nil && last.PID == p.rec.PID && last.Start == p.rec.Start {
				_ = os.Remove(p.scope.record(p.id))
			}
			recordsMu.Unlock()
		}
	}()
	interval := 250 * time.Millisecond
	if p.fd < 0 {
		interval = time.Second
	}
	poll := time.NewTicker(interval)
	defer poll.Stop()
	rotate := time.NewTicker(time.Second)
	defer rotate.Stop()
	var ready <-chan time.Time
	if stable != nil {
		t := time.NewTimer(350 * time.Millisecond)
		defer t.Stop()
		ready = t.C
	}
	logPath := p.scope.log(p.id)
	fail := func(err error) (string, error) { return coreDiagnostic(logPath, offset), err }
	for {
		select {
		case <-ctx.Done():
			if handoff(ctx) {
				keep = true
				return "", ctx.Err()
			}
			if err := p.stop(); err != nil {
				keep = true
				return "", err
			}
			if child != nil {
				<-child
			}
			return "", ctx.Err()
		case err := <-child:
			return fail(err)
		case <-poll.C:
			if child == nil && !p.alive() {
				return fail(nil)
			}
		case <-rotate.C:
			if rotated, _ := rotateCoreLog(logPath); rotated {
				offset = 0
			}
		case <-ready:
			ready = nil
			if p.alive() {
				stable()
			}
		}
	}
}

func (s coreScope) stopAll() error {
	var procs []coreProcess
	err := s.scan(func(p coreProcess) error { procs = append(procs, p); return nil })
	err = errors.Join(err, stopProcesses(append([]coreProcess(nil), procs...)))
	for _, p := range procs {
		if !p.alive() {
			_ = os.Remove(s.record(p.id))
		}
		p.close()
	}
	return err
}
