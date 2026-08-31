// Package resilience defines the retry and circuit breaker seams used
// around every provider call (docs/DESIGN.md ​§10). Breaker state is shared
// across replicas (a Redis-backed implementation is added when this
// milestone is built), so tripping a breaker on one replica is visible to
// all of them.
package resilience

import "context"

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
