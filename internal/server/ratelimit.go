package server

import (
	"sync"
	"time"
)

// RateLimiter is a fixed-window, per-key, in-memory limiter.
type RateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	now     func() time.Time
	entries map[string]*rateWindow
}

type rateWindow struct {
	start time.Time
	count int
}

func newRateLimiter(limit int, window time.Duration, now func() time.Time) *RateLimiter {
	if now == nil {
		now = time.Now
	}
	return &RateLimiter{limit: limit, window: window, now: now, entries: map[string]*rateWindow{}}
}

// Allow reports whether key may perform another attempt now.
func (r *RateLimiter) Allow(key string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	now := r.now()
	e, ok := r.entries[key]
	if !ok || now.Sub(e.start) >= r.window {
		r.entries[key] = &rateWindow{start: now, count: 1}
		return true
	}
	if e.count >= r.limit {
		return false
	}
	e.count++
	return true
}

// RetryAfter returns how long until key's window resets.
func (r *RateLimiter) RetryAfter(key string) time.Duration {
	r.mu.Lock()
	defer r.mu.Unlock()
	e, ok := r.entries[key]
	if !ok {
		return 0
	}
	left := r.window - r.now().Sub(e.start)
	if left < 0 {
		return 0
	}
	return left
}

// Reset clears all windows (used by tests).
func (r *RateLimiter) Reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.entries = map[string]*rateWindow{}
}
