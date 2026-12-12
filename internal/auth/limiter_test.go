package auth

import (
	"sync"
	"testing"
	"time"
)

var limiterT0 = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

func failNTimes(l *Limiter, key string, n int, at time.Time) {
	for i := 0; i < n; i++ {
		l.RecordFailure(key, at)
	}
}

func TestLimiterThreshold(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	failNTimes(l, key, MaxLoginFailures-1, limiterT0)
	if l.TooMany(key, limiterT0) {
		t.Fatal("4 failures must not trip the limiter")
	}
	l.RecordFailure(key, limiterT0)
	if !l.TooMany(key, limiterT0) {
		t.Fatal("5 failures must trip the limiter")
	}
}

func TestLimiterWindowBoundaryInclusive(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	failNTimes(l, key, MaxLoginFailures, limiterT0)
	if !l.TooMany(key, limiterT0.Add(LoginFailureWindow)) {
		t.Fatal("failures exactly one window old still count (inclusive >= since)")
	}
	if l.TooMany(key, limiterT0.Add(LoginFailureWindow+time.Second)) {
		t.Fatal("failures older than the window must stop counting")
	}
}

func TestLimiterSlidingWindow(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	failNTimes(l, key, 4, limiterT0)
	l.RecordFailure(key, limiterT0.Add(9*time.Minute))
	if !l.TooMany(key, limiterT0.Add(9*time.Minute)) {
		t.Fatal("5 failures inside the window must trip")
	}
	// At T0+10m1s the first four age out; only the T0+9m failure remains.
	later := limiterT0.Add(LoginFailureWindow + time.Second)
	if l.TooMany(key, later) {
		t.Fatal("aged-out failures must free the key")
	}
	failNTimes(l, key, 4, later) // 1 surviving + 4 new = 5
	if !l.TooMany(key, later) {
		t.Fatal("surviving + new failures inside the window must trip again")
	}
}

func TestLimiterKeySeparationAndReset(t *testing.T) {
	l := NewLimiter()
	aliceIP1 := LoginLimiterKey("alice", "127.0.0.1")
	failNTimes(l, aliceIP1, MaxLoginFailures, limiterT0)
	if l.TooMany(LoginLimiterKey("alice", "10.0.0.2"), limiterT0) {
		t.Fatal("same username from another IP is a different key")
	}
	if l.TooMany(LoginLimiterKey("bob", "127.0.0.1"), limiterT0) {
		t.Fatal("another username from the same IP is a different key")
	}
	l.Reset(aliceIP1)
	if l.TooMany(aliceIP1, limiterT0) {
		t.Fatal("Reset must clear the key (successful login)")
	}
}

func TestLimiterNilSafeAndConcurrent(t *testing.T) {
	var nilLimiter *Limiter
	if nilLimiter.TooMany("k", limiterT0) {
		t.Fatal("nil limiter must never deny")
	}
	nilLimiter.RecordFailure("k", limiterT0)
	nilLimiter.Reset("k")

	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.RecordFailure(key, limiterT0)
			_ = l.TooMany(key, limiterT0)
		}()
	}
	wg.Wait()
	if got := len(l.failures[key]); got != 20 {
		t.Fatalf("recorded failures = %d, want 20", got)
	}
}
