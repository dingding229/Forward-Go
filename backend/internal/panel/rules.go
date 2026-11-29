package panel

import (
	"database/sql"
	"encoding/json"
	"errors"
	"forward-go/internal/ipgeo"
	"forward-go/internal/proto"
	"net"
	"net/http"
	"strings"
	"time"
)

func (s *server) ruleWithGeo(r rule) rule {
	r.TargetGeo = nil
	add := func(target string) {
		host, _, err := net.SplitHostPort(target)
		if err != nil {
			return
		}
		if info := s.geo.Lookup(host); info != nil {
			if r.TargetGeo == nil {
				r.TargetGeo = make(map[string]*ipgeo.Info)
			}
			r.TargetGeo[target] = info
		}
	}
	add(r.Remote)
	for _, target := range r.ExtraRemotes {
		add(target)
	}
	return r
}

func (s *server) ruleByID(id int64) (rule, error) {
	r, err := scanRule(s.db.QueryRow(ruleSelect+` WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return r, missing("规则不存在")
	}
	return r, err
}
func (s *server) listRules(w http.ResponseWriter, r *http.Request) error {
	query := ruleSelect
	var args []any
	if v := r.URL.Query().Get("node_id"); v != "" {
		id, err := parseID(v)
		if err != nil {
			return err
		}
		query += ` WHERE node_id=?`
		args = append(args, id)
	}
	rows, err := s.db.Query(query+` ORDER BY id`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]rule, 0)
	for rows.Next() {
		r, err := scanRule(rows)
		if err != nil {
			return err
		}
		out = append(out, s.ruleWithGeo(r))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	output(w, 200, out)
	return nil
}

type ruleInput struct {
	NodeID          *int64    `json:"node_id"`
	Name            *string   `json:"name"`
	ListenPort      *int      `json:"listen_port"`
	ListenAddr      *string   `json:"listen_addr"`
	Remote          *string   `json:"remote"`
	ExtraRemotes    *[]string `json:"extra_remotes"`
	Balance         *string   `json:"balance"`
	Protocol        *string   `json:"protocol"`
	ListenTransport *string   `json:"listen_transport"`
	RemoteTransport *string   `json:"remote_transport"`
	Enabled         *bool     `json:"enabled"`
	HealthCheck     *bool     `json:"health_check"`
	Failover        *bool     `json:"failover"`
	ConnLog         *bool     `json:"conn_log"`
}

func assign[T any](dst, src *T) {
	if src != nil {
		*dst = *src
	}
}
func (in ruleInput) apply(r *rule) {
	assign(&r.NodeID, in.NodeID)
	assign(&r.Name, in.Name)
	assign(&r.ListenPort, in.ListenPort)
	assign(&r.ListenAddr, in.ListenAddr)
	assign(&r.Remote, in.Remote)
	assign(&r.ExtraRemotes, in.ExtraRemotes)
	assign(&r.Balance, in.Balance)
	assign(&r.Protocol, in.Protocol)
	assign(&r.ListenTransport, in.ListenTransport)
	assign(&r.RemoteTransport, in.RemoteTransport)
	assign(&r.Enabled, in.Enabled)
	assign(&r.ConnLog, in.ConnLog)
	assign(&r.HealthCheck, in.HealthCheck)
	assign(&r.Failover, in.Failover)
	if r.ExtraRemotes == nil {
		r.ExtraRemotes = []string{}
	}
}

// Caller holds the mutation mutex. SQLite also enforces uniqueness, including
// disabled rules, regardless of the listen address or protocol.
func (s *server) validateRule(r *rule) error {
	r.Name = strings.TrimSpace(r.Name)
	if r.Name == "" || len(r.Name) > 256 {
		return bad("规则名称不能为空")
	}
	if err := proto.ValidateRule(r.Rule); err != nil {
		return bad(err.Error())
	}
	var found int
	err := s.db.QueryRow(`SELECT 1 FROM nodes WHERE id=?`, r.NodeID).Scan(&found)
	if errors.Is(err, sql.ErrNoRows) {
		return missing("节点不存在")
	}
	if err != nil {
		return err
	}
	err = s.db.QueryRow(`SELECT 1 FROM rules WHERE node_id=? AND listen_port=? AND id<>?`, r.NodeID, r.ListenPort, r.ID).Scan(&found)
	if err == nil {
		return &apiError{409, "该节点已使用此监听端口"}
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	return nil
}

func (s *server) createRule(w http.ResponseWriter, req *http.Request) error {
	var in ruleInput
	if err := decode(w, req, &in); err != nil {
		return err
	}
	r := rule{Enabled: true, Status: "pending", TargetsHealth: []targetHealth{}}
	r.HealthCheck = true
	r.ConnLog = true
	r.ListenAddr = "0.0.0.0"
	r.Protocol = "tcp"
	in.apply(&r)
	if r.NodeID <= 0 {
		return bad("节点 ID 必须为正整数")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.validateRule(&r); err != nil {
		return err
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM rules WHERE node_id=?`, r.NodeID).Scan(&count); err != nil {
		return err
	}
	if count >= proto.MaxRules {
		return bad("单节点最多 1000 条规则")
	}
	now := time.Now().Unix()
	r.CreatedAt = now
	r.UpdatedAt = now
	extra, _ := json.Marshal(r.ExtraRemotes)
	res, err := s.db.Exec(`INSERT INTO rules (node_id,name,listen_port,listen_addr,remote,extra_remotes,balance,protocol,
	 listen_transport,remote_transport,enabled,conn_log,health_check,failover,status,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
		r.NodeID, r.Name, r.ListenPort, r.ListenAddr, r.Remote, string(extra), r.Balance, r.Protocol, r.ListenTransport, r.RemoteTransport, r.Enabled, r.ConnLog, r.HealthCheck, r.Failover, r.Status, now, now)
	if err != nil {
		return err
	}
	r.ID, err = res.LastInsertId()
	if err != nil {
		return err
	}
	createdTarget(req, r.ID)
	s.pushSync(r.NodeID)
	output(w, 201, s.ruleWithGeo(r))
	return nil
}
func (s *server) updateRule(w http.ResponseWriter, req *http.Request) error {
	id, err := idFor(req)
	if err != nil {
		return err
	}
	var in ruleInput
	if err := decode(w, req, &in); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.ruleByID(id)
	if err != nil {
		return err
	}
	if in.NodeID != nil && *in.NodeID != r.NodeID {
		return bad("不能更改规则所属节点")
	}
	in.apply(&r)
	if err = s.validateRule(&r); err != nil {
		return err
	}
	r.UpdatedAt = time.Now().Unix()
	r.Status = "pending"
	r.StatusMsg = ""
	extra, _ := json.Marshal(r.ExtraRemotes)
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	_, err = tx.Exec(`UPDATE rules SET name=?,listen_port=?,listen_addr=?,remote=?,extra_remotes=?,balance=?,protocol=?,
	 listen_transport=?,remote_transport=?,enabled=?,conn_log=?,health_check=?,failover=?,status=?,status_msg='',updated_at=? WHERE id=?`,
		r.Name, r.ListenPort, r.ListenAddr, r.Remote, string(extra), r.Balance, r.Protocol, r.ListenTransport, r.RemoteTransport, r.Enabled, r.ConnLog, r.HealthCheck, r.Failover, r.Status, r.UpdatedAt, r.ID)
	if err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM target_health WHERE rule_id=? AND (NOT ? OR NOT ? OR (target<>? AND target NOT IN (SELECT value FROM json_each(?))))`, r.ID, r.Enabled, r.HealthCheck, r.Remote, string(extra)); err != nil {
		return err
	}
	if !r.Failover {
		if _, err = tx.Exec(`UPDATE target_health SET excluded=0 WHERE rule_id=?`, r.ID); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	if r, err = s.ruleByID(id); err != nil {
		return err
	}

	s.pushSync(r.NodeID)
	output(w, 200, s.ruleWithGeo(r))
	return nil
}
func (s *server) deleteRule(w http.ResponseWriter, req *http.Request) error {
	id, err := idFor(req)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.ruleByID(id)
	if err != nil {
		return err
	}
	if _, err = s.db.Exec(`DELETE FROM rules WHERE id=?`, id); err != nil {
		return err
	}
	s.pushSync(r.NodeID)
	output(w, 200, map[string]bool{"ok": true})
	return nil
}
func (s *server) toggleRule(w http.ResponseWriter, req *http.Request) error {
	id, err := idFor(req)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.ruleByID(id)
	if err != nil {
		return err
	}
	r.Enabled = !r.Enabled
	r.Status = "pending"
	r.StatusMsg = ""
	r.UpdatedAt = time.Now().Unix()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err = tx.Exec(`UPDATE rules SET enabled=?,status=?,status_msg='',updated_at=? WHERE id=?`, r.Enabled, r.Status, r.UpdatedAt, id); err != nil {
		return err
	}
	if !r.Enabled {
		r.TargetsHealth = []targetHealth{}
		if _, err = tx.Exec(`DELETE FROM target_health WHERE rule_id=?`, id); err != nil {
			return err
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.pushSync(r.NodeID)
	output(w, 200, s.ruleWithGeo(r))
	return nil
}
func (s *server) resetTraffic(w http.ResponseWriter, req *http.Request) error {
	id, err := idFor(req)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	r, err := s.ruleByID(id)
	if err != nil {
		return err
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r.TrafficUp = 0
	r.TrafficDown = 0
	r.UpdatedAt = time.Now().Unix()
	if _, err = tx.Exec(`UPDATE rules SET traffic_up=0,traffic_down=0,updated_at=? WHERE id=?`, r.UpdatedAt, id); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM traffic_hourly WHERE rule_id=?`, id); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	s.pushSync(r.NodeID)
	output(w, 200, s.ruleWithGeo(r))
	return nil
}
