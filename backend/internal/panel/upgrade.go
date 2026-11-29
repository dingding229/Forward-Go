package panel

import (
	"context"

	"database/sql"
	"errors"
	"net/http"
	"os"
	"time"

	"forward-go/internal/proto"
	"forward-go/internal/seal"
)

type upgradeInfo struct {
	State     string `json:"state"`
	Msg       string `json:"msg"`
	Target    string `json:"target"`
	UpdatedAt int64  `json:"updated_at"`
}

func activeUpgrade(state string) bool {
	return state == "pending" || state == "downloading" || state == "installing"
}

// Only the signed distribution version determines upgrade eligibility.
func (s *server) canUpgrade(n node) bool {
	return n.Online && seal.Newer(s.agentVersion, n.AgentVersion)
}
func (s *server) job(arch string) (proto.Upgrade, error) {
	if arch != "amd64" && arch != "arm64" {
		return proto.Upgrade{}, bad("节点架构不受支持")
	}
	manifest, err := os.ReadFile("/opt/agent/checksums.txt")
	if err != nil {
		return proto.Upgrade{}, err
	}
	u := proto.Upgrade{Version: s.agentVersion, AgentSHA: manifestChecksum(string(manifest), arch+"/fwd-agent"), CoreSHA: manifestChecksum(string(manifest), arch+"/fwd-core"), URLs: map[string]proto.DownloadURLs{}}
	// Agents resolve these paths using their own installed panel address,
	// not the public URL used for newly generated installation commands.
	for _, a := range agentArchitectures {
		u.URLs[a] = proto.DownloadURLs{Agent: "/agent/download/fwd-agent?arch=" + a, Core: "/agent/download/fwd-core?arch=" + a}
	}
	if u.AgentSHA == "" || u.CoreSHA == "" {
		return u, errors.New("更新校验清单不完整")
	}
	return u, nil
}
func (s *server) queueUpgrade(id int64) error {
	n, err := scanNode(s.db.QueryRow(nodeSelect+` WHERE n.id=? GROUP BY n.id`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return missing("节点不存在")
	}
	if err != nil {
		return err
	}
	p := s.peers[id]
	n.Online = p != nil
	if !s.canUpgrade(n) || activeUpgrade(n.Upgrade.State) && time.Now().Unix()-n.Upgrade.UpdatedAt < 300 {
		return &apiError{409, "节点离线、已是目标版本或正在更新"}
	}
	if !p.supportsUpgrade {
		return &apiError{409, "该被控未启用一键更新，请先重新执行安装命令"}
	}
	u, err := s.job(p.arch)
	if err != nil {
		return err
	}
	if len(p.acks) == cap(p.acks) {
		return &apiError{409, "节点繁忙，请重试"}
	}
	_, err = s.db.Exec(`INSERT INTO upgrades VALUES(?, 'pending','',?,?) ON CONFLICT(node_id) DO UPDATE SET state='pending',msg='',target=excluded.target,updated_at=excluded.updated_at`, id, u.Version, time.Now().Unix())
	if err != nil {
		return err
	}
	p.acks <- proto.New("upgrade", u)
	return nil
}
func (s *server) upgradeNode(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	err = s.queueUpgrade(id)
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
func (s *server) upgradeNodes(w http.ResponseWriter, r *http.Request) error {
	var body struct {
		IDs []int64 `json:"ids"`
	}
	if err := decode(w, r, &body); err != nil {
		return err
	}
	if body.IDs == nil {
		return bad("ids 必须是数组")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range body.IDs {
		if id <= 0 {
			return bad("ID 必须为正整数")
		}
	}
	if len(body.IDs) == 0 {
		for id := range s.peers {
			body.IDs = append(body.IDs, id)
		}
	}
	seen := map[int64]bool{}
	n := 0
	for _, id := range body.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if err := s.queueUpgrade(id); err == nil {
			n++
		} else {
			var e *apiError
			if !errors.As(err, &e) {
				return err
			}
		}
	}
	output(w, 200, map[string]int{"queued": n})
	return nil
}
func (s *server) applyUpgradeStatus(id int64, v proto.UpgradeStatus) error {
	if len(v.Msg) > 512 {
		return bad("升级状态过长")
	}
	now := time.Now().Unix()
	switch v.State {
	case "downloading", "installing", "failed":
		res, err := s.db.Exec(`UPDATE upgrades SET state=?,msg=?,updated_at=? WHERE node_id=? AND (state IN ('pending','downloading','installing') OR (?='failed' AND state='done' AND target<>(SELECT agent_version FROM nodes WHERE id=?)))`, v.State, v.Msg, now, id, v.State, id)
		if err == nil && v.State == "failed" {
			if n, _ := res.RowsAffected(); n > 0 {
				s.auditUpgrade(id, false)
			}
		}
		return err
	case "done": // The new agent acknowledges rolling core restarts after handoff.
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		res, err := tx.Exec(`UPDATE upgrades SET state='done',msg='',updated_at=? WHERE node_id=? AND state='installing' AND target=(SELECT agent_version FROM nodes WHERE id=?)`, now, id, id)
		if err != nil {
			return err
		}
		n, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if n == 1 {
			if _, err = tx.Exec(`UPDATE nodes SET core_version=? WHERE id=?`, coreReleaseVersion, id); err != nil {
				return err
			}
		}
		err = tx.Commit()
		if err == nil && n > 0 {
			s.auditUpgrade(id, true)
		}
		return err
	default:
		return bad("无效升级状态")
	}
}

func (s *server) expireUpgrades(ctx context.Context, now time.Time) {
	rows, err := s.db.QueryContext(ctx, `UPDATE upgrades SET state='failed',msg='未收到更新结果，请检查节点后重试',updated_at=? WHERE state IN ('pending','downloading','installing') AND updated_at<? RETURNING node_id`, now.Unix(), now.Add(-5*time.Minute).Unix())
	if err != nil {
		return
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return
	}
	for _, id := range ids {
		s.auditUpgrade(id, false)
	}
}
