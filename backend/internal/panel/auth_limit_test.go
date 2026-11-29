package panel

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAuthSource(t *testing.T) {
	s := &server{}
	for _, tt := range []struct{ addr, want string }{
		{"[2001:db8:0:1::1111]:80", "2001:db8:0:1::/64"},
		{"[2001:db8:0:1::2222]:90", "2001:db8:0:1::/64"},
		{"[2001:db8:0:2::1111]:80", "2001:db8:0:2::/64"},
		{"192.0.2.1:80", "192.0.2.1"},
		{"192.0.2.2:80", "192.0.2.2"},
		{"[::ffff:192.0.2.1]:80", "192.0.2.1"},
	} {
		r := httptest.NewRequest("POST", "/api/auth/login", nil)
		r.RemoteAddr = tt.addr
		r.Header.Set("X-Forwarded-For", "192.0.2.60")
		if got := authSource(s.clientIP(r)); got != tt.want {
			t.Errorf("%s: source %s, want %s", tt.addr, got, tt.want)
		}
	}
}

func TestAuthLimiterEvictsAndExpires(t *testing.T) {
	now := time.Now()
	l := authLimiter{ips: map[string]failureEntry{}}
	for i := 0; i < maxAttempts; i++ {
		l.ips[fmt.Sprint(i)] = failureEntry{failures: 5, until: now.Add(time.Duration(i+1) * time.Second)}
	}
	a, err := l.begin(context.Background(), "new")
	if err != nil {
		t.Fatal(err)
	}
	defer a.close()
	if _, exists := l.ips["0"]; exists || len(l.ips) != maxAttempts {
		t.Fatal("new source was not admitted by evicting the earliest expiry")
	}
	l.sweep(now.Add(time.Duration(maxAttempts+1) * time.Second))
	if len(l.ips) != 1 || l.ips["new"].pending != 1 {
		t.Fatal("sweep retained expired entries or removed a pending reservation")
	}
	if err := a.check(func() bool { return true }, nil); err != nil || len(l.ips) != 0 {
		t.Fatalf("successful check did not release the entry: %v", err)
	}
}

func TestAuthLimiterConcurrentReservationsAndUnlockedComparison(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var l authLimiter
	var entered atomic.Int32
	release := make(chan struct{})
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	gate := release
	ready := make(chan struct{}, maxIPFailures)
	results := make(chan error, maxIPFailures)
	var wg sync.WaitGroup
	for range maxIPFailures {
		wg.Add(1)
		go func() {
			defer wg.Done()
			a, err := l.begin(ctx, "same")
			if err == nil {
				defer a.close()
				err = a.check(func() bool { entered.Add(1); ready <- struct{}{}; <-gate; return false }, &apiError{401, "invalid"})
			}
			results <- err
		}()
	}
	for range maxIPFailures {
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("checks did not run concurrently outside the limiter lock")
		}
	}
	if a, err := l.begin(ctx, "same"); err != locked {
		if a != nil {
			a.close()
		}
		t.Fatalf("sixth attempt while checks are pending: %v", err)
	}
	other, err := l.begin(ctx, "another")
	if err != nil {
		t.Fatal(err)
	}
	if err := other.check(func() bool { return true }, nil); err != nil {
		t.Fatal(err)
	}
	other.close()
	close(release)
	release = nil
	wg.Wait()
	close(results)
	lockedResponses := 0
	for err := range results {
		if err == locked {
			lockedResponses++
		} else if e, _ := err.(*apiError); e == nil || e.code != 401 {
			t.Fatalf("unexpected result: %v", err)
		}
	}
	if entered.Load() != maxIPFailures || lockedResponses != 1 || !l.blocked("same", time.Now()) {
		t.Fatal("incorrect final failure count or lock response")
	}
}

func TestGlobalFailureBudgetDoesNotRejectSuccess(t *testing.T) {
	s, _ := testPanel(t)
	for i := 0; i <= maxGlobalFailures; i++ {
		a, err := s.authLimits.begin(context.Background(), fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
		failure := &apiError{401, "invalid"}
		want := failure
		if i == maxGlobalFailures {
			want = globalLocked
		}
		got := a.check(func() bool { return false }, failure)
		a.close()
		if got != want {
			t.Fatalf("failure %d: got %v, want %v", i+1, got, want)
		}
	}
	request(t, s.handler(), "POST", "/api/auth/login", "", `{"username":"test","password":"test-pass"}`, 200)
}

func TestPasswordFailuresShareBudgetAndAudit(t *testing.T) {
	s, token := testPanel(t)
	h := s.handler()
	const change = `{"old_password":"incorrect","new_password":"new-pass"}`
	for range 4 {
		request(t, h, "POST", "/api/auth/password", token, change, 400)
	}
	// A correctly verified old password clears the earlier failures even when
	// validation refuses the replacement (the original session stays valid).
	request(t, h, "POST", "/api/auth/password", token, `{"old_password":"test-pass","new_password":"short"}`, 400)
	for range 4 {
		request(t, h, "POST", "/api/auth/password", token, change, 400)
	}
	request(t, h, "POST", "/api/auth/password", token, change, 429)
	request(t, h, "POST", "/api/auth/login", "", `{"username":"test","password":"test-pass"}`, 429)
	var count, clean int
	err := s.db.QueryRow(`SELECT COUNT(*),SUM(CASE WHEN detail='修改密码失败' THEN 1 ELSE 0 END) FROM audit_logs WHERE action='auth.password' AND success=0`).Scan(&count, &clean)
	if err != nil || count != 10 || clean != count {
		t.Fatalf("change-password audit: total=%d clean=%d err=%v", count, clean, err)
	}
}

func TestForgotKeepsLiveCodeAndSilentlyLimitsSource(t *testing.T) {
	s, _ := testPanel(t)
	h := s.handler()
	known := resetCode{hash: sha256.Sum256([]byte("2A3B-4C5D")), expires: time.Now().Add(time.Hour), version: 1}
	s.code = known
	s.lastCode = time.Now().Add(-2 * time.Minute) // past the global issuance cooldown
	for range 4 {
		w := request(t, h, "POST", "/api/auth/forgot", "", "", 200)
		if w.Body.String() != "{\"ok\":true}\n" {
			t.Fatalf("unexpected response: %s", w.Body.String())
		}
	}
	if s.code != known {
		t.Fatal("forgot changed a live reset code")
	}
	var count int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM audit_logs WHERE action='auth.forgot'`).Scan(&count); err != nil || count != 3 {
		t.Fatalf("forgot audit: count=%d err=%v", count, err)
	}
	request(t, h, "POST", "/api/auth/reset", "", `{"code":"2A3B-4C5D","new_password":"new-pass"}`, 200)
	if s.code != (resetCode{}) {
		t.Fatal("used code remained in memory")
	}
}
