package panel

import (
	"encoding/json"
	"net/http"
	"time"

	"forward-go/internal/proto"
)

const nodeLogTimeout = 10 * time.Second

func (s *server) nodeLogs(w http.ResponseWriter, r *http.Request) error {
	id, err := idFor(r)
	if err != nil {
		return err
	}
	q := r.URL.Query()
	ruleID, err := queryInt(q, "rule_id", 0, 0, 1<<62)
	if err != nil {
		return err
	}
	lines, err := queryInt(q, "lines", 200, 1, 200)
	if err != nil {
		return err
	}
	n, err := s.nodeByID(id, false)
	if err != nil {
		return err
	}
	source := q.Get("source")
	if source != "" && source != "core(merged)" {
		return bad("source 参数无效")
	}
	merged := source == "core(merged)"
	if merged && (ruleID != 0 || n.CoreMode != proto.ModeMerged) {
		return bad("合并日志仅适用于合并模式，不能同时指定 rule_id")
	}
	s.mu.Lock()
	p := s.peers[id]
	s.mu.Unlock()
	if p == nil {
		return &apiError{409, "节点离线"}
	}
	if !p.supportsLogs {
		return &apiError{409, "节点版本不支持运行日志，请更新被控"}
	}
	if ruleID != 0 {
		rr, err := s.ruleByID(ruleID)
		if err != nil {
			return err
		}
		if rr.NodeID != id {
			return missing("节点下不存在此规则")
		}
	}
	nonce, err := randomHex(16)
	if err != nil {
		return err
	}
	ch := make(chan proto.LogsResponse, 1)
	p.logMu.Lock()
	if len(p.logRequests) >= 4 {
		p.logMu.Unlock()
		return &apiError{429, "节点日志请求过多"}
	}
	if p.logRequests == nil {
		p.logRequests = map[string]chan proto.LogsResponse{}
	}
	p.logRequests[nonce] = ch
	p.logMu.Unlock()
	defer func() { p.logMu.Lock(); delete(p.logRequests, nonce); p.logMu.Unlock() }()
	select {
	case <-p.stop:
		return &apiError{409, "节点离线"}
	case p.acks <- proto.New("logs_request", proto.LogsRequest{ReqID: nonce, RuleID: ruleID, Merged: merged, Lines: int(lines)}):
	default:
		return &apiError{429, "节点繁忙"}
	}
	timer := time.NewTimer(nodeLogTimeout)
	defer timer.Stop()
	select {
	case <-p.stop:
		return &apiError{409, "节点离线"}
	case <-r.Context().Done():
		return r.Context().Err()
	case <-timer.C:
		return &apiError{504, "等待节点日志超时"}
	case reply := <-ch:
		source := "agent"
		if ruleID != 0 {
			source = "core"
		}
		out := []proto.NodeLine{}
		for _, line := range reply.Lines {
			if (line.Source == source && line.RuleID == ruleID && !merged) || (n.CoreMode == proto.ModeMerged && p.supportsMerged && line.Source == "core(merged)" && line.RuleID == 0) {
				out = append(out, line)
			}
		}
		if len(out) > int(lines) {
			out = out[len(out)-int(lines):]
		}
		output(w, 200, map[string]any{"lines": out})
		return nil
	}
}
func (p *peer) receiveLogs(raw json.RawMessage) error {
	if len(raw) > proto.MaxNodeLogBytes {
		return bad("节点日志响应超过 512 KiB")
	}
	var data proto.LogsResponse
	if json.Unmarshal(raw, &data) != nil || len(data.ReqID) != 32 || len(data.Lines) > 200 {
		return bad("无效节点日志响应")
	}
	p.logMu.Lock()
	ch := p.logRequests[data.ReqID]
	p.logMu.Unlock()
	if ch != nil {
		select {
		case ch <- data:
		default:
		}
	}
	return nil
}
