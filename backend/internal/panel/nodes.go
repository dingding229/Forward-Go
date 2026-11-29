package panel

import (
	"database/sql"
	"errors"
	"forward-go/internal/proto"
	"log/slog"
	"net/http"
	"strings"
	"time"
)

func (s *server) nodeByID(id int64, token bool) (node, error) {
	n, err := scanNode(s.db.QueryRow(nodeSelect+` WHERE n.id=? GROUP BY n.id`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return n, missing("节点不存在")
	}
	if err != nil {
		return n, err
	}
	s.mu.Lock()
	n.Online = s.peers[id] != nil
	n.UpgradeAvailable = s.canUpgrade(n)
	s.mu.Unlock()
	if !token {
		n.Token = ""
	}
	n.IPGeo = s.geo.Lookup(n.IP)
	return n, nil
}

func (s *server) listNodes(w http.ResponseWriter, r *http.Request) error {
	rows, err := s.db.Query(nodeSelect + ` GROUP BY n.id ORDER BY n.id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := make([]node, 0)
	for rows.Next() {
		n, err := scanNode(rows)
		if err != nil {
			return err
		}
		n.Token = ""
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	s.mu.Lock()
	for i := range out {
		out[i].Online = s.peers[out[i].ID] != nil
		out[i].UpgradeAvailable = s.canUpgrade(out[i])
	}
	s.mu.Unlock()
	for i := range out {
		out[i].IPGeo = s.geo.Lookup(out[i].IP)
	}
	output(w, 200, out)
	return nil
}
func (s *server) getNode(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, true)
	if err != nil {
		return err
	}
	output(w, 200, n)
	return nil
}

type nodeInput struct {
	Name     *string `json:"name"`
	Remark   *string `json:"remark"`
	CoreMode *string `json:"core_mode"`
}

func readNode(w http.ResponseWriter, r *http.Request) (nodeInput, error) {
	var in nodeInput
	if err := decode(w, r, &in); err != nil {
		return in, err
	}
	if in.CoreMode != nil && !proto.ValidCoreMode(*in.CoreMode) {
		return in, bad("core_mode 必须为 per_rule 或 merged")
	}
	if in.Name != nil {
		*in.Name = strings.TrimSpace(*in.Name)
	}
	if (in.Name != nil && (*in.Name == "" || len(*in.Name) > 256)) || (in.Remark != nil && len(*in.Remark) > 4096) {
		return in, bad("节点名称或备注无效")
	}
	return in, nil
}
func (s *server) createNode(w http.ResponseWriter, r *http.Request) error {
	in, err := readNode(w, r)
	if err != nil {
		return err
	}
	if in.Name == nil {
		return bad("节点名称不能为空")
	}
	remark := ""
	assign(&remark, in.Remark)
	token, err := randomHex(16)
	if err != nil {
		return err
	}
	mode := proto.ModePerRule
	if in.CoreMode != nil {
		mode = *in.CoreMode
	}
	res, err := s.db.Exec(`INSERT INTO nodes(name,remark,token,created_at,core_mode) VALUES(?,?,?,?,?)`, *in.Name, remark, token, time.Now().Unix(), mode)
	if err != nil {
		return err
	}
	id, err := res.LastInsertId()
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, true)
	if err != nil {
		return err
	}
	createdTarget(r, id)
	output(w, 201, n)
	return nil
}
func (s *server) updateNode(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	in, err := readNode(w, r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if p := s.peers[id]; in.CoreMode != nil && *in.CoreMode == proto.ModeMerged && p != nil && !p.supportsMerged {
		s.mu.Unlock()
		return &apiError{409, "请先升级被控再启用合并模式"}
	}
	err = changed(s.db.Exec(`UPDATE nodes SET name=COALESCE(?,name),remark=COALESCE(?,remark),core_mode=COALESCE(?,core_mode) WHERE id=?`, in.Name, in.Remark, in.CoreMode, id))
	if err == nil && in.CoreMode != nil {
		s.pushSync(id)
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, false)
	if err != nil {
		return err
	}
	output(w, 200, n)
	return nil
}
func changed(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return missing("资源不存在")
	}
	return nil
}
func (s *server) deleteNode(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// Notify connected agents before cascading the delete. A broken socket
	// cannot be notified; the node token is still revoked.
	var exists int
	if err = s.db.QueryRow(`SELECT 1 FROM nodes WHERE id=?`, id).Scan(&exists); errors.Is(err, sql.ErrNoRows) {
		return missing("节点不存在")
	} else if err != nil {
		return err
	}
	if p := s.peers[id]; p != nil {
		if err := p.finish(); err != nil {
			slog.Warn("无法通知节点清空转发", "node_id", id, "error", err)
		}
		delete(s.peers, id)
	}
	if err = changed(s.db.Exec(`DELETE FROM nodes WHERE id=?`, id)); err != nil {
		return err
	}
	output(w, 200, map[string]bool{"ok": true})
	return nil
}
func (s *server) resetToken(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	token, err := randomHex(16)
	if err != nil {
		return err
	}
	s.mu.Lock()
	tx, err := s.db.Begin()
	if err == nil {
		err = changed(tx.Exec(`UPDATE nodes SET token=? WHERE id=?`, token, id))
		if err == nil {
			_, err = tx.Exec(`UPDATE rules SET status='pending',status_msg='' WHERE node_id=?`, id)
		}
		if err == nil {
			err = tx.Commit()
		} else {
			_ = tx.Rollback()
		}
	}
	if err == nil {
		if p := s.peers[id]; p != nil {
			delete(s.peers, id)
			p.disconnect()
		}
	}
	s.mu.Unlock()
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, true)
	if err != nil {
		return err
	}
	output(w, 200, n)
	return nil
}
func shellValue(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }

func (s *server) install(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, true)
	if err != nil {
		return err
	}
	panel := s.settings().PanelURL
	command := "curl -fsSL " + shellValue(panel+"/agent/install.sh") + " | bash -s -- "
	output(w, 200, struct {
		Install   string   `json:"install"`
		Uninstall string   `json:"uninstall"`
		Arch      []string `json:"arch"`
	}{command + "--panel " + shellValue(panel) + " --token " + shellValue(n.Token), command + "--uninstall", agentArchitectures})
	return nil
}
