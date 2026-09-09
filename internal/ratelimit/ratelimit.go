// Package ratelimit defines the per-key rate limiting interface. The v1.0
// implementation is a Redis-backed token bucket (docs/DESIGN.md ​§3); this
// package is the seam the HTTP layer is written against in the meantime.
package ratelimit

import (
	"context"
	"sync"
	"time"
)

// Limiter enforces a per-key quota. cost lets a caller weight a request
// (e.g. by expected token count) rather than always spending one unit.
type Limiter interface {
	Allow(ctx context.Context, key string, cost int) (allowed bool, retryAfter time.Duration, err error)
}

type bucket struct {
	tokens  float64
	updated time.Time
}

// MemoryLimiter is a process-local token bucket. It is suitable for one
// gateway instance; use a shared implementation when running replicas.
type MemoryLimiter struct {
	mu       sync.Mutex
	capacity float64
	rate     float64
	buckets  map[string]bucket
}

// NewMemory returns a limiter that permits capacity tokens and refills at
// tokensPerMinute. A non-positive value disables the corresponding limit.
func NewMemory(capacity, tokensPerMinute int) *MemoryLimiter {
	return &MemoryLimiter{capacity: float64(capacity), rate: float64(tokensPerMinute) / 60, buckets: make(map[string]bucket)}
}

func (l *MemoryLimiter) Allow(_ context.Context, key string, cost int) (bool, time.Duration, error) {
	if l.capacity <= 0 || l.rate <= 0 {
		return true, 0, nil
	}
	if cost < 1 {
		cost = 1
	}
	now := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	b, ok := l.buckets[key]
	if !ok {
		b = bucket{tokens: l.capacity, updated: now}
	}
	b.tokens = min(l.capacity, b.tokens+now.Sub(b.updated).Seconds()*l.rate)
	b.updated = now
	if b.tokens < float64(cost) {
		l.buckets[key] = b
		return false, time.Duration((float64(cost) - b.tokens) / l.rate * float64(time.Second)), nil
	}
	b.tokens -= float64(cost)
	l.buckets[key] = b
	return true, 0, nil
}

func min(a, b float64) float64 {
	if a < b {
		return a
	}
	return b
}
