// Package cache defines the semantic response cache interface. A concrete
// implementation (Redis-backed vector lookup, per docs/DESIGN.md ​§11) is
// added when the caching milestone is built; this package is the seam the
// rest of the gateway is written against in the meantime.
package cache

import (
	"context"
	"math"
	"sync"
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

type entry struct {
	embedding []float32
	response  CachedResponse
	expires   time.Time
}

// MemoryCache performs a process-local cosine-similarity lookup. It is useful
// for local development but does not share entries across gateway replicas.
type MemoryCache struct {
	mu        sync.RWMutex
	threshold float32
	ttl       time.Duration
	entries   map[string][]entry
}

func NewMemory(threshold float32, ttl time.Duration) *MemoryCache {
	if threshold <= 0 {
		threshold = 0.98
	}
	return &MemoryCache{threshold: threshold, ttl: ttl, entries: make(map[string][]entry)}
}

func (c *MemoryCache) Lookup(_ context.Context, scope string, embedding []float32) (*CachedResponse, bool, error) {
	now := time.Now()
	c.mu.Lock()
	defer c.mu.Unlock()
	entries := c.entries[scope]
	kept := entries[:0]
	var best *CachedResponse
	var bestScore float32
	for _, e := range entries {
		if !e.expires.IsZero() && now.After(e.expires) {
			continue
		}
		kept = append(kept, e)
		score := cosine(embedding, e.embedding)
		if score >= c.threshold && (best == nil || score > bestScore) {
			result := e.response
			best = &result
			bestScore = score
		}
	}
	c.entries[scope] = kept
	return best, best != nil, nil
}

func (c *MemoryCache) Store(_ context.Context, scope string, embedding []float32, resp providers.UnifiedResponse) error {
	copyEmbedding := append([]float32(nil), embedding...)
	e := entry{embedding: copyEmbedding, response: CachedResponse{Response: resp, StoredAt: time.Now()}}
	if c.ttl > 0 {
		e.expires = time.Now().Add(c.ttl)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.entries[scope] = append(c.entries[scope], e)
	return nil
}

func cosine(a, b []float32) float32 {
	if len(a) != len(b) || len(a) == 0 {
		return 0
	}
	var dot, an, bn float32
	for i := range a {
		dot += a[i] * b[i]
		an += a[i] * a[i]
		bn += b[i] * b[i]
	}
	if an == 0 || bn == 0 {
		return 0
	}
	return dot / float32(math.Sqrt(float64(an)*float64(bn)))
}
