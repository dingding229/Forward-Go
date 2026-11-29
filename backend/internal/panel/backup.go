package panel

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"strings"
	"time"

	"forward-go/internal/proto"
)

const backupLimit = 50 << 20

type hourly struct {
	RuleID int64 `json:"rule_id"`
	Hour   int64 `json:"hour_ts"`
	Up     int64 `json:"up"`
	Down   int64 `json:"down"`
}
type backup struct {
	Format   string         `json:"format"`
	Version  int            `json:"version"`
	Created  int64          `json:"created_at"`
	Panel    string         `json:"panel_version"`
	Nodes    []node         `json:"nodes"`
	Rules    []rule         `json:"rules"`
	Hourly   *[]hourly      `json:"traffic_hourly,omitempty"`
	Settings map[string]any `json:"settings"`
}

func (s *server) backupPassword(r *http.Request, pw string) error {
	return s.withAdminPassword(r, pw, &apiError{401, "管理员密码错误"}, func(credentials) error { return nil })
}
func eachRow(tx *sql.Tx, q string, f func(*sql.Rows) error) error {
	rows, err := tx.Query(q)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err = f(rows); err != nil {
			return err
		}
	}
	return rows.Err()
}

// writeSnapshot is shared by both exports. Encode one row at a time so the
// scheduled job does not retain all hourly traffic records in memory.
func (s *server) writeSnapshot(ctx context.Context, dst io.Writer, traffic bool) error {
	w := &backupWriter{ctx: ctx, out: dst, left: backupLimit}
	tx, err := s.db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return err
	}
	defer tx.Rollback()
	version, err := json.Marshal(s.version)
	if err != nil {
		return err
	}
	if _, err = fmt.Fprintf(w, `{"format":"forward-go-backup","version":1,"created_at":%d,"panel_version":%s,"settings":{}`, time.Now().Unix(), version); err != nil {
		return err
	}
	if err = backupArray(tx, w, "nodes", nodeSelect+` GROUP BY n.id ORDER BY n.id`, func(rows *sql.Rows) (node, error) {
		n, err := scanNode(rows)
		n.Upgrade = upgradeInfo{State: "idle"}
		if !traffic {
			n.TrafficUp, n.TrafficDown = 0, 0
		}
		return n, err
	}); err != nil {
		return err
	}
	if err = backupArray(tx, w, "rules", ruleSelect+` ORDER BY id`, func(rows *sql.Rows) (rule, error) {
		r, err := scanRule(rows)
		r.TargetsHealth = nil // runtime measurements are not portable
		if !traffic {
			r.TrafficUp, r.TrafficDown = 0, 0
		}
		return r, err
	}); err != nil {
		return err
	}
	if traffic {
		if err = backupArray(tx, w, "traffic_hourly", `SELECT rule_id,hour_ts,up,down FROM traffic_hourly ORDER BY rule_id,hour_ts`, func(rows *sql.Rows) (hourly, error) {
			var h hourly
			err := rows.Scan(&h.RuleID, &h.Hour, &h.Up, &h.Down)
			return h, err
		}); err != nil {
			return err
		}
	}
	if _, err = io.WriteString(w, "}\n"); err != nil {
		return err
	}
	return tx.Commit()
}

func backupArray[T any](tx *sql.Tx, w io.Writer, name, query string, scan func(*sql.Rows) (T, error)) error {
	if _, err := fmt.Fprintf(w, `,"%s":[`, name); err != nil {
		return err
	}
	encoder := json.NewEncoder(w)
	first := true
	if err := eachRow(tx, query, func(rows *sql.Rows) error {
		v, err := scan(rows)
		if err != nil {
			return err
		}
		if !first {
			if _, err = io.WriteString(w, ","); err != nil {
				return err
			}
		}
		first = false
		return encoder.Encode(v)
	}); err != nil {
		return err
	}
	_, err := io.WriteString(w, "]")
	return err
}

var backupTooLarge = &apiError{413, "备份不能超过 50 MiB，请关闭包含流量数据后重试"}

type backupWriter struct {
	ctx  context.Context
	out  io.Writer
	left int
}

func (w *backupWriter) Write(b []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(b) > w.left {
		return 0, backupTooLarge
	}
	n, err := w.out.Write(b)
	w.left -= n
	return n, err
}

