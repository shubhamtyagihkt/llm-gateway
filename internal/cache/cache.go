// Package cache defines the semantic response cache interface. A concrete
// implementation (Redis-backed vector lookup, per docs/DESIGN.md ​§11) is
// added when the caching milestone is built; this package is the seam the
// rest of the gateway is written against in the meantime.
package cache

import (
	"context"
	"time"

	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

// CachedResponse is a stored (embedding, response) pair returned on a hit.
type CachedResponse struct {
	Response providers.UnifiedResponse
	StoredAt time.Time
}

// Cache looks up and stores responses by embedding similarity, scoped by an
// opaque scope string (the router combines route + tenant into this, so one
// tenant's cache never leaks into another's).
type Cache interface {
	Lookup(ctx context.Context, scope string, embedding []float32) (*CachedResponse, bool, error)
	Store(ctx context.Context, scope string, embedding []float32, resp providers.UnifiedResponse) error
}
