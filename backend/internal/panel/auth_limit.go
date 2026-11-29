package panel

import (
	"context"
	"net/netip"
	"sync"
	"time"
)

const (
	maxAttempts       = 4096
	maxIPFailures     = 5
	failureTTL        = 10 * time.Minute
	maxGlobalFailures = 300
	// Bound expensive credential checks and guarantee a full table has an
	// evictable entry; an in-flight attempt must never lose its reservation.
	maxConcurrentChecks = 16
)

var (
	locked       = &apiError{429, "失败次数过多，请 10 分钟后重试"}
	globalLocked = &apiError{429, "认证失败请求过多，请稍后重试"}
)

func authSource(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return "unknown"
	}
	a = a.Unmap().WithZone("")
	if a.Is4() {
		return a.String()
	}
	return netip.PrefixFrom(a, 64).Masked().String()
}

type failureEntry struct {
	failures, pending int
	until             time.Time
}

type authLimiter struct {
	once  sync.Once
	slots chan struct{}

	mu         sync.Mutex
	ips        map[string]failureEntry
	global     [maxGlobalFailures]time.Time
	nextGlobal int
}

type authAttempt struct {
	l        *authLimiter
	ip       string
	finished bool
}

func (l *authLimiter) begin(ctx context.Context, ip string) (*authAttempt, error) {
	l.once.Do(func() { l.slots = make(chan struct{}, maxConcurrentChecks) })
	select {
	case l.slots <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-l.slots
			return nil, err
		}
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	a, exists := l.ips[ip]
	if !now.Before(a.until) {
		a.failures = 0
	}
	if a.pending+a.failures >= maxIPFailures {
		<-l.slots
		return nil, locked
	}
	if !exists && len(l.ips) >= maxAttempts {
		var oldest string
		var until time.Time
		for k, v := range l.ips {
			if v.pending == 0 && (oldest == "" || v.until.Before(until)) {
				oldest, until = k, v.until
			}
		}
		delete(l.ips, oldest)
	}
	if l.ips == nil {
		l.ips = make(map[string]failureEntry)
	}
	a.pending++
	l.ips[ip] = a
	return &authAttempt{l: l, ip: ip}, nil
}

func (a *authAttempt) close() {
	a.finish(false, nil)
	<-a.l.slots
}

func (a *authAttempt) check(compare func() bool, mismatch *apiError) error {
	// Only accounting is locked; compare may run bcrypt.
	if compare() {
		return a.finish(true, nil)
	}
	return a.finish(false, mismatch)
}

// An nil mismatch without success releases a reservation without changing
// the failure count (e.g. a database error). A success clears only recorded
// failures, never other requests' reservations.
func (a *authAttempt) finish(success bool, mismatch *apiError) error {
	if a.finished {
		return nil
	}
	a.finished = true
	l := a.l
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	entry := l.ips[a.ip]
	entry.pending--
	if success || !now.Before(entry.until) {
		entry.failures = 0
	}
	if mismatch != nil {
		entry.failures++
		entry.until = now.Add(failureTTL)
	}
	if entry.pending == 0 && entry.failures == 0 {
		delete(l.ips, a.ip)
	} else {
		l.ips[a.ip] = entry
	}
	if mismatch == nil {
		return nil
	}
	// Enforce a sliding one-minute budget on failure responses only. A
	// correct credential never consults this aggregate budget.
	if now.Sub(l.global[l.nextGlobal]) < time.Minute {
		return globalLocked
	}
	l.global[l.nextGlobal] = now
	l.nextGlobal = (l.nextGlobal + 1) % len(l.global)
	if entry.failures >= maxIPFailures {
		return locked
	}
	return mismatch
}

func (l *authLimiter) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for ip, a := range l.ips {
		if a.pending == 0 && !now.Before(a.until) {
			delete(l.ips, ip)
		}
	}
}

func (l *authLimiter) blocked(ip string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	a := l.ips[ip]
	return now.Before(a.until) && a.failures >= maxIPFailures
}
