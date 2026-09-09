// Package embedding defines the pluggable embedding backend used by the
// semantic cache. Implementations may run a local model in-process or call
// out to a provider's embedding endpoint; callers depend only on this
// interface.
package embedding

import (
	"context"
	"hash/fnv"
	"math"
	"strings"
)

// Backend turns text into a vector for similarity search.
type Backend interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

// HashBackend is a deterministic, dependency-free embedding suitable for the
// in-memory development cache. It is not a semantic model; production should
// replace it with a real embedding backend.
type HashBackend struct{ dimensions int }

func NewHashBackend(dimensions int) *HashBackend {
	if dimensions < 1 {
		dimensions = 256
	}
	return &HashBackend{dimensions: dimensions}
}

func (b *HashBackend) Embed(_ context.Context, text string) ([]float32, error) {
	v := make([]float32, b.dimensions)
	for _, token := range strings.Fields(strings.ToLower(text)) {
		h := fnv.New32a()
		_, _ = h.Write([]byte(token))
		v[int(h.Sum32())%len(v)]++
	}
	var norm float64
	for _, x := range v {
		norm += float64(x * x)
	}
	if norm == 0 {
		return v, nil
	}
	scale := float32(1 / math.Sqrt(norm))
	for i := range v {
		v[i] *= scale
	}
	return v, nil
}
