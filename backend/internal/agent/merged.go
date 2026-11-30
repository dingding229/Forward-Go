package agent

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"forward-go/internal/proto"
)

// Reserved sentinel compatible with the original numeric path and ownership
// checks. A downgrade can stop it as an orphan instead of binding over it.
const mergedWorkerID int64 = math.MaxInt64

type coreSpec struct {
	id        int64
	config    []byte
	members   []int64
	listeners int
}

func mergedSpec(rules []proto.Rule) (coreSpec, bool) {
	p := coreSpec{id: mergedWorkerID}
	if len(rules) == 0 {
		return p, false
	}
	var b strings.Builder
	for _, r := range rules {
		p.members = append(p.members, r.ID)
		p.listeners += listenerCount(r)
		writeEndpoint(&b, r)
		if r.Protocol != "tcp" {
			fmt.Fprintf(&b, "[tunnels.proto]\ndisable_tcp = %t\nenable_udp = true\n", r.Protocol == "udp")
		}
		b.WriteByte('\n')
	}
	p.config = []byte(b.String())
	return p, true
}

func preflight(r proto.Rule) error {
	ip := net.ParseIP(r.ListenAddr)
	addr := net.JoinHostPort(r.ListenAddr, strconv.Itoa(r.ListenPort))
	suffix := "4"
	if ip.To4() == nil {
		suffix = "6"
		if ip.IsUnspecified() {
			suffix = ""
		}
	}
	if r.Protocol != "udp" {
		listener, err := net.Listen("tcp"+suffix, addr)
		if err != nil {
			return err
		}
		_ = listener.Close()
	}
	if r.Protocol != "tcp" {
		conn, err := net.ListenPacket("udp"+suffix, addr)
		if err != nil {
			return err
		}
		_ = conn.Close()
	}
	return nil
}

func preflightMessage(err error) string {
	if p := diagnosticPrefix(strings.ToLower(err.Error())); p != "" {
		return p + err.Error()
	}
	return "监听预检失败：" + err.Error()
}

