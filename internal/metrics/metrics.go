// Package metrics registers the gateway's Prometheus metrics
// (docs/DESIGN.md ​§12). Handlers in other packages record against the
// package-level vars here rather than each defining their own registry.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

var (
	RequestsTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_requests_total",
		Help: "Total requests handled, by provider, model, status, and cache outcome.",
	}, []string{"provider", "model", "status", "cache"})

	RequestDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gateway_request_duration_seconds",
		Help:    "End-to-end request duration, including any cache lookup and provider round-trip.",
		Buckets: prometheus.DefBuckets,
	}, []string{"provider", "model", "cache"})

	UpstreamDuration = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "gateway_upstream_duration_seconds",
		Help:    "Provider round-trip duration only, isolating gateway overhead from provider latency.",
		Buckets: prometheus.DefBuckets,
	}, []string{"provider", "model"})

	TokensTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_tokens_total",
		Help: "Total tokens processed, by provider, model, and direction (input/output).",
	}, []string{"provider", "model", "direction"})

	CostUSDTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_cost_usd_total",
		Help: "Total computed cost in USD, by provider, model, and tenant.",
	}, []string{"provider", "model", "tenant"})

	RetriesTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_retries_total",
		Help: "Total retry attempts, by provider.",
	}, []string{"provider"})

	BreakerState = promauto.NewGaugeVec(prometheus.GaugeOpts{
		Name: "gateway_breaker_state",
		Help: "Circuit breaker state per provider: 0=closed, 1=half_open, 2=open.",
	}, []string{"provider"})

	RateLimitedTotal = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "gateway_rate_limited_total",
		Help: "Total requests rejected by the rate limiter, by tenant.",
	}, []string{"tenant"})
)

// Handler serves the Prometheus exposition format for scraping.
func Handler() http.Handler {
	return promhttp.Handler()
}
