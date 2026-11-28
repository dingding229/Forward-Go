package agent

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"slices"
	"sort"
	"strings"

	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
)

const coreLogLimit = 1 << 20
const coreLogKeep = 256 << 10

// Don't rename the inode: the child keeps an O_APPEND descriptor for its
// lifetime. Writes racing with compaction can lose log lines, never traffic.
func rotateCoreLog(path string) (bool, error) {
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() <= coreLogLimit {
		return false, err
	}
	tail := make([]byte, coreLogKeep)
	if _, err = f.ReadAt(tail, info.Size()-coreLogKeep); err != nil {
		return false, err
	}
	if i := bytes.IndexByte(tail, '\n'); i >= 0 {
		tail = tail[i+1:]
	}
	if _, err = f.WriteAt(tail, 0); err != nil {
		return false, err
	}
	return true, f.Truncate(int64(len(tail)))
}

func readCoreTail(path string, limit, since int64) ([]byte, int64) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0
	}
	size := info.Size()
	if since > size {
		since = 0
	}
	start := max(since, size-limit)
	b, _ := io.ReadAll(io.NewSectionReader(f, start, size-start))
	if start > since {
		if i := bytes.IndexByte(b, '\n'); i >= 0 {
			b = b[i+1:]
		}
	}
	return b, info.ModTime().Unix()
}

func coreDiagnostic(path string, offset int64) string {
	b, _ := readCoreTail(path, 4096, offset)
	t := tail{b: b}
	return t.diagnostic()
}

func (a *agent) coreTail(id int64, lines int) []proto.NodeLine {
	b, ts := readCoreTail(a.scope.log(id), coreLogKeep, 0)
	items := bytes.Split(b, []byte{'\n'})
	out := make([]proto.NodeLine, 0, lines)
	for i := len(items) - 1; i >= 0 && len(out) < lines; i-- {
		if text := strings.TrimSpace(string(items[i])); text != "" {
			out = append(out, proto.NodeLine{TS: ts, Source: "core", RuleID: id, Text: logbuf.Clean(coreBuildName.ReplaceAllString(text, "fwd-core"), 1024)})
		}
	}
	slices.Reverse(out)
	return out
}
func (a *agent) mergedTail(lines int) []proto.NodeLine {
	out := a.coreTail(mergedWorkerID, lines)
	for i := range out {
		out[i].Source = "core(merged)"
		out[i].RuleID = 0
	}
	return out
}

func (a *agent) logs(req proto.LogsRequest) (proto.LogsResponse, bool) {
	out := proto.LogsResponse{ReqID: req.ReqID, Lines: []proto.NodeLine{}}
	if b, err := hex.DecodeString(req.ReqID); err != nil || len(b) != 16 || req.RuleID < 0 || req.Lines < 1 || req.Lines > 200 {
		return out, false
	}
	var lines []proto.NodeLine
	if (req.Merged || req.RuleID > 0) && a.state.CoreMode == proto.ModeMerged {
		lines = a.mergedTail(req.Lines)
	} else if req.RuleID == 0 && a.agentLog != nil {
		for _, v := range a.agentLog.Last(req.Lines) {
			attrs := ""
			if len(v.Attrs) > 0 {
				b, _ := json.Marshal(v.Attrs)
				attrs = " " + string(b)
			}
			lines = append(lines, proto.NodeLine{TS: v.TS, Source: "agent", Text: logbuf.Clean(fmt.Sprintf("[%s] %s%s", v.Level, v.Msg, attrs), 2048)})
		}
	} else if req.RuleID > 0 && !req.Merged {
		lines = a.coreTail(req.RuleID, req.Lines)
	}
	if req.RuleID == 0 && !req.Merged && a.state.CoreMode == proto.ModeMerged {
		lines = append(lines, a.mergedTail(req.Lines)...)
		sort.SliceStable(lines, func(i, j int) bool { return lines[i].TS < lines[j].TS })
		if len(lines) > req.Lines {
			lines = lines[len(lines)-req.Lines:]
		}
	}

	// Choose the newest lines that fit after JSON escaping, including an
	// allowance for both the data object and the outer WebSocket envelope.
	size := 256
	for i := len(lines) - 1; i >= 0; i-- {
		b, _ := json.Marshal(lines[i])
		size += len(b) + 1
		if size > proto.MaxNodeLogBytes {
			lines = lines[i+1:]
			break
		}
	}
	if len(lines) > 0 {
		out.Lines = lines
	}
	return out, true
}
