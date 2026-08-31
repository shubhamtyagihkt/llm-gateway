// Package ratelimit defines the per-key rate limiting interface. The v1.0
// implementation is a Redis-backed token bucket (docs/DESIGN.md ​§3); this
// package is the seam the HTTP layer is written against in the meantime.
package ratelimit

import (
	"context"
	"time"
)

// Limiter enforces a per-key quota. cost lets a caller weight a request
// (e.g. by expected token count) rather than always spending one unit.
type Limiter interface {
	Allow(ctx context.Context, key string, cost int) (allowed bool, retryAfter time.Duration, err error)
}
