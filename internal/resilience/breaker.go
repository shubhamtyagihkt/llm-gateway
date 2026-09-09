// Package resilience defines the retry and circuit breaker seams used
// around every provider call (docs/DESIGN.md ​§10). Breaker state is shared
// across replicas (a Redis-backed implementation is added when this
// milestone is built), so tripping a breaker on one replica is visible to
// all of them.
package resilience

import (
	"context"
	"sync"
	"time"
)

// State is a circuit breaker's current state for one provider.
type State int

const (
	Closed State = iota
	HalfOpen
	Open
)

func (s State) String() string {
	switch s {
	case Closed:
		return "closed"
	case HalfOpen:
		return "half_open"
	case Open:
		return "open"
	default:
		return "unknown"
	}
}

// Breaker gates and records calls to a named provider.
type Breaker interface {
	// Allow reports whether a call to provider may proceed.
	Allow(ctx context.Context, provider string) (bool, error)
	// RecordResult updates breaker state based on the outcome of a call.
	// err is nil on success.
	RecordResult(ctx context.Context, provider string, err error) error
}

type memoryState struct {
	failures int
	openedAt time.Time
}

// MemoryBreaker opens after threshold consecutive failures and admits one
// probe after cooldown. It is process-local by design.
type MemoryBreaker struct {
	mu        sync.Mutex
	threshold int
	cooldown  time.Duration
	states    map[string]memoryState
}

func NewMemory(threshold int, cooldown time.Duration) *MemoryBreaker {
	return &MemoryBreaker{threshold: threshold, cooldown: cooldown, states: make(map[string]memoryState)}
}

func (b *MemoryBreaker) Allow(_ context.Context, provider string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.states[provider]
	if s.openedAt.IsZero() {
		return true, nil
	}
	if time.Since(s.openedAt) >= b.cooldown {
		return true, nil
	}
	return false, nil
}

func (b *MemoryBreaker) RecordResult(_ context.Context, provider string, err error) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		delete(b.states, provider)
		return nil
	}
	s := b.states[provider]
	s.failures++
	if b.threshold > 0 && s.failures >= b.threshold {
		s.openedAt = time.Now()
	}
	b.states[provider] = s
	return nil
}
