package agent

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"

	"forward-go/internal/proto"
)

const table = "fwd_agent"

type counter struct {
	key     string
	id      int64
	inbound bool
	bytes   uint64
}

func parseCounters(raw []byte) ([]counter, error) {
	var doc struct {
		NFT []struct {
			Rule *struct {
				Chain   string `json:"chain"`
				Handle  uint64 `json:"handle"`
				Comment string `json:"comment"`
				Expr    []struct {
					Counter *struct {
						Bytes uint64 `json:"bytes"`
					} `json:"counter"`
				} `json:"expr"`
			} `json:"rule"`
		} `json:"nftables"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	out := make([]counter, 0)
	for _, entry := range doc.NFT {
		r := entry.Rule
		if r == nil || !strings.HasPrefix(r.Comment, "r") {
			continue
		}
		name, direction, ok := strings.Cut(r.Comment[1:], "-")
		if !ok {
			continue
		}
		id, err := strconv.ParseInt(name, 10, 64)
		if err != nil || id < 1 {
			continue
		}
		inbound := direction == "in" && r.Chain == "input"
		if !inbound && (direction != "out" || r.Chain != "output") {
			continue
		}
		for _, e := range r.Expr {
			if e.Counter != nil {
				out = append(out, counter{fmt.Sprintf("%s/%d", r.Comment, r.Handle), id, inbound, e.Counter.Bytes})
				break
			}
		}
	}
	return out, nil
}
func counterDelta(previous map[string]uint64, rows []counter) (map[string]uint64, map[int64]proto.Traffic) {
	current := make(map[string]uint64, len(rows))
	delta := make(map[int64]proto.Traffic)
	for _, c := range rows {
		current[c.key] = c.bytes
		d := c.bytes
		if old := previous[c.key]; old <= d {
			d -= old
		}
		if d == 0 {
			continue
		}
		v := delta[c.id]
		v.ID = c.id
		if c.inbound {
			v.Up = addBytes(v.Up, d)
		} else {
			v.Down = addBytes(v.Down, d)
		}
		delta[c.id] = v
	}
	return current, delta
}
func addBytes(v int64, d uint64) int64 {
	if d > uint64(math.MaxInt64-v) {
		return math.MaxInt64
	}
	return v + int64(d)
}

func nft(input string, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "nft", args...)
	if input != "" {
		cmd.Stdin = strings.NewReader(input)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	b, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("nft %v: %w: %s", args, err, strings.TrimSpace(stderr.String()))
	}
	return b, nil
}
func tableExists() (bool, error) {
	b, err := nft("", "-j", "list", "tables")
	if err != nil {
		return false, err
	}
	var doc struct {
		NFT []struct {
			Table *struct{ Family, Name string } `json:"table"`
		} `json:"nftables"`
	}
	if err = json.Unmarshal(b, &doc); err != nil {
		return false, err
	}
	for _, e := range doc.NFT {
		if t := e.Table; t != nil && t.Family == "inet" && t.Name == table {
			return true, nil
		}
	}
	return false, nil
}

// Ignore live counter values, but retain addresses, hooks, expressions and
// handles. The unused generation chain makes a recreated table distinguishable
// even when the kernel assigns the same handles and packet counts.
func nftIdentity(raw []byte) (gen, shape string, err error) {
	var doc struct {
		NFT []map[string]json.RawMessage `json:"nftables"`
	}
	if err = json.Unmarshal(raw, &doc); err != nil {
		return
	}
	for _, entry := range doc.NFT {
		delete(entry, "metainfo")
		if b := entry["chain"]; b != nil {
			var chain struct{ Name string }
			if err = json.Unmarshal(b, &chain); err != nil {
				return
			}
			if strings.HasPrefix(chain.Name, "generation_") {
				gen = chain.Name
			}
		}
		if b := entry["rule"]; b != nil {
			var r map[string]json.RawMessage
			if err = json.Unmarshal(b, &r); err != nil {
				return
			}
			var expr []map[string]json.RawMessage
			if err = json.Unmarshal(r["expr"], &expr); err != nil {
				return
			}
			for _, e := range expr {
				if _, ok := e["counter"]; ok {
					e["counter"] = json.RawMessage("null")
				}
			}
			r["expr"], _ = json.Marshal(expr)
			entry["rule"], _ = json.Marshal(r)
		}
	}
	b, _ := json.Marshal(doc.NFT)
	return gen, configSHA(b), nil
}

func (a *agent) collect() error {
	if !a.hasTable {
		return nil
	}
	b, err := nft("", "-j", "-a", "list", "table", "inet", table)
	if err != nil {
		return err
	}
	gen, shape, err := nftIdentity(b)
	if err != nil {
		return err
	}
	rows, err := parseCounters(b)
	if err != nil {
		return err
	}
	previous := a.state.Baseline
	// An empty generation only exists before the first compatible migration.
	if gen != a.state.CounterGeneration || (gen == "" && a.state.CounterShape != "") {
		previous = nil
	}
	current, delta := counterDelta(previous, rows)
	a.liveCounterShape = shape
	return a.recordCounters(current, delta, gen)
}

type counterRule struct {
	ID       int64
	Port     int
	Protocol string
	ConnLog  bool
}

func counterSpec(rules []proto.Rule) []counterRule {
	out := make([]counterRule, 0, len(rules))
	for _, r := range rules {
		out = append(out, counterRule{r.ID, r.ListenPort, r.Protocol, r.ConnLog})
	}
	slices.SortFunc(out, func(a, b counterRule) int {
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
func nftScript(replace bool, rules []counterRule, gen string) string {
	var b strings.Builder
	if replace {
		fmt.Fprintf(&b, "delete table inet %s\n", table)
	}
	fmt.Fprintf(&b, "add table inet %s\n", table)
	fmt.Fprintf(&b, "add chain inet %s %s\n", table, gen)
	for _, chain := range []string{"input", "output"} {
		fmt.Fprintf(&b, "add chain inet %s %s { type filter hook %s priority -150; policy accept; }\n", table, chain, chain)
	}
	// Holding one ct expression enables tracking in otherwise untracked namespaces.
	// This private rule has no verdict and changes neither filtering nor NAT.
	for _, r := range rules {
		if r.ConnLog {
			fmt.Fprintf(&b, "add rule inet %s input ct state new comment \"connection telemetry\"\n", table)
			break
		}
	}
	for _, r := range rules {
		for _, p := range strings.Split(r.Protocol, "+") {
			fmt.Fprintf(&b, "add rule inet %s input %s dport %d counter comment \"r%d-in\"\n", table, p, r.Port, r.ID)
			fmt.Fprintf(&b, "add rule inet %s output %s sport %d counter comment \"r%d-out\"\n", table, p, r.Port, r.ID)
		}
	}
	return b.String()
}

func specSHA(spec []counterRule) string { b, _ := json.Marshal(spec); return configSHA(b) }

func (a *agent) rebuild(spec []counterRule, force bool) error {
	if a.hasTable && !force && a.state.CounterSpec == specSHA(spec) && a.state.CounterShape != "" && a.state.CounterShape == a.liveCounterShape {
		return nil
	}
	if err := a.collect(); err != nil {
		return err
	}
	var random [12]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	gen := "generation_" + hex.EncodeToString(random[:])
	if _, err := nft(nftScript(a.hasTable, spec, gen), "-f", "-"); err != nil {
		return err
	}
	a.hasTable = true
	b, err := nft("", "-j", "-a", "list", "table", "inet", table)
	if err != nil {
		return err
	}
	actual, shape, err := nftIdentity(b)
	if err != nil {
		return err
	}
	if actual != gen {
		return fmt.Errorf("nftables 表在重建期间发生变化")
	}
	next := a.state
	next.Baseline = nil
	next.CounterGeneration, next.CounterShape, next.CounterSpec = gen, shape, specSHA(spec)
	if err := a.save(next); err != nil {
		return err
	}
	a.liveCounterShape = shape
	return nil
}

func deleteTable() error {
	exists, err := tableExists()
	if err != nil || !exists {
		return err
	}
	_, err = nft("", "delete", "table", "inet", table)
	return err
}
