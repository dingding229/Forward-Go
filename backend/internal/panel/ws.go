package panel

import (
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"forward-go/internal/proto"
	"forward-go/internal/seal"
	"github.com/gorilla/websocket"
)

var upgrader = websocket.Upgrader{HandshakeTimeout: 5 * time.Second, Error: func(w http.ResponseWriter, r *http.Request, status int, reason error) {
	respondError(w, &apiError{status, "无法升级为 WebSocket 连接"})
}}

type peer struct {
	conn            *websocket.Conn
	arch            string
	supportsUpgrade bool
	supportsLogs    bool
	supportsMerged  bool
	token           string
	wake            chan struct{}
	acks            chan proto.Message
	stop            chan struct{}
	writeMu         sync.Mutex
	closing         bool // protected by writeMu
	logMu           sync.Mutex
	logRequests     map[string]chan proto.LogsResponse
	// Fields below are protected by server.mu.
	snapshot proto.Message
	revision uint64
	terminal bool
}

func (p *peer) enqueue(sync proto.Sync) {
	p.revision++
	p.snapshot = proto.New("sync", sync)
	p.snapshot.Revision = p.revision
	select {
	case p.wake <- struct{}{}:
	default:
	}
}

// Send the terminal snapshot before the node is deleted. Once sent, no
// older snapshot may follow it. The reader briefly awaits a status reply.
func (p *peer) finish() error {
	p.terminal = true
	p.revision++
	msg := proto.New("sync", proto.Sync{Rules: []proto.Rule{}})
	msg.Revision = p.revision
	if err := p.write(msg, true); err != nil {
		p.conn.Close()
		return err
	}
	time.AfterFunc(8*time.Second, func() { p.conn.Close() })
	return nil
}

func (p *peer) write(msg proto.Message, terminal bool) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()
	if p.closing {
		return nil
	}
	p.closing = terminal
	if err := p.conn.SetWriteDeadline(time.Now().Add(4 * time.Second)); err != nil {
		return err
	}
	return p.conn.WriteJSON(msg)
}

