package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"syscall"
	"time"

	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
	"github.com/gorilla/websocket"
)

type networkEvent struct {
	conn         *websocket.Conn
	msg          proto.Message
	disconnected bool
}
type agent struct {
	dir, bin           string
	version, baseURL   string
	updater            updateFiles
	state              state
	hasTable           bool
	liveCounterShape   string
	scope              coreScope
	coreHash           string
	coreReuse          bool
	deferCoreMigration bool
	workers            map[int64]*worker
	work               chan workerEvent
	sampler            sampler
	conns              *connCollector
	agentLog           *logbuf.Ring[logbuf.Entry]
}

func getEnv(key, defaultValue string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return defaultValue
}
func wsURL(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("PANEL_URL 必须是有效的 HTTP(S) 地址")
	}
	switch u.Scheme {
	case "http":
		u.Scheme = "ws"
	case "https":
		u.Scheme = "wss"
	default:
		return "", errors.New("PANEL_URL 必须使用 http 或 https")
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/api/agent/ws"
	u.RawPath = ""
	return u.String(), nil
}
func Run(ctx context.Context, version string) (err error) {
	agentLog := logbuf.New[logbuf.Entry](500)
	slog.SetDefault(slog.New(logbuf.Tee(slog.Default().Handler(), agentLog)))
	endpoint, err := wsURL(os.Getenv("PANEL_URL"))
	if err != nil {
		return err
	}
	token := os.Getenv("NODE_TOKEN")
	if len(token) != 32 {
		return errors.New("NODE_TOKEN 必须为 32 字符")
	}
	bin, err := exec.LookPath(getEnv("CORE_BIN", defaultCore))
	if err != nil {
		return err
	}
	bin, err = filepath.EvalSymlinks(bin)
	if err != nil {
		return err
	}
	bin, err = filepath.Abs(bin)
	if err != nil {
		return err
	}
	a := &agent{conns: newConnCollector(), agentLog: agentLog, dir: getEnv("DATA_DIR", defaultData), bin: bin, version: version, baseURL: os.Getenv("PANEL_URL"), workers: make(map[int64]*worker), work: make(chan workerEvent, 64)}
	if a.scope, err = getCoreScope(a.dir, bin); err != nil {
		return err
	}
	a.dir = a.scope.dir
	// Adopt the old data plane on the first (old-unit) start. Rotate its
	// listeners only after the second start has the new sandbox, so the
	// replacements never retain the old capability bounding set.
	a.deferCoreMigration = managedService(a.scope.cgroup) && !noNewPrivileges()
	if os.Geteuid() == 0 {
		if a.scope.identity, err = ensureCoreUser(); err != nil {
			return err
		}
	}
	coreVersion, err := readCoreVersion(ctx, bin, a.scope.identity)
	if err != nil {
		return err
	}
	a.coreReuse = coreSupportsReuse(ctx, bin, a.scope.identity)
	if a.coreHash, err = fileSHA(bin); err != nil {
		return err
	}
	if a.updater, err = updatePaths(a.dir, bin); err != nil {
		return err
	}
	if err = a.scope.prepareDirs(); err != nil {
		return err
	}
	lock, err := os.OpenFile(filepath.Join(a.dir, ".agent.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return fmt.Errorf("无法独占 agent DATA_DIR: %w", err)
	}
	id := sha256.Sum256([]byte(endpoint + "\n" + token))
	if err = a.load(hex.EncodeToString(id[:])); err != nil {
		return err
	}
	if err = validateSnapshot(a.state.Rules); err != nil {
		return fmt.Errorf("持久化规则无效: %w", err)
	}
	if a.state.CoreMode != "" && !proto.ValidCoreMode(a.state.CoreMode) {
		return errors.New("持久化运行模式无效")
	}
	if a.hasTable, err = tableExists(); err != nil {
		return err
	}
	if !a.hasTable {
		a.state.Baseline = nil
	}
	if err = a.collect(); err != nil {
		return err
	}
	if err = a.rebuild(counterSpec(a.state.Rules), false); err != nil {
		return err
	}
	if err = a.adopt(a.expectedSpecs()); err != nil {
		return err
	}
	a.reconcile(false)
	a.sampler.read()
	host, _ := os.Hostname()
	hello := proto.Hello{Version: version, UpgradeSupported: true, LogsSupported: true, AddressProbes: true, MergedSupported: true, Hostname: host, Arch: runtime.GOARCH, Stream: a.state.Stream, CoreVersion: coreVersion}
	hello.CoreRolling = len(a.oldCoreWorkers()) > 0 || (a.deferCoreMigration && a.hasLegacyWorkers())
	netCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	events := make(chan networkEvent, 32)
	done := make(chan struct{})
	go func() { defer close(done); connect(netCtx, endpoint, token, hello, events) }()
	connDone := make(chan struct{})
	go func() { defer close(connDone); a.conns.run(netCtx) }()
	defer func() { cancel(); <-done; <-connDone }()
	slog.Info("agent 启动", "version", version)
	err = a.loop(ctx, events)
	cancel()
	if ctx.Err() != nil && !handoff(ctx) {
		return a.shutdown()
	}
	a.stopWorkers(ErrHandoff)
	if err := a.collect(); err != nil {
		slog.Warn("移交流量计数失败", "error", err)
	}
	if errors.Is(err, ErrHandoff) || handoff(ctx) {
		return nil
	}
	return err
}
func connect(ctx context.Context, endpoint, token string, hello proto.Hello, events chan<- networkEvent) {
	headers := http.Header{"Authorization": []string{"Bearer " + token}}
	dialer := websocket.Dialer{HandshakeTimeout: 6 * time.Second, Proxy: http.ProxyFromEnvironment}
	delay := time.Second
	for ctx.Err() == nil {
		start := time.Now()
		c, resp, err := dialer.DialContext(ctx, endpoint, headers)
		if err == nil {
			watch := context.AfterFunc(ctx, func() { c.Close() })
			err = serveLink(ctx, c, hello, events, func(ctx context.Context) { refreshAddresses(ctx, endpoint, token) })
			watch()
			c.Close()
			select {
			case events <- networkEvent{conn: c, disconnected: true}:
			case <-ctx.Done():
				return
			}
		} else if resp != nil && resp.Body != nil {
			resp.Body.Close()
		}
		if ctx.Err() != nil {
			return
		}
		if time.Since(start) >= 30*time.Second {
			delay = time.Second
		}
		slog.Debug("等待重连面板", "error", err, "delay", delay)
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(2*delay, 30*time.Second)
	}
}
func send(c *websocket.Conn, msg proto.Message) error {
	if err := c.SetWriteDeadline(time.Now().Add(3 * time.Second)); err != nil {
		return err
	}
	return c.WriteJSON(msg)
}
func serveLink(ctx context.Context, c *websocket.Conn, hello proto.Hello, events chan<- networkEvent, probe func(context.Context)) error {
	probeCtx, stop := context.WithCancel(ctx)
	var done chan struct{}
	defer func() {
		stop()
		if done != nil {
			<-done
		}
	}()
	// hello is the only application frame written before the reader feeds the
	// main loop; all subsequent data frames are written by that loop alone.
	if err := send(c, proto.New("hello", hello)); err != nil {
		return err
	}
	c.SetReadLimit(proto.MaxFrame)
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Second))
	for {
		var msg proto.Message
		if err := proto.ReadFrame(c, &msg); err != nil {
			return err
		}
		_ = c.SetReadDeadline(time.Now().Add(50 * time.Second))
		if msg.Type == "sync" && done == nil && probe != nil {
			done = make(chan struct{})
			go func() { defer close(done); probe(probeCtx) }()
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case events <- networkEvent{conn: c, msg: msg}:
		}
	}
}
func (a *agent) loop(ctx context.Context, events <-chan networkEvent) error {
	var active *websocket.Conn
	jobs := make(chan stagedUpdate, 1)
	busy := false
	boot := time.Now()
	var revision uint64
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	var nftFailed bool
	updateNft := func(force bool) {
		err := a.rebuild(counterSpec(a.state.Rules), force)
		if err != nil && !nftFailed {
			slog.Warn("更新 nftables 计数规则失败", "error", err)
		}
		nftFailed = err != nil
	}
	publish := func(msg proto.Message) {
		if active != nil && send(active, msg) != nil {
			active.Close()
			active = nil
		}
	}
	status := func() {
		if active == nil {
			return
		}
		v := proto.Statuses{Rules: a.ruleStatuses()}
		sort.Slice(v.Rules, func(i, j int) bool { return v.Rules[i].ID < v.Rules[j].ID })
		m := proto.New("status", v)
		m.Revision = revision
		publish(m)
	}
	report := func() {
		sys := a.sampleSystem()
		if active == nil {
			return
		}
		b, err := a.stage(sys)
		if err != nil {
			slog.Warn("保存待确认流量失败", "error", err)
			return
		}
		m := proto.New("report", b.Report)
		m.Seq = b.Seq
		publish(m)
	}
	sendUpgrade := func(state, msg string) {
		publish(proto.New("upgrade_status", proto.UpgradeStatus{State: state, Msg: msg}))
	}
	var coreQueue []int64
	var coreWorker *worker
	var startupResult string
	coreFailed := false
	advanceCore := func() {
		coreWorker = nil
		for len(coreQueue) > 0 {
			id := coreQueue[0]
			coreQueue = coreQueue[1:]
			previous := a.workers[id]
			if previous == nil {
				continue
			}
			var finish func(bool)
			if previous.legacy != nil {
				if !previous.reuse || !a.coreReuse {
					slog.Warn("旧内核不支持无缝切换 UID；保持现有转发，等规则自然重启", "worker", id)
					continue
				}
				var err error
				if finish, err = a.moveLegacyListeners(previous); err != nil {
					slog.Warn("不能无缝切换旧监听属主；保持现有转发", "worker", id, "error", err)
					continue
				}
			}
			if previous.reuse && a.coreReuse {
				previous.retiring.Store(true)
				p, _, _, err := a.scope.spawn(ctx, id, previous.spec.config, previous.spec.listeners)
				if err != nil {
					if finish != nil {
						finish(false)
					}
					previous.retiring.Store(false)
					coreFailed = true
					slog.Warn("候选内核未就绪，保留旧转发", "worker", id, "error", err)
					select {
					case <-previous.done:
						a.workers[id] = a.startWorker(previous.spec, nil)
					default:
					}
					continue
				}
				if finish != nil {
					finish(true)
				}
				previous.cancel(nil)
				<-previous.done
				a.workers[id] = a.startWorker(previous.spec, &p)
				status()
				continue
			}

			previous.cancel(nil)
			<-previous.done
			coreWorker = a.startWorker(previous.spec, nil)
			a.workers[id] = coreWorker
			return
		}
		startupResult = "done"
		msg := ""
		if coreFailed {
			startupResult = "failed"
			msg = "部分规则未能用新内核启动"
		}
		if active != nil {
			sendUpgrade(startupResult, msg)
		}
	}
	coreQueue = a.oldCoreWorkers()
	if len(coreQueue) > 0 {
		advanceCore()
	}
	probeTick := time.NewTicker(probeInterval)
	defer probeTick.Stop()
	probeResults := make(chan map[string]proto.Health, 1)
	probing, hasProbes := false, false
	probe := func() {
		if probing {
			return
		}
		rules := a.state.Rules
		if len(rules) == 0 {
			return
		}
		probing = true
		go func() { d := &net.Dialer{}; probeResults <- probeRound(ctx, rules, d.DialContext, probeJitter) }()
	}
	if len(a.state.Rules) > 0 {
		probe()
	}
	reconcile := func(retry bool) {
		if a.reconcile(retry) {
			status()
		}
		if coreWorker != nil && a.workers[coreWorker.spec.id] != coreWorker {
			advanceCore()
		}
	}
	checkHardening := os.Geteuid() == 0 && managedService(a.scope.cgroup)
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-probeTick.C:
			probe()
		case results := <-probeResults:
			probing = false
			if len(results) == 0 {
				continue
			}
			hasProbes = true
			next := a.state
			next.Health = updateHealth(a.state.Health, a.state.Rules, results)
			if err := a.save(next); err != nil {
				slog.Warn("保存目标健康状态失败", "error", err)
				continue
			}
			reconcile(false)
			if hasPendingHealth(a.state.Health) {
				report()
			}
		case u := <-jobs:
			busy = false
			if u.dir != "" {
				_ = os.RemoveAll(u.dir)
			}
			if u.err != nil {
				sendUpgrade("failed", u.err.Error())
				continue
			}
			if active == nil {
				continue
			}
			sendUpgrade("installing", "")
			if active == nil {
				continue
			}
			if err := a.updater.apply(u); err != nil {
				sendUpgrade("failed", "无法提交更新")
				continue
			}
			return ErrHandoff
		case e := <-events:
			if e.disconnected {
				if active == e.conn {
					slog.Info("面板连接断开，保持现有转发")
					active = nil
				}
				continue
			}
			switch e.msg.Type {
			case "sync":
				var sync proto.Sync
				if err := json.Unmarshal(e.msg.Data, &sync); err != nil || validateSnapshot(sync.Rules) != nil || (sync.CoreMode != "" && !proto.ValidCoreMode(sync.CoreMode)) {
					e.conn.Close()
					continue
				}
				isNew := active != e.conn
				active = e.conn
				revision = e.msg.Revision
				if isNew {
					slog.Info("已连接面板")
				}
				next := a.state
				next.Rules = sync.Rules
				next.CoreMode = sync.CoreMode
				next.Health = trimHealth(a.state.Health, sync.Rules)
				if next.CoreMode != proto.ModeMerged {
					next.Blocked = nil
				}
				if err := a.save(next); err != nil {
					slog.Warn("保存规则失败", "error", err)
					active.Close()
					active = nil
					continue
				}
				updateNft(false)
				reconcile(true)
				if !hasProbes {
					probe()
				}
				status()
				if isNew {
					if m, err := a.updater.read(); err == nil && m.Phase == "failed" {
						sendUpgrade("failed", "新版本启动失败，已回滚")
					} else if startupResult != "" {
						msg := ""
						if startupResult == "failed" {
							msg = "部分规则未能用新内核启动"
						}
						sendUpgrade(startupResult, msg)
					}
					report()
				}
			case "logs_request":
				if active != e.conn {
					continue
				}
				var req proto.LogsRequest
				if json.Unmarshal(e.msg.Data, &req) != nil {
					e.conn.Close()
					continue
				}
				if result, ok := a.logs(req); ok {
					publish(proto.New("logs_response", result))
				}
			case "upgrade":
				if active != e.conn || busy || coreWorker != nil {
					continue
				}
				var u proto.Upgrade
				if json.Unmarshal(e.msg.Data, &u) != nil {
					e.conn.Close()
					continue
				}
				busy = true
				sendUpgrade("downloading", "")
				go func() { jobs <- stageUpdate(ctx, a.updater, a.baseURL, a.version, u, a.scope.identity) }()
			case "ack":
				if active != e.conn {
					continue
				}
				var ack proto.Ack
				if json.Unmarshal(e.msg.Data, &ack) != nil {
					continue
				}
				ok, err := a.ack(ack.Seq)
				if err != nil {
					slog.Warn("保存流量确认失败", "error", err)
				} else if ok && (len(a.state.Pending) > 0 || hasPendingHealth(a.state.Health)) {
					report()
				}
			default:
				e.conn.Close()
			}
		case e := <-a.work:
			if a.workers[e.status.ID] != e.worker {
				continue
			}
			if e.status.Status == "error" && e.worker.status != e.status {
				slog.Warn("fwd-core 连续失败", "rule_id", e.status.ID, "message", e.status.Msg)
			}
			e.worker.status = e.status
			status()
			if e.worker == coreWorker {
				if e.status.Status != "running" {
					coreFailed = true
				}
				advanceCore()
			}
		case <-ticker.C:
			if active != nil && time.Since(boot) >= 60*time.Second && !busy {
				if m, err := a.updater.read(); err == nil && m.Phase == "installed" && m.Target == a.version {
					a.updater.clear()
				}
			}
			if checkHardening && !busy && coreWorker == nil {
				if _, err := a.updater.read(); errors.Is(err, os.ErrNotExist) {
					checkHardening = false
					if changed, err := ConfigureService(); err != nil {
						slog.Error("自动加固被控服务失败", "error", err)
					} else if changed {
						slog.Info("已加载被控服务加固配置，保留内核并交接")
						return ErrHandoff
					}
				}
			}
			if err := a.collect(); err != nil {
				if !nftFailed {
					slog.Warn("读取 nftables 计数失败", "error", err)
				}
				nftFailed = true
				if present, check := tableExists(); check == nil && !present {
					a.hasTable = false
					a.state.Baseline = nil
				}
			}
			updateNft(nftFailed)
			a.conns.configure(a.state.Rules)
			if len(a.state.Blocked) > 0 {
				reconcile(true)
			}
			report()
		}
	}
}
func validateSnapshot(rules []proto.Rule) error {
	if len(rules) > proto.MaxRules {
		return errors.New("规则数量超限")
	}
	ids := make(map[int64]bool)
	ports := make(map[int]bool)
	for _, r := range rules {
		if err := proto.ValidateRule(r); err != nil {
			return err
		}
		if r.ID < 1 || r.ID == mergedWorkerID || ids[r.ID] || ports[r.ListenPort] {
			return errors.New("无效或重复的规则")
		}

		ids[r.ID] = true
		ports[r.ListenPort] = true
	}
	return nil
}
func (a *agent) stopWorkers(cause error) {
	for _, w := range a.workers {
		w.cancel(cause)
	}
	for _, w := range a.workers {
		<-w.done
	}
}
func (a *agent) shutdown() error {
	a.stopWorkers(nil)
	err := errors.Join(a.scope.stopAll(), a.collect())
	if e := deleteTable(); e != nil {
		err = errors.Join(err, e)
	} else {
		next := a.state
		next.Baseline = nil
		next.CounterGeneration, next.CounterShape, next.CounterSpec = "", "", ""
		err = errors.Join(err, a.save(next))
	}
	slog.Info("agent 已停止")
	return err
}
