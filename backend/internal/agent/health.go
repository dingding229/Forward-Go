package agent

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"math/rand/v2"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"forward-go/internal/proto"
)

const probeInterval = 30 * time.Second
const probeTimeout = 3 * time.Second
const probeJitter = 4 * time.Second
const probeConcurrency = 32

type healthTarget struct {
	Sample   proto.Health `json:"sample"`
	Success  int          `json:"success"`
	Failure  int          `json:"failure"`
	QueuedAt int64        `json:"queued_at"`
	Pending  bool         `json:"pending,omitempty"`
}
type targetHealthMap map[string]healthTarget

func dialTargetKey(target string) string {
	host, port, err := net.SplitHostPort(target)
	if err != nil {
		return target
	}
	if ip := net.ParseIP(host); ip != nil {
		host = ip.String()
	} else {
		host = strings.ToLower(host)
	}
	if n, err := strconv.Atoi(port); err == nil {
		port = strconv.Itoa(n)
	}
	return net.JoinHostPort(host, port)
}

func probeTargets(rules []proto.Rule) []string {
	seen := map[string]bool{}
	var out []string
	for _, r := range rules {
		if r.HealthCheck {
			for _, t := range proto.Targets(r) {
				k := dialTargetKey(t)
				if !seen[k] {
					seen[k] = true
					out = append(out, k)
				}
			}
		}
	}
	rand.Shuffle(len(out), func(i, j int) { out[i], out[j] = out[j], out[i] })
	return out
}

func probeError(err error) string {
	if err == nil {
		return ""
	}
	var dns *net.DNSError
	var ne net.Error
	switch {
	case errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &ne) && ne.Timeout()):
		return "timeout"
	case errors.As(err, &dns):
		return "dns"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "refused"
	case errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENETUNREACH):
		return "unreachable"
	default:
		return "connect"
	}
}

func probeRound(ctx context.Context, rules []proto.Rule, dial func(context.Context, string, string) (net.Conn, error), jitter time.Duration) map[string]proto.Health {
	keys := probeTargets(rules)
	if len(keys) == 0 {
		return nil
	}
	n := min(probeConcurrency, len(keys))
	jobs := make(chan string)
	results := make(chan proto.Health, len(keys))
	var wg sync.WaitGroup
	spacedUntil := time.Now().Add(jitter)
	for range n {
		wg.Go(func() {
			for k := range jobs {
				if d := time.Until(spacedUntil); d > 0 {
					t := time.NewTimer(rand.N(d))
					select {
					case <-ctx.Done():
						t.Stop()
						return
					case <-t.C:
					}
				}
				if ctx.Err() != nil {
					return
				}
				start := time.Now()
				c, cancel := context.WithTimeout(ctx, probeTimeout)
				conn, err := dial(c, "tcp", k)
				cancel()
				if conn != nil {
					_ = conn.Close()
				}
				results <- proto.Health{Target: k, OK: err == nil, Latency: min(3000, int(time.Since(start).Milliseconds())), Err: probeError(err), TS: time.Now().Unix()}
			}
		})
	}
Jobs:
	for _, k := range keys {
		select {
		case jobs <- k:
		case <-ctx.Done():
			break Jobs
		}
	}
	close(jobs)
	wg.Wait()
	close(results)
	out := make(map[string]proto.Health, len(keys))
	for v := range results {
		out[v.Target] = v
	}
	return out
}

// Prune state on a rule edit without resetting streaks or active membership
// for targets that still exist. Never retain an exclusion after disabling failover.
func trimHealth(previous map[int64]targetHealthMap, rules []proto.Rule) map[int64]targetHealthMap {
	out := make(map[int64]targetHealthMap)
	for _, r := range rules {
		if !r.HealthCheck {
			continue
		}
		for _, target := range proto.Targets(r) {
			h, found := previous[r.ID][target]
			if !found {
				continue
			}
			if !r.Failover {
				h.Sample.Excluded = false
				h.Success, h.Failure = 0, 0
			}
			if out[r.ID] == nil {
				out[r.ID] = make(targetHealthMap)
			}
			out[r.ID][target] = h
		}
	}
	return out
}

