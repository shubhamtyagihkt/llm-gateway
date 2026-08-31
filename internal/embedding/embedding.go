// Package embedding defines the pluggable embedding backend used by the
// semantic cache. Implementations may run a local model in-process or call
// out to a provider's embedding endpoint; callers depend only on this
// interface.
package embedding

import "context"

// Backend turns text into a vector for similarity search.
type Backend interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}
