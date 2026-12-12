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

	// maxTrackedKeys is the sweep threshold: past it, expired keys are
	// swept opportunistically on recorded attempts. Live keys are not
	// capped (local-app scale; recorded attempts remain the budget).
	maxTrackedKeys = 1024
)

// LoginLimiterKey builds the limiter key for one username+IP pair. The
// caller passes the trimmed username (Python strips before lookup,
// app/main.py:162) and the client IP string. The username enters the key
// only as its SHA-256 digest, so an oversized attacker-chosen username
// cannot bloat the retained key; distinct usernames stay distinct.
func LoginLimiterKey(username, ip string) string {
	return Digest(username) + "\x00" + ip
}

// Limiter tracks login-attempt timestamps per key. The clock is injected
// by passing now explicitly, so tests never sleep. Safe for concurrent
// use; a nil Limiter admits every attempt and records nothing.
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

// sweepLocked prunes every key once the map grows past maxTrackedKeys, so
// keys for one-off attempts cannot accumulate forever. Caller holds mu.
func (l *Limiter) sweepLocked(now time.Time) {
	if len(l.failures) <= maxTrackedKeys {
		return
	}
	for key := range l.failures {
		l.pruneLocked(key, now)
	}
}

// BeginAttempt atomically reserves one login attempt for key at now: if
// the key already has MaxLoginFailures attempts inside the window it
// returns false (deny); otherwise it records this attempt and returns
// true (admit to verification). Reserving under the lock — before the
// ~30ms argon2 verify — means a concurrent burst cannot all pass the
// check and exceed the budget. Callers Reset on successful login and
// Withdraw on post-admission internal errors; a credential failure
// leaves the attempt counted.
func (l *Limiter) BeginAttempt(key string, now time.Time) bool {
	if l == nil {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pruneLocked(key, now) >= MaxLoginFailures {
		return false
	}
	l.failures[key] = append(l.failures[key], now)
	l.sweepLocked(now)
	return true
}

// Withdraw removes one reservation made by BeginAttempt for key at now.
// Handlers call it when an admitted attempt ends in an internal error
// (500) rather than a credential outcome, so server faults never consume
// a user's failure budget. Withdrawing a timestamp that was never
// reserved (or already pruned) is a no-op.
func (l *Limiter) Withdraw(key string, now time.Time) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	ts := l.failures[key]
	for i, t := range ts {
		if t.Equal(now) {
			ts = append(ts[:i], ts[i+1:]...)
			break
		}
	}
	if len(ts) == 0 {
		delete(l.failures, key)
		return
	}
	l.failures[key] = ts
}

// Reset clears key's attempts (successful login).
func (l *Limiter) Reset(key string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.failures, key)
}