func updateHealth(previous map[int64]targetHealthMap, rules []proto.Rule, results map[string]proto.Health) map[int64]targetHealthMap {
	next := trimHealth(previous, rules)
	for _, r := range rules {
		if !r.HealthCheck {
			continue
		}
		states := next[r.ID]
		if states == nil {
			states = make(targetHealthMap)
			next[r.ID] = states
		}
		var anyOK bool
		var active int
		candidates := map[string]bool{}
		for _, t := range proto.Targets(r) {
			if _, seen := candidates[t]; seen {
				continue
			}
			old := states[t]
			h, found := results[dialTargetKey(t)]
			if !found {
				candidates[t] = old.Sample.Excluded
				if !old.Sample.Excluded {
					active++
				}
				continue
			}
			h.Target, h.RuleID, h.Excluded = t, r.ID, old.Sample.Excluded
			if h.OK {
				anyOK = true
				old.Success = min(2, old.Success+1)
				old.Failure = 0
			} else {
				old.Failure = min(3, old.Failure+1)
				old.Success = 0
			}
			excluded := r.Failover && (old.Failure >= 3 || (h.Excluded && old.Success < 2))
			candidates[t] = excluded
			if !excluded {
				active++
			}
			baseline := previous[r.ID][t].Sample
			if old.QueuedAt == 0 || h.TS/300 != old.QueuedAt/300 || h.OK != baseline.OK || h.Err != baseline.Err || h.Latency != baseline.Latency {
				old.Pending = true
				old.QueuedAt = h.TS
			}
			old.Sample = h
			states[t] = old
		}
		// If all probes fail or no eligible route remains, keep the last applied
		// target set; an unhealthy backend is better than an empty configuration.
		if anyOK && active > 0 {
			for t, excluded := range candidates {
				h := states[t]
				if h.Sample.Excluded == excluded || h.Sample.TS == 0 {
					continue
				}
				h.Sample.Excluded = excluded
				h.Pending = true
				h.QueuedAt = h.Sample.TS
				states[t] = h
			}
		}
	}
	return next
}

func effectiveRule(r proto.Rule, h targetHealthMap) proto.Rule {
	if !r.Failover || len(h) == 0 {
		return r
	}
	all := proto.Targets(r)
	var selected []string
	var indices []int
	for i, t := range all {
		if !h[t].Sample.Excluded {
			selected = append(selected, t)
			indices = append(indices, i)
		}
	}
	if len(selected) == 0 || len(selected) == len(all) {
		return r
	}
	r.Remote, r.ExtraRemotes = selected[0], selected[1:]
	if len(selected) == 1 {
		r.Balance = ""
		return r
	}
	// Explicit weight vectors refer to the original target order. Remap them
	// when promoting an alternate to the primary position.
	if mode, raw, ok := strings.Cut(r.Balance, ":"); ok {
		weights := strings.Split(raw, ",")
		kept := make([]string, len(indices))
		for i, j := range indices {
			kept[i] = "1"
			if j < len(weights) {
				kept[i] = strings.TrimSpace(weights[j])
			}
		}
		r.Balance = fmt.Sprintf("%s:%s", mode, strings.Join(kept, ","))
	}
	return r
}

func healthBatch(health map[int64]targetHealthMap) ([]proto.Health, map[int64]targetHealthMap) {
	if len(health) == 0 {
		return nil, health
	}
	next := maps.Clone(health)
	var out []proto.Health
	for id, tt := range health {
		var cloned targetHealthMap
		for k, v := range tt {
			if !v.Pending {
				continue
			}
			if cloned == nil {
				cloned = maps.Clone(tt)
				next[id] = cloned
			}
			v.Pending = false
			cloned[k] = v
			out = append(out, v.Sample)
			if len(out) == proto.MaxHealthBatch {
				return out, next
			}
		}
	}
	return out, next
}

func hasPendingHealth(health map[int64]targetHealthMap) bool {
	for _, tt := range health {
		for _, h := range tt {
			if h.Pending {
				return true
			}
		}
	}
	return false
}
