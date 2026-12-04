package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/globussoft/callified-backend/internal/config"
)

func TestBlockedLoginIPReturnsBeforeAccountLookup(t *testing.T) {
	s := &Server{loginLimiter: newLoginRateLimiter()}
	now := time.Now()
	for i := 0; i < loginRateLimitMaxFailures; i++ {
		s.loginLimiter.registerFailure("192.0.2.5", "agent@example.test", now)
	}
	r := httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(`{"email":"another-user","password":"test-password"}`))
	r.RemoteAddr = "192.0.2.5:1234"
	r.Header.Set("X-Forwarded-For", "198.51.100.7, 192.0.2.5")
	r.Header.Set("X-Real-IP", "198.51.100.7")
	w := httptest.NewRecorder()
	// No DB is installed: a lookup on this path is a regression.
	s.login(w, r)
	if w.Code != http.StatusTooManyRequests || w.Header().Get("Retry-After") == "" {
		t.Fatalf("expected rate-limited response, got %d: %s", w.Code, w.Body.String())
	}
}

func TestLoginRateLimiterBlocksAfterFiveFailures(t *testing.T) {
	limiter := newLoginRateLimiter()
	now := time.Date(2026, time.July, 24, 16, 0, 0, 0, time.UTC)

	for i := 0; i < loginRateLimitMaxFailures-1; i++ {
		if retryAfter := limiter.registerFailure("203.0.113.9", "agent@example.com", now); retryAfter != 0 {
			t.Fatalf("unexpected retryAfter before limit: %v", retryAfter)
		}
	}

	retryAfter := limiter.registerFailure("203.0.113.9", "agent@example.com", now)
	if retryAfter < 29*time.Second || retryAfter > 30*time.Second {
		t.Fatalf("expected ~30s retryAfter at limit, got %v", retryAfter)
	}

	wait, blocked := limiter.check("203.0.113.9", "agent@example.com", now.Add(5*time.Second))
	if !blocked {
		t.Fatalf("expected limiter to block after five failures")
	}
	if wait < 24*time.Second || wait > 25*time.Second {
		t.Fatalf("expected ~25s remaining wait, got %v", wait)
	}
}

func TestLoginRateLimiterDoesNotBlockBeforeThreshold(t *testing.T) {
	limiter := newLoginRateLimiter()
	now := time.Date(2026, time.July, 24, 16, 2, 0, 0, time.UTC)

	limiter.registerFailure("203.0.113.12", "agent@example.com", now)

	if wait, blocked := limiter.check("203.0.113.12", "agent@example.com", now.Add(time.Second)); blocked || wait != 0 {
		t.Fatalf("expected no block before threshold, blocked=%v wait=%v", blocked, wait)
	}
}

func TestLoginRateLimiterResetOnSuccess(t *testing.T) {
	limiter := newLoginRateLimiter()
	now := time.Date(2026, time.July, 24, 16, 5, 0, 0, time.UTC)

	for i := 0; i < loginRateLimitMaxFailures; i++ {
		limiter.registerFailure("203.0.113.10", "user@example.com", now)
	}

	limiter.reset("203.0.113.10", "user@example.com")
	if wait, blocked := limiter.check("203.0.113.10", "user@example.com", now.Add(time.Second)); blocked || wait != 0 {
		t.Fatalf("expected limiter state to clear after reset, blocked=%v wait=%v", blocked, wait)
	}
}

func TestLoginRateLimiterUnlocksAfterWindow(t *testing.T) {
	limiter := newLoginRateLimiter()
	now := time.Date(2026, time.July, 24, 16, 10, 0, 0, time.UTC)

	for i := 0; i < loginRateLimitMaxFailures; i++ {
		limiter.registerFailure("203.0.113.11", "unlock@example.com", now)
	}

	if wait, blocked := limiter.check("203.0.113.11", "unlock@example.com", now.Add(10*time.Second)); !blocked || wait <= 0 {
		t.Fatalf("expected limiter to remain blocked before window ends, blocked=%v wait=%v", blocked, wait)
	}

	if wait, blocked := limiter.check("203.0.113.11", "unlock@example.com", now.Add(31*time.Second)); blocked || wait != 0 {
		t.Fatalf("expected limiter to unlock after window, blocked=%v wait=%v", blocked, wait)
	}
}

func TestLoginClientIPUsesProxySanitizedAddressOnlyFromLoopback(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("POST", "/api/auth/login", nil)
	r.RemoteAddr = "127.0.0.1:4321"
	r.Header.Set("X-Forwarded-For", "198.51.100.12, 192.0.2.44")
	r.Header.Set("X-Real-IP", "192.0.2.44")

	if got := s.loginClientIP(r); got != "192.0.2.44" {
		t.Fatalf("expected proxy-sanitized IP, got %q", got)
	}
	r.RemoteAddr = "10.0.0.8:4321"
	if got := s.loginClientIP(r); got != "10.0.0.8" {
		t.Fatalf("expected untrusted peer IP, got %q", got)
	}
	s.cfg = &config.Config{LoginTrustPrivateProxy: true}
	if got := s.loginClientIP(r); got != "192.0.2.44" {
		t.Fatalf("expected private proxy-sanitized IP, got %q", got)
	}
	r.RemoteAddr = "203.0.113.19:4321"
	if got := s.loginClientIP(r); got != "203.0.113.19" {
		t.Fatalf("expected public peer IP even with private proxy trust enabled, got %q", got)
	}
}