func (a *agent) effectiveRules() []proto.Rule {
	out := make([]proto.Rule, 0, len(a.state.Rules))
	for _, r := range a.state.Rules {
		out = append(out, effectiveRule(r, a.state.Health[r.ID]))
	}
	slices.SortFunc(out, func(a, b proto.Rule) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

func (a *agent) expectedSpecs() map[int64]coreSpec {
	want := make(map[int64]coreSpec)
	rules := a.effectiveRules()
	if a.state.CoreMode == proto.ModeMerged {
		rules = slices.DeleteFunc(rules, func(r proto.Rule) bool { return a.state.Blocked[r.ID] != "" })
		if spec, ok := mergedSpec(rules); ok {
			want[spec.id] = spec
		}
	} else {
		for _, r := range rules {
			want[r.ID] = coreSpec{r.ID, coreConfig(r), []int64{r.ID}, listenerCount(r)}
		}
	}
	return want
}

func (a *agent) sameWorkers(want map[int64]coreSpec) bool {
	if len(want) != len(a.workers) {
		return false
	}
	for id, spec := range want {
		w := a.workers[id]
		if w == nil || !bytes.Equal(w.spec.config, spec.config) || !slices.Equal(w.spec.members, spec.members) {
			return false
		}
	}
	return true
}

func (a *agent) reconcile(retryBlocked bool) bool {
	a.conns.configure(a.state.Rules)
	want := a.expectedSpecs()
	same := a.sameWorkers(want)
	if same && (a.state.CoreMode != proto.ModeMerged || !retryBlocked || len(a.state.Blocked) == 0) {
		return false
	}
	if a.state.CoreMode == proto.ModeMerged {
		previous := a.state.Blocked
		// Healthy endpoints already in our own process are not competitors.
		// Probe only excluded endpoints on a no-op sync or retry tick.
		if same && len(a.workers) > 0 {
			next := map[int64]string{}
			admitted := false
			for _, r := range a.state.Rules {
				if previous[r.ID] == "" {
					continue
				}
				if err := preflight(r); err != nil {
					next[r.ID] = preflightMessage(err)
				} else {
					admitted = true
				}
			}
			if !admitted {
				if maps.Equal(next, previous) {
					return false
				}
				a.saveBlocked(next)
				return true
			}
		}
		a.stopWorkers(nil)
		clear(a.workers)
		blocked := map[int64]string{}
		rules := a.effectiveRules()
		rules = slices.DeleteFunc(rules, func(r proto.Rule) bool {
			if err := preflight(r); err != nil {
				blocked[r.ID] = preflightMessage(err)
				return true
			}
			return false
		})
		if !maps.Equal(previous, blocked) {
			a.saveBlocked(blocked)
		}
		want = make(map[int64]coreSpec)
		if spec, ok := mergedSpec(rules); ok {
			want[spec.id] = spec
		}
	}
	var stopping []*worker
	for id, w := range a.workers {
		if expected, ok := want[id]; ok && bytes.Equal(w.spec.config, expected.config) && slices.Equal(w.spec.members, expected.members) {
			continue
		}
		w.cancel(nil)
		stopping = append(stopping, w)
		delete(a.workers, id)
	}
	for _, w := range stopping {
		<-w.done
	}
	a.cleanWorkerFiles(want)
	for id, spec := range want {
		if a.workers[id] == nil {
			a.workers[id] = a.startWorker(spec, nil)
		}
	}
	return true
}

func (a *agent) saveBlocked(blocked map[int64]string) {
	next := a.state
	next.Blocked = blocked
	if err := a.save(next); err != nil {
		a.state.Blocked = blocked
		slog.Warn("保存合并端口预检结果失败", "error", err)
	}
}

func (a *agent) cleanWorkerFiles(want map[int64]coreSpec) {
	files, _ := filepath.Glob(filepath.Join(a.dir, "rules", "*.toml"))
	for _, p := range files {
		id, err := strconv.ParseInt(strings.TrimSuffix(filepath.Base(p), ".toml"), 10, 64)
		if err != nil || id <= 0 || p != a.scope.config(id) {
			continue
		}
		if _, keep := want[id]; !keep {
			_ = os.Remove(p)
			_ = os.Remove(a.scope.log(id))
			_ = os.Remove(a.scope.record(id))
		}
	}
}

func (a *agent) ruleStatuses() []proto.Status {
	out := make([]proto.Status, 0, len(a.state.Rules))
	for _, w := range a.workers {
		for _, id := range w.spec.members {
			v := w.status
			v.ID = id
			out = append(out, v)
		}
	}
	if a.state.CoreMode == proto.ModeMerged {
		for _, r := range a.state.Rules {
			if msg := a.state.Blocked[r.ID]; msg != "" {
				out = append(out, proto.Status{ID: r.ID, Status: "error", Msg: msg})
			}
		}
	}
	return out
}

func (a *agent) oldCoreWorkers() []int64 {
	var ids []int64
	for id, w := range a.workers {
		if a.deferCoreMigration && w.legacy != nil {
			continue
		}
		if w.core != a.coreHash || w.legacy != nil {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	return ids
}

func (a *agent) hasLegacyWorkers() bool {
	for _, w := range a.workers {
		if w.legacy != nil {
			return true
		}
	}
	return false
}

func (a *agent) adopt(want map[int64]coreSpec) error {
	adopted := map[int64]coreProcess{}
	var orphans []coreProcess
	err := a.scope.scan(func(p coreProcess) error {
		if spec, ok := want[p.id]; ok {
			if record, ok := a.scope.match(p, configSHA(spec.config)); ok {
				p.rec = record
				adopted[p.id] = p
				return nil
			}
		}
		orphans = append(orphans, p)
		return nil
	})
	err = errors.Join(err, stopProcesses(slices.Clone(orphans)))
	for _, p := range orphans {
		p.close()
	}
	if err != nil {
		for _, p := range adopted {
			p.close()
		}
		return err
	}
	for id, p := range adopted {
		a.workers[id] = a.startWorker(want[id], &p)
	}
	return nil
}

func listenerCount(r proto.Rule) int {
	if r.Protocol == "tcp+udp" {
		return 2
	}
	return 1
}
