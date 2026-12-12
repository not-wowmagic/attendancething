package auth

import (
	"sync"
	"time"
)

// Login rate limiting (new hardening; Python has no login limiter — PR-01
// divergence D11): after MaxLoginFailures failed logins for one
// username+IP key inside a trailing LoginFailureWindow, further attempts
// are denied. The window bound is inclusive (a failure exactly
// LoginFailureWindow old still counts), matching Python's attendance
// check_rate_limit predicate `attempted_at >= now - 10m`
// (app/attendance_service.py:67-81).
//
// ponytail: state is in-memory (restart clears the window). The PR-03
// failed_attempts table cannot hold login failures — it is event-scoped
// with a NOT NULL event_id foreign key — so persistence would need new
// schema; revisit if the deployment model changes.
const (
	MaxLoginFailures   = 5
	LoginFailureWindow = 10 * time.Minute
)

// LoginLimiterKey builds the limiter key for one username+IP pair. The
// caller passes the trimmed username (Python strips before lookup,
// app/main.py:162) and the client IP string.
func LoginLimiterKey(username, ip string) string {
	return username + "\x00" + ip
}

// Limiter tracks failed-login timestamps per key. The clock is injected
// by passing now explicitly, so tests never sleep. Safe for concurrent
// use; a nil Limiter denies nothing and records nothing.
type Limiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
}

// NewLimiter builds an empty Limiter.
func NewLimiter() *Limiter {
	return &Limiter{failures: map[string][]time.Time{}}
}

// pruneLocked drops failures older than the window and returns the count
// still inside it. Caller holds mu.
func (l *Limiter) pruneLocked(key string, now time.Time) int {
	since := now.Add(-LoginFailureWindow)
	ts := l.failures[key]
	kept := ts[:0]
	for _, t := range ts {
		if !t.Before(since) { // attempted_at >= since counts (inclusive)
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, key)
		return 0
	}
	l.failures[key] = kept
	return len(kept)
}

// TooMany reports whether key already has MaxLoginFailures failures
// inside the trailing window at now.
func (l *Limiter) TooMany(key string, now time.Time) bool {
	if l == nil {
		return false
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pruneLocked(key, now) >= MaxLoginFailures
}

// RecordFailure notes one failed login for key at now.
func (l *Limiter) RecordFailure(key string, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pruneLocked(key, now)
	l.failures[key] = append(l.failures[key], now)
}

// Reset clears key's failures (successful login).
func (l *Limiter) Reset(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}