func (s *server) exportBackup(w http.ResponseWriter, r *http.Request) error {
	var p struct {
		Password string
		Traffic  bool `json:"include_traffic"`
	}
	if err := decode(w, r, &p); err != nil {
		return err
	}
	if err := s.backupPassword(r, p.Password); err != nil {
		return err
	}
	var raw bytes.Buffer
	if err := s.writeSnapshot(r.Context(), &raw, p.Traffic); err != nil {
		return err
	}
	backupResponse(w, "forward-go-backup-"+time.Now().In(s.zone).Format(backupClock)+".json", int64(raw.Len()))
	if _, err := raw.WriteTo(w); err != nil {
		return backupStreamFailed
	}
	return nil
}
func (s *server) importBackup(w http.ResponseWriter, r *http.Request) error {
	r.Body = http.MaxBytesReader(w, r.Body, backupLimit+(64<<10))
	mr, err := r.MultipartReader()
	if err != nil {
		return bad("需要 multipart 的 file 和 password 字段")
	}
	var pass string
	var data []byte
	seen := map[string]bool{}
	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			return decodeError(err, "备份表单无效")
		}
		name := part.FormName()
		if seen[name] {
			return bad("备份表单字段重复")
		}
		seen[name] = true
		switch name {
		case "password":
			v, err := io.ReadAll(io.LimitReader(part, 73))
			if err != nil {
				return decodeError(err, "无法读取密码")
			}
			if len(v) > 72 {
				return bad("密码过长")
			}
			pass = string(v)
		case "file":
			data, err = io.ReadAll(io.LimitReader(part, backupLimit+1))
			if err != nil {
				return decodeError(err, "无法读取备份")
			}
			if len(data) > backupLimit {
				return &apiError{413, "备份不能超过 50 MiB"}
			}
		default:
			return bad("备份表单字段未知")
		}
		part.Close()
	}
	if !seen["password"] || !seen["file"] {
		return bad("缺少 file 或 password")
	}
	if err = s.backupPassword(r, pass); err != nil {
		return err
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	var b backup
	if d.Decode(&b) != nil || d.Decode(new(any)) != io.EOF {
		return bad("备份 JSON 无效")
	}
	// Older rules without an explicit protocol used the previous form's
	// dual-protocol default; do not apply the new-rule default on restore.
	for i := range b.Rules {
		if b.Rules[i].Protocol == "" {
			b.Rules[i].Protocol = "tcp+udp"
		}
	}
	// Preserve explicitly stored booleans; older backups may omit these fields.
	var fields struct {
		Rules []struct {
			HealthCheck *bool `json:"health_check"`
			ConnLog     *bool `json:"conn_log"`
		} `json:"rules"`
	}
	if err = json.Unmarshal(data, &fields); err != nil {
		return bad("备份规则设置字段无效")
	}
	for i, v := range fields.Rules {
		if v.HealthCheck == nil {
			b.Rules[i].HealthCheck = true
		}
		if v.ConnLog == nil {
			b.Rules[i].ConnLog = true
		}
	}
	if err = validateBackup(b); err != nil {
		return err
	}
	if err = s.restore(b); err != nil {
		return err
	}
	output(w, 200, map[string]int{"nodes": len(b.Nodes), "rules": len(b.Rules)})
	return nil
}
func validateBackup(b backup) error {
	if b.Format != "forward-go-backup" || b.Version != 1 || b.Nodes == nil || b.Rules == nil || len(b.Settings) != 0 || b.Created < 0 || len(b.Panel) > 64 {
		return bad("备份格式、版本或设置不受支持")
	}
	nodes := map[int64]bool{}
	rules := map[int64]bool{}
	tokens := map[string]bool{}
	ports := map[[2]int64]bool{}
	counts := map[int64]int{}
	var up, down int64
	for _, n := range b.Nodes {
		tok, e := hex.DecodeString(n.Token)
		if (n.CoreMode != "" && !proto.ValidCoreMode(n.CoreMode)) || n.ID < 1 || n.ID == math.MaxInt64 || nodes[n.ID] || tokens[n.Token] || e != nil || len(tok) != 16 || strings.TrimSpace(n.Name) != n.Name || n.Name == "" || len(n.Name) > 256 || len(n.Remark) > 4096 || n.CreatedAt < 0 {
			return bad("备份节点无效或重复")
		}
		nodes[n.ID] = true
		tokens[n.Token] = true
	}
	for _, r := range b.Rules {
		key := [2]int64{r.NodeID, int64(r.ListenPort)}
		counts[r.NodeID]++
		if r.ID < 1 || r.ID == math.MaxInt64 || rules[r.ID] || !nodes[r.NodeID] || ports[key] || counts[r.NodeID] > proto.MaxRules || strings.TrimSpace(r.Name) != r.Name || r.Name == "" || len(r.Name) > 256 || r.CreatedAt < 0 || r.UpdatedAt < 0 || r.TrafficUp < 0 || r.TrafficDown < 0 || r.TrafficUp > math.MaxInt64-up || r.TrafficDown > math.MaxInt64-down {
			return bad("备份规则无效、重复或流量超限")
		}
		if err := proto.ValidateRule(r.Rule); err != nil {
			return bad(err.Error())
		}
		up += r.TrafficUp
		down += r.TrafficDown
		rules[r.ID] = true
		ports[key] = true
	}
	if b.Hourly != nil {
		seen := map[[2]int64]bool{}
		var up, down int64
		for _, h := range *b.Hourly {
			k := [2]int64{h.RuleID, h.Hour}
			if !rules[h.RuleID] || seen[k] || h.Hour < 0 || h.Up < 0 || h.Down < 0 || h.Up > math.MaxInt64-up || h.Down > math.MaxInt64-down {
				return bad("备份小时流量无效或重复")
			}
			seen[k] = true
			up += h.Up
			down += h.Down
		}
	}
	return nil
}
func (s *server) restore(b backup) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Retain watermarks for the same node credentials so a retransmission
	// of a report already received before the import is not counted again.
	tokens := make(map[int64]string, len(b.Nodes))
	for _, n := range b.Nodes {
		tokens[n.ID] = n.Token
	}
	type watermark struct {
		id     int64
		stream string
		seq    int64
	}
	var saved []watermark
	if err = eachRow(tx, `SELECT c.node_id,c.stream,c.seq,n.token FROM report_cursors c JOIN nodes n ON n.id=c.node_id`, func(rows *sql.Rows) error {
		var item watermark
		var old string
		if err := rows.Scan(&item.id, &item.stream, &item.seq, &old); err != nil {
			return err
		}
		if token, ok := tokens[item.id]; ok && secretEqual(token, old) {
			saved = append(saved, item)
		}
		return nil
	}); err != nil {
		return err
	}
	if _, err = tx.Exec(`DELETE FROM nodes`); err != nil {
		return err
	}
	for _, n := range b.Nodes {
		mode := n.CoreMode
		if mode == "" {
			mode = proto.ModePerRule
		}
		if _, err = tx.Exec(`INSERT INTO nodes(id,name,remark,token,created_at,core_mode) VALUES(?,?,?,?,?,?)`, n.ID, n.Name, n.Remark, n.Token, n.CreatedAt, mode); err != nil {
			return err
		}
	}
	for _, c := range saved {
		if _, err = tx.Exec(`INSERT INTO report_cursors(node_id,stream,seq) VALUES(?,?,?)`, c.id, c.stream, c.seq); err != nil {
			return err
		}
	}
	for _, r := range b.Rules {
		extra, _ := json.Marshal(r.ExtraRemotes)
		up, down := r.TrafficUp, r.TrafficDown
		if b.Hourly == nil {
			up, down = 0, 0
		}
		if _, err = tx.Exec(`INSERT INTO rules(id,node_id,name,listen_port,listen_addr,remote,extra_remotes,balance,protocol,listen_transport,remote_transport,enabled,conn_log,health_check,failover,status,traffic_up,traffic_down,created_at,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,'pending',?,?,?,?)`, r.ID, r.NodeID, r.Name, r.ListenPort, r.ListenAddr, r.Remote, string(extra), r.Balance, r.Protocol, r.ListenTransport, r.RemoteTransport, r.Enabled, r.ConnLog, r.HealthCheck, r.Failover, up, down, r.CreatedAt, r.UpdatedAt); err != nil {
			return err
		}
	}
	if b.Hourly != nil {
		for _, h := range *b.Hourly {
			if _, err = tx.Exec(`INSERT INTO traffic_hourly VALUES(?,?,?,?)`, h.RuleID, h.Hour, h.Up, h.Down); err != nil {
				return err
			}
		}
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	for id, p := range s.peers {
		if token, ok := tokens[id]; !ok || !secretEqual(token, p.token) {
			_ = p.finish()
		} else {
			p.disconnect()
		}
		delete(s.peers, id)
	}
	return nil
}
