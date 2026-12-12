package auth

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

var limiterT0 = time.Date(2026, 12, 13, 8, 0, 0, 0, time.UTC)

// reserveNTimes records n admitted attempts (reservations) for key.
func reserveNTimes(l *Limiter, key string, n int, at time.Time) {
	for i := 0; i < n; i++ {
		l.BeginAttempt(key, at)
	}
}

// failuresAt prunes and counts key's attempts inside the window at now.
func failuresAt(l *Limiter, key string, now time.Time) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.pruneLocked(key, now)
}

func TestLimiterThreshold(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	reserveNTimes(l, key, MaxLoginFailures-1, limiterT0)
	if got := failuresAt(l, key, limiterT0); got != MaxLoginFailures-1 {
		t.Fatalf("count = %d, want %d", got, MaxLoginFailures-1)
	}
	l.BeginAttempt(key, limiterT0)
	if got := failuresAt(l, key, limiterT0); got != MaxLoginFailures {
		t.Fatalf("count = %d, want %d", got, MaxLoginFailures)
	}
	if l.BeginAttempt(key, limiterT0) {
		t.Fatal("attempt beyond the budget must be denied")
	}
}

func TestLimiterWindowBoundaryInclusive(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	reserveNTimes(l, key, MaxLoginFailures, limiterT0)
	if got := failuresAt(l, key, limiterT0.Add(LoginFailureWindow)); got != MaxLoginFailures {
		t.Fatalf("at exactly one window old count = %d, want %d (inclusive >= since)", got, MaxLoginFailures)
	}
	if got := failuresAt(l, key, limiterT0.Add(LoginFailureWindow+time.Second)); got != 0 {
		t.Fatalf("past the window count = %d, want 0", got)
	}
}

func TestLimiterSlidingWindow(t *testing.T) {
	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	reserveNTimes(l, key, 4, limiterT0)
	l.BeginAttempt(key, limiterT0.Add(9*time.Minute))
	if got := failuresAt(l, key, limiterT0.Add(9*time.Minute)); got != 5 {
		t.Fatalf("count at +9m = %d, want 5", got)
	}
	// At T0+10m1s the first four age out; only the T0+9m attempt remains.
	later := limiterT0.Add(LoginFailureWindow + time.Second)
	if got := failuresAt(l, key, later); got != 1 {
		t.Fatalf("count at +10m1s = %d, want 1 surviving", got)
	}
	reserveNTimes(l, key, 4, later) // 1 surviving + 4 new = 5
	if got := failuresAt(l, key, later); got != 5 {
		t.Fatalf("count after refill = %d, want 5", got)
	}
}

func TestLimiterKeySeparationAndReset(t *testing.T) {
	l := NewLimiter()
	aliceIP1 := LoginLimiterKey("alice", "127.0.0.1")
	reserveNTimes(l, aliceIP1, MaxLoginFailures, limiterT0)
	if got := failuresAt(l, LoginLimiterKey("alice", "10.0.0.2"), limiterT0); got != 0 {
		t.Fatalf("same username another IP count = %d, want 0", got)
	}
	if got := failuresAt(l, LoginLimiterKey("bob", "127.0.0.1"), limiterT0); got != 0 {
		t.Fatalf("another username same IP count = %d, want 0", got)
	}
	l.Reset(aliceIP1)
	if got := failuresAt(l, aliceIP1, limiterT0); got != 0 {
		t.Fatalf("after Reset count = %d, want 0 (successful login)", got)
	}
}

func TestLimiterBeginAttemptReservesAtomically(t *testing.T) {
	var nilLimiter *Limiter
	if !nilLimiter.BeginAttempt("k", limiterT0) {
		t.Fatal("nil limiter must admit attempts")
	}
	nilLimiter.Reset("k")

	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	for i := 1; i <= MaxLoginFailures; i++ {
		if !l.BeginAttempt(key, limiterT0) {
			t.Fatalf("attempt %d must be admitted (reserve before verify)", i)
		}
	}
	if l.BeginAttempt(key, limiterT0) {
		t.Fatal("attempt beyond the budget must be denied at reserve time")
	}
	l.Reset(key)
	if !l.BeginAttempt(key, limiterT0) {
		t.Fatal("Reset (successful login) must free the key")
	}

	// Concurrent burst: exactly MaxLoginFailures admissions, never more.
	l2 := NewLimiter()
	const burst = 20
	admitted := make(chan bool, burst)
	var wg sync.WaitGroup
	for i := 0; i < burst; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			admitted <- l2.BeginAttempt(key, limiterT0)
		}()
	}
	wg.Wait()
	close(admitted)
	got := 0
	for ok := range admitted {
		if ok {
			got++
		}
	}
	if got != MaxLoginFailures {
		t.Fatalf("concurrent BeginAttempt admitted %d, want exactly %d", got, MaxLoginFailures)
	}
}

func TestLimiterWithdraw(t *testing.T) {
	var nilLimiter *Limiter
	nilLimiter.Withdraw("k", limiterT0) // must not panic

	l := NewLimiter()
	key := LoginLimiterKey("alice", "127.0.0.1")
	reserveNTimes(l, key, 3, limiterT0)
	l.Withdraw(key, limiterT0)
	if got := failuresAt(l, key, limiterT0); got != 2 {
		t.Fatalf("after one Withdraw count = %d, want 2", got)
	}
	// Withdrawing a timestamp that was never reserved is a no-op.
	l.Withdraw(key, limiterT0.Add(time.Minute))
	if got := failuresAt(l, key, limiterT0); got != 2 {
		t.Fatalf("foreign Withdraw changed count to %d, want 2", got)
	}
	l.Withdraw(key, limiterT0)
	l.Withdraw(key, limiterT0)
	if l.BeginAttempt(key, limiterT0) != true {
		t.Fatal("fully withdrawn key must admit again")
	}
	if got := failuresAt(l, key, limiterT0); got != 1 {
		t.Fatalf("count after re-admit = %d, want 1", got)
	}
}

func TestLimiterKeyIsBoundedDigest(t *testing.T) {
	longA := strings.Repeat("u", 5000)
	longB := strings.Repeat("u", 5000) + "x" // differs only beyond any truncation point
	keyA := LoginLimiterKey(longA, "127.0.0.1")
	keyB := LoginLimiterKey(longB, "127.0.0.1")
	if len(keyA) > 64+1+len("127.0.0.1") {
		t.Fatalf("key retains oversized username verbatim: len=%d", len(keyA))
	}
	if keyA == keyB {
		t.Fatal("usernames differing at the tail must stay distinct keys (digest, not truncation)")
	}
	if LoginLimiterKey("alice", "127.0.0.1") == LoginLimiterKey("alice", "10.0.0.2") {
		t.Fatal("different IPs must stay different keys")
	}
}

func TestLimiterSweepsExpiredKeys(t *testing.T) {
	l := NewLimiter()
	for i := 0; i < maxTrackedKeys+5; i++ {
		l.BeginAttempt(LoginLimiterKey(fmt.Sprintf("user-%d", i), "127.0.0.1"), limiterT0)
	}
	if len(l.failures) < maxTrackedKeys {
		t.Fatalf("setup: tracked %d keys, want >= %d", len(l.failures), maxTrackedKeys)
	}
	// A later attempt past the window sweeps the expired keys.
	l.BeginAttempt(LoginLimiterKey("fresh", "127.0.0.1"), limiterT0.Add(LoginFailureWindow+time.Second))
	if got := len(l.failures); got > 2 {
		t.Fatalf("after sweep tracked %d keys, want only live ones", got)
	}
}
