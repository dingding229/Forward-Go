package agent

import (
	"encoding/binary"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"forward-go/internal/logbuf"
	"forward-go/internal/proto"
)

func nla(kind uint16, data []byte) []byte {
	n := len(data) + 4
	b := make([]byte, (n+3)&^3)
	binary.NativeEndian.PutUint16(b, uint16(n))
	binary.NativeEndian.PutUint16(b[2:], kind)
	copy(b[4:], data)
	return b
}
func TestKernelTupleAndRate(t *testing.T) {
	v4 := append(nla(1, []byte{192, 0, 2, 22}), nla(2, []byte{127, 0, 0, 1})...)
	tcp := append(nla(1, []byte{6}), nla(2, []byte{0x12, 0x34})...)
	tcp = append(tcp, nla(3, []byte{0x75, 0x31})...)
	tuple := nla(0x8000|1, append(nla(1, v4), nla(2, tcp)...))
	packet := make([]byte, 20+len(tuple))
	binary.NativeEndian.PutUint32(packet, uint32(len(packet)))
	binary.NativeEndian.PutUint16(packet[4:], 0x100)
	binary.NativeEndian.PutUint16(packet[6:], 0x600)
	copy(packet[20:], tuple)
	var f flow
	valid := false
	netlinkFrames(packet, func(b []byte) { f, valid = decodeFlow(b) })
	if !valid || f.src.String() != "192.0.2.22" || f.srcPort != 0x1234 || f.dstPort != 30001 || f.proto != "tcp" {
		t.Fatal(f)
	}
	listeners := connectionListeners([]proto.Rule{{ID: 1, ConnLog: true, ListenAddr: "0.0.0.0", ListenPort: 30001, Protocol: "tcp"}})
	if listeners.rule(f) != 1 {
		t.Fatal("local port was not selected")
	}
	remote := f
	remote.dst = netip.MustParseAddr("203.0.113.91")
	if listeners.rule(remote) != 0 {
		t.Fatal("remote traffic was selected")
	}
	binary.NativeEndian.PutUint16(packet[6:], 0)
	netlinkFrames(packet, func([]byte) { t.Fatal("non-NEW frame consumed") })
	c := newConnCollector()
	start := time.Now()
	for i := 0; i < 1000; i++ {
		c.add(start, 1, f)
	}
	n := 0
	for i := 0; i < 15; i++ {
		c.add(start.Add(999*time.Millisecond), 1, f)
		n++
	}
	c.add(start.Add(time.Second), 1, f)
	q, d := c.take()
	if len(q) != 201 || d != int64(800+n) {
		t.Fatal(len(q), d)
	}
	a := &agent{dir: t.TempDir(), conns: c}
	c.untake(q, d)
	first, err := a.stage(proto.System{})
	if err != nil {
		t.Fatal(err)
	}
	retry, err := a.stage(proto.System{})
	if err != nil || retry != first || len(retry.Report.Conns) != 201 || retry.Report.ConnsDropped != d {
		t.Fatal("connection batch not retained for retransmission")
	}
	if !c.pending() && len(c.queue) != 0 {
		t.Fatal("inconsistent queue")
	}
}
func TestBoundedNodeLogResponse(t *testing.T) {
	a := &agent{agentLog: logbuf.New[logbuf.Entry](500)}
	for i := 0; i < 500; i++ {
		a.agentLog.Add(logbuf.Entry{Msg: strings.Repeat("<", 2000), Level: "info"})
	}
	req := proto.LogsRequest{ReqID: strings.Repeat("ab", 16), Lines: 200}
	out, ok := a.logs(req)
	if !ok || len(out.Lines) == 0 || len(out.Lines) >= 200 || len(proto.New("logs_response", out).Data) > proto.MaxNodeLogBytes {
		t.Fatal("node response exceeds size budget or not trimmed")
	}
	a.scope.dir = t.TempDir()
	if err := os.Mkdir(filepath.Join(a.scope.dir, "logs"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(a.scope.log(4), []byte("split line\nlast"), 0600); err != nil {
		t.Fatal(err)
	}
	req.RuleID = 4
	out, ok = a.logs(req)
	if !ok || len(out.Lines) != 2 || out.Lines[0].Text != "split line" || out.Lines[1].RuleID != 4 || out.Lines[1].Source != "core" {
		t.Fatal(out)
	}
}