func (s *server) pushSync(id int64) {
	p := s.peers[id]
	if p == nil {
		return
	}
	if err := s.loadSync(id, p); err != nil {
		slog.Warn("读取同步规则失败", "node_id", id, "error", err)
		p.conn.Close()
	}
}
func (s *server) loadSync(id int64, p *peer) error {
	rows, err := s.db.Query(`SELECT id,listen_addr,listen_port,remote,extra_remotes,balance,protocol,listen_transport,remote_transport,conn_log,health_check,failover FROM rules WHERE node_id=? AND enabled=1 ORDER BY id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]proto.Rule, 0)
	for rows.Next() {
		var r proto.Rule
		var extra string
		if err := rows.Scan(&r.ID, &r.ListenAddr, &r.ListenPort, &r.Remote, &extra, &r.Balance, &r.Protocol, &r.ListenTransport, &r.RemoteTransport, &r.ConnLog, &r.HealthCheck, &r.Failover); err != nil {
			return err
		}
		if err := json.Unmarshal([]byte(extra), &r.ExtraRemotes); err != nil {
			return err
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	var mode string
	if err := s.db.QueryRow(`SELECT core_mode FROM nodes WHERE id=?`, id).Scan(&mode); err != nil {
		return err
	}
	if !p.supportsMerged {
		mode = proto.ModePerRule
	}
	p.enqueue(proto.Sync{Rules: out, CoreMode: mode})
	return nil
}
func (s *server) writePeer(p *peer) {
	defer p.conn.Close()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	s.mu.Lock()
	initial := p.snapshot
	s.mu.Unlock()
	if p.write(initial, false) != nil {
		return
	}
	sent := initial.Revision
	for {
		var msg proto.Message
		select {
		case <-p.stop:
			return
		case <-ping.C:
			if p.conn.WriteControl(websocket.PingMessage, nil, time.Now().Add(4*time.Second)) != nil {
				return
			}
			continue
		case msg = <-p.acks:
		case <-p.wake:
			s.mu.Lock()
			msg = p.snapshot
			s.mu.Unlock()
			if msg.Revision == sent {
				continue
			}
			sent = msg.Revision

		}
		if p.write(msg, false) != nil {
			return
		}
	}
}

func (p *peer) disconnect() {
	_ = p.conn.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(150*time.Millisecond))
	p.conn.Close()
}
func (s *server) nodeForToken(token string) (int64, error) {
	rows, err := s.db.Query(`SELECT id,token FROM nodes`)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var found int64
	for rows.Next() {
		var id int64
		var current string
		if err := rows.Scan(&id, &current); err != nil {
			return 0, err
		}
		if secretEqual(current, token) {
			found = id
		}
	}
	return found, rows.Err()
}
func (s *server) agentWS(w http.ResponseWriter, r *http.Request) {
	token := bearer(r)
	if len(token) != 32 || r.URL.RawQuery != "" {
		respondError(w, &apiError{401, "节点令牌必须通过 Authorization 提供"})
		return
	}
	id, err := s.nodeForToken(token)
	if err != nil {
		respondError(w, err)
		return
	}
	if id == 0 {
		respondError(w, &apiError{401, "节点令牌无效"})
		return
	}
	c, err := upgrader.Upgrade(w, r, w.Header())
	if err != nil {
		return
	}
	defer c.Close()
	c.SetReadLimit(proto.MaxFrame)
	_ = c.SetReadDeadline(time.Now().Add(8 * time.Second))
	var msg proto.Message
	var hello proto.Hello
	if err = proto.ReadFrame(c, &msg); err != nil || msg.Type != "hello" || json.Unmarshal(msg.Data, &hello) != nil || len(hello.Stream) > 64 || len(hello.Version) > 64 || len(hello.CoreVersion) > 64 || len(hello.Arch) > 16 {
		return
	}
	_ = c.SetReadDeadline(time.Now().Add(50 * time.Second))
	c.SetPongHandler(func(string) error { return c.SetReadDeadline(time.Now().Add(50 * time.Second)) })
	p := &peer{conn: c, arch: hello.Arch, supportsUpgrade: hello.UpgradeSupported, supportsLogs: hello.LogsSupported, supportsMerged: hello.MergedSupported, token: token, wake: make(chan struct{}, 1), acks: make(chan proto.Message, 8), stop: make(chan struct{})}
	s.mu.Lock()
	var current string
	if err = s.db.QueryRow(`SELECT token FROM nodes WHERE id=?`, id).Scan(&current); err != nil || !secretEqual(current, token) {
		s.mu.Unlock()
		return
	}
	if err = s.loadSync(id, p); err != nil {
		s.mu.Unlock()
		slog.Warn("初始同步失败", "node_id", id, "error", err)
		return
	}
	ip := s.clientIP(r) // recalculate on each hello using the current proxy snapshot
	now := time.Now().Unix()
	_, err = s.db.Exec(`UPDATE nodes SET last_seen=?,agent_version=?,core_version=?,ip=?,address_probes=?,
		ipv4=CASE WHEN ? THEN ipv4 ELSE '' END,ipv6=CASE WHEN ? THEN ipv6 ELSE '' END WHERE id=?`,
		now, hello.Version, hello.CoreVersion, ip, hello.AddressProbes, hello.AddressProbes, hello.AddressProbes, id)
	if err == nil {
		err = s.reconcileUpgradeOnHello(id, hello, now)
	}

	if err != nil {
		s.mu.Unlock()
		slog.Warn("更新节点信息失败", "node_id", id, "error", err)
		return
	}
	old := s.peers[id]
	s.peers[id] = p
	if old != nil {
		old.disconnect()
	}
	s.mu.Unlock()
	slog.Info("节点上线", "node_id", id, "ip", ip)
	defer func() {
		close(p.stop)
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.peers[id] != p {
			return
		}
		delete(s.peers, id)
		if _, err := s.db.Exec(`UPDATE rules SET status='pending',status_msg='' WHERE node_id=?`, id); err != nil {
			slog.Warn("更新离线状态失败", "node_id", id, "error", err)
		}
		slog.Info("节点离线", "node_id", id)
	}()
	go s.writePeer(p)
	for {
		msg = proto.Message{}
		if proto.ReadFrame(c, &msg) != nil {
			return
		}
		s.mu.Lock()
		if p.terminal {
			var v proto.Statuses
			done := msg.Type == "status" && (msg.Revision == 0 || msg.Revision == p.revision) && json.Unmarshal(msg.Data, &v) == nil && len(v.Rules) == 0
			s.mu.Unlock()
			if done {
				return
			}
			continue
		}
		if s.peers[id] != p {
			s.mu.Unlock()
			return
		}
		var ack bool
		switch msg.Type {
		case "status":
			var v proto.Statuses
			err = json.Unmarshal(msg.Data, &v)
			if err == nil && (msg.Revision == 0 || msg.Revision == p.revision) {
				err = s.applyStatuses(id, v)
			}
		case "logs_response":
			err = p.receiveLogs(msg.Data)
		case "upgrade_status":
			var v proto.UpgradeStatus
			err = json.Unmarshal(msg.Data, &v)
			if err == nil {
				err = s.applyUpgradeStatus(id, v)
			}
		case "report":
			var v proto.Report
			err = json.Unmarshal(msg.Data, &v)
			if msg.Seq <= 0 {
				err = errors.New("无效 report seq")
			}
			if err == nil {
				now := time.Now()
				err = applyReport(s.db, id, hello.Stream, msg.Seq, v, now, s.localHour(now).Unix(), now.Add(-days(s.settings().ConnDays)).Unix())
				ack = err == nil
			}
		default:
			err = errors.New("未知 agent 消息")
		}
		s.mu.Unlock()
		if err != nil {
			slog.Warn("处理节点消息失败", "node_id", id, "error", err)
			return
		}
		if ack {
			select {
			case p.acks <- proto.New("ack", proto.Ack{Seq: msg.Seq}):
			default:
				return
			}
		}
	}
}

func (s *server) applyStatuses(id int64, v proto.Statuses) error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE rules SET status='stopped',status_msg='' WHERE node_id=? AND enabled=0 AND status<>'stopped'`, id); err != nil {
		return err
	}
	for _, st := range v.Rules {
		switch st.Status {
		case "running", "error", "pending", "stopped":
		default:
			continue
		}
		if _, err = tx.Exec(`UPDATE rules SET status=?,status_msg=? WHERE node_id=? AND id=? AND enabled=1`, st.Status, st.Msg, id, st.ID); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (s *server) reconcileUpgradeOnHello(id int64, hello proto.Hello, now int64) error {
	if hello.CoreVersion != coreReleaseVersion || hello.CoreRolling {
		return nil
	}
	var state, target string
	err := s.db.QueryRow(`SELECT state,target FROM upgrades WHERE node_id=?`, id).Scan(&state, &target)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	switch state {
	case "failed", "pending", "downloading", "installing":
	default:
		return nil
	}
	if seal.Version(hello.Version) == "" || seal.Version(target) == "" || seal.Newer(target, hello.Version) {
		return nil
	}
	res, err := s.db.Exec(`UPDATE upgrades SET state='done',msg='',updated_at=? WHERE node_id=? AND state=? AND target=?`, now, id, state, target)
	if err != nil {
		return err
	}
	if state == "installing" && target == hello.Version {
		if n, _ := res.RowsAffected(); n > 0 {
			s.auditUpgrade(id, true)
		}
	}
	return nil
}
