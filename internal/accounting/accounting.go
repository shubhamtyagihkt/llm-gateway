// Package accounting turns provider-reported token usage into cost, and
// defines where completed-request records go. Cost is computed off the
// client's critical path (docs/DESIGN.md ​§9).
package accounting

import (
	"context"
	"sync"

	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

// Cost computes the USD cost of a request given its provider/model price
// (USD per 1M tokens, per pricing.yaml) and reported usage.
func Cost(price config.ModelPrice, usage providers.Usage) float64 {
	const perMillion = 1_000_000.0
	input := float64(usage.InputTokens) * price.Input / perMillion
	output := float64(usage.OutputTokens) * price.Output / perMillion
	return input + output
}

// Record is one completed request's usage and cost, attributable to a
// tenant, provider, and model.
type Record struct {
	TenantID string
	Provider string
	Model    string
	Usage    providers.Usage
	CostUSD  float64
}

// Recorder persists completed-request records. A concrete implementation
// (Redis aggregate counters, a log sink, etc.) is added alongside metrics.
type Recorder interface {
	Record(ctx context.Context, rec Record) error
}

// MemoryRecorder keeps completed request records in this process. It is
// intentionally small and useful for development/testing; callers may inspect
// a snapshot without racing active requests.
type MemoryRecorder struct {
	mu      sync.RWMutex
	records []Record
}

func NewMemoryRecorder() *MemoryRecorder { return &MemoryRecorder{} }

func (r *MemoryRecorder) Record(_ context.Context, rec Record) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.records = append(r.records, rec)
	return nil
}

func (r *MemoryRecorder) Records() []Record {
	r.mu.RLock()
	defer r.mu.RUnlock()
	return append([]Record(nil), r.records...)
}
