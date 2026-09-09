// Command gateway starts the LLM Gateway HTTP server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/shubhamtyagihkt/llm-gateway/internal/accounting"
	"github.com/shubhamtyagihkt/llm-gateway/internal/auth"
	"github.com/shubhamtyagihkt/llm-gateway/internal/cache"
	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
	"github.com/shubhamtyagihkt/llm-gateway/internal/embedding"
	"github.com/shubhamtyagihkt/llm-gateway/internal/metrics"
	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
	"github.com/shubhamtyagihkt/llm-gateway/internal/providers/groq"
	openai "github.com/shubhamtyagihkt/llm-gateway/internal/providers/openai"
	"github.com/shubhamtyagihkt/llm-gateway/internal/ratelimit"
	"github.com/shubhamtyagihkt/llm-gateway/internal/resilience"
	"github.com/shubhamtyagihkt/llm-gateway/internal/router"
)

type gateway struct {
	router    *router.Router
	providers map[string]providers.Provider
	auth      auth.Authenticator
	limiter   ratelimit.Limiter
	cache     cache.Cache
	embedding embedding.Backend
	breaker   resilience.Breaker
	prices    config.PricingTable
	recorder  accounting.Recorder
}

func main() {
	addr := flag.String("addr", envOr("GATEWAY_ADDR", ":8081"), "address to listen on")
	modelsPath := flag.String("models", envOr("GATEWAY_MODELS_CONFIG", "configs/models.yaml"), "path to routing config")
	pricingPath := flag.String("pricing", envOr("GATEWAY_PRICING_CONFIG", "configs/pricing.yaml"), "path to pricing config")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(*addr, *modelsPath, *pricingPath); err != nil {
		logger.Error("gateway exited with error", "error", err)
		os.Exit(1)
	}
}

func run(addr, modelsPath, pricingPath string) error {
	cfg, err := config.Load(modelsPath)
	if err != nil {
		return err
	}
	prices, err := config.LoadPricing(pricingPath)
	if err != nil {
		return err
	}
	keys, err := auth.ParseKeys(os.Getenv("GATEWAY_API_KEYS"))
	if err != nil {
		return err
	}
	gw, err := newGateway(cfg, prices, keys)
	if err != nil {
		return err
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /readyz", handleReadyz)
	mux.Handle("GET /metrics", metrics.Handler())
	mux.HandleFunc("POST /v1/chat/completions", gw.handleChatCompletions)

	srv := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		slog.Info("gateway listening", "addr", addr, "routes", len(cfg.Routes))
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
		}
	}()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	select {
	case <-ctx.Done():
		slog.Info("shutting down")
	case err := <-errCh:
		return err
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return srv.Shutdown(shutdownCtx)
}

func newGateway(cfg *config.Config, prices config.PricingTable, keys map[string]auth.Identity) (*gateway, error) {
	adapters := make(map[string]providers.Provider, len(cfg.Routes))
	for _, route := range cfg.Routes {
		providerCfg := cfg.Providers[route.Provider]
		baseURL := route.Endpoint
		if baseURL == "" {
			baseURL = providerCfg.BaseURL
		}
		if baseURL == "" && route.Provider == "groq" {
			baseURL = groq.BaseURL
		}
		if baseURL == "" {
			return nil, fmt.Errorf("provider %q has no base_url", route.Provider)
		}
		apiKey := os.Getenv(providerCfg.APIKeyEnv)
		adapters[route.Model] = providerAdapter(route.Provider, baseURL, apiKey)
	}
	return &gateway{
		router: router.New(cfg), providers: adapters, auth: auth.NewStatic(keys),
		limiter: ratelimit.NewMemory(envInt("GATEWAY_RATE_LIMIT_CAPACITY", 60), envInt("GATEWAY_RATE_LIMIT_PER_MINUTE", 60)),
		cache:   cache.NewMemory(0.98, envDuration("GATEWAY_CACHE_TTL", 5*time.Minute)), embedding: embedding.NewHashBackend(256),
		breaker: resilience.NewMemory(envInt("GATEWAY_BREAKER_FAILURES", 3), envDuration("GATEWAY_BREAKER_COOLDOWN", 30*time.Second)),
		prices:  prices, recorder: accounting.NewMemoryRecorder(),
	}, nil
}

func providerAdapter(name, baseURL, apiKey string) providers.Provider {
	if name == "groq" {
		return groq.NewWithBaseURL(baseURL, apiKey, nil)
	}
	return openai.New(baseURL, apiKey, nil)
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func handleReadyz(w http.ResponseWriter, _ *http.Request) {
	// Config is loaded successfully by the time the server is serving
	// traffic; a Redis reachability check is added alongside the
	// rate-limiter/cache milestones.
	w.WriteHeader(http.StatusOK)
}

func (g *gateway) handleChatCompletions(w http.ResponseWriter, r *http.Request) {
	started := time.Now()
	var req providers.UnifiedRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "invalid request body", "bad_request")
		return
	}
	apiKey := bearerToken(r.Header.Get("Authorization"))
	identity, err := g.auth.Authenticate(r.Context(), apiKey)
	if err != nil {
		writeError(w, http.StatusUnauthorized, "invalid API key", "invalid_api_key")
		return
	}
	if !auth.Allows(identity, req.Model) {
		writeError(w, http.StatusForbidden, "model is not allowed for this API key", "model_not_allowed")
		return
	}
	allowed, retryAfter, err := g.limiter.Allow(r.Context(), identity.TenantID, 1)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "rate limiter unavailable", "rate_limiter_error")
		return
	}
	if !allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(retryAfter.Seconds()))))
		metrics.RateLimitedTotal.WithLabelValues(identity.TenantID).Inc()
		writeError(w, http.StatusTooManyRequests, "rate limit exceeded", "rate_limited")
		return
	}
	chain, err := g.router.FallbackChain(req.Model)
	if err != nil {
		writeError(w, http.StatusNotFound, err.Error(), "no_route_for_model")
		return
	}
	if req.Stream {
		g.stream(w, r, req, chain, identity, started)
		return
	}
	g.complete(w, r, req, chain, identity, started)
}

func (g *gateway) complete(w http.ResponseWriter, r *http.Request, req providers.UnifiedRequest, chain []config.Route, identity auth.Identity, started time.Time) {
	scope := identity.TenantID + ":" + req.Model
	vector, err := g.embedding.Embed(r.Context(), requestText(req))
	if err == nil {
		if cached, hit, lookupErr := g.cache.Lookup(r.Context(), scope, vector); lookupErr == nil && hit {
			writeCompletion(w, cached.Response)
			g.observe(req.Model, chain[0].Provider, "200", "hit", started)
			return
		}
	}
	resp, route, err := g.call(r.Context(), req, chain)
	if err != nil {
		g.observe(req.Model, chain[0].Provider, statusFor(err), "miss", started)
		writeUpstreamError(w, err)
		return
	}
	// The public model name is stable even when a fallback or an upstream alias
	// served the request.
	resp.Model = req.Model
	writeCompletion(w, resp)
	if vector != nil {
		_ = g.cache.Store(context.Background(), scope, vector, resp)
	}
	g.record(r.Context(), identity.TenantID, route, resp)
	g.observe(req.Model, route.Provider, "200", "miss", started)
}

func (g *gateway) stream(w http.ResponseWriter, r *http.Request, req providers.UnifiedRequest, chain []config.Route, identity auth.Identity, started time.Time) {
	stream, route, err := g.callStream(r.Context(), req, chain)
	if err != nil {
		g.observe(req.Model, chain[0].Provider, statusFor(err), "bypass", started)
		writeUpstreamError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeError(w, http.StatusInternalServerError, "streaming unsupported", "streaming_unsupported")
		return
	}
	for chunk := range stream {
		if chunk.Done {
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
			flusher.Flush()
			break
		}
		data, _ := json.Marshal(map[string]any{"object": "chat.completion.chunk", "model": req.Model, "choices": []any{map[string]any{"index": 0, "delta": map[string]string{"content": chunk.Delta}}}})
		_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
		flusher.Flush()
	}
	g.observe(req.Model, route.Provider, "200", "bypass", started)
}

func (g *gateway) call(ctx context.Context, req providers.UnifiedRequest, chain []config.Route) (providers.UnifiedResponse, config.Route, error) {
	var last error
	for _, route := range chain {
		allowed, err := g.breaker.Allow(ctx, route.Provider)
		if err != nil {
			last = err
			continue
		}
		if !allowed {
			last = fmt.Errorf("provider %s circuit breaker is open", route.Provider)
			continue
		}
		adapter := g.providers[route.Model]
		if adapter == nil {
			last = fmt.Errorf("provider adapter for %q is not configured", route.Model)
			continue
		}
		upstream := req
		upstream.Model = route.UpstreamModel
		started := time.Now()
		resp, err := adapter.ChatCompletion(ctx, upstream)
		metrics.UpstreamDuration.WithLabelValues(route.Provider, route.Model).Observe(time.Since(started).Seconds())
		_ = g.breaker.RecordResult(ctx, route.Provider, err)
		if err == nil {
			return resp, route, nil
		}
		last = err
	}
	return providers.UnifiedResponse{}, config.Route{}, last
}

func (g *gateway) callStream(ctx context.Context, req providers.UnifiedRequest, chain []config.Route) (<-chan providers.StreamChunk, config.Route, error) {
	for _, route := range chain {
		allowed, err := g.breaker.Allow(ctx, route.Provider)
		if err != nil || !allowed {
			continue
		}
		adapter := g.providers[route.Model]
		if adapter == nil {
			continue
		}
		upstream := req
		upstream.Model = route.UpstreamModel
		stream, err := adapter.StreamChatCompletion(ctx, upstream)
		_ = g.breaker.RecordResult(ctx, route.Provider, err)
		if err == nil {
			return stream, route, nil
		}
	}
	return nil, config.Route{}, fmt.Errorf("all configured providers are unavailable")
}

func (g *gateway) record(ctx context.Context, tenant string, route config.Route, resp providers.UnifiedResponse) {
	price := g.prices.Price(route.Provider, route.UpstreamModel)
	cost := accounting.Cost(price, resp.Usage)
	_ = g.recorder.Record(ctx, accounting.Record{TenantID: tenant, Provider: route.Provider, Model: route.Model, Usage: resp.Usage, CostUSD: cost})
	metrics.TokensTotal.WithLabelValues(route.Provider, route.Model, "input").Add(float64(resp.Usage.InputTokens))
	metrics.TokensTotal.WithLabelValues(route.Provider, route.Model, "output").Add(float64(resp.Usage.OutputTokens))
	metrics.CostUSDTotal.WithLabelValues(route.Provider, route.Model, tenant).Add(cost)
}

func (g *gateway) observe(model, provider, status, cacheOutcome string, started time.Time) {
	metrics.RequestsTotal.WithLabelValues(provider, model, status, cacheOutcome).Inc()
	metrics.RequestDuration.WithLabelValues(provider, model, cacheOutcome).Observe(time.Since(started).Seconds())
}

func writeCompletion(w http.ResponseWriter, resp providers.UnifiedResponse) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"id": resp.ID, "object": "chat.completion", "model": resp.Model, "choices": []any{map[string]any{"index": 0, "message": resp.Message, "finish_reason": "stop"}}, "usage": map[string]int{"prompt_tokens": resp.Usage.InputTokens, "completion_tokens": resp.Usage.OutputTokens, "total_tokens": resp.Usage.InputTokens + resp.Usage.OutputTokens}})
}
func writeUpstreamError(w http.ResponseWriter, err error) {
	var upstream *openai.UpstreamError
	if errors.As(err, &upstream) {
		writeError(w, upstream.StatusCode, upstream.Message, "upstream_error")
		return
	}
	writeError(w, http.StatusServiceUnavailable, err.Error(), "upstream_unavailable")
}
func statusFor(err error) string {
	var upstream *openai.UpstreamError
	if errors.As(err, &upstream) {
		return strconv.Itoa(upstream.StatusCode)
	}
	return "503"
}
func bearerToken(header string) string {
	const prefix = "Bearer "
	if strings.HasPrefix(header, prefix) {
		return strings.TrimSpace(strings.TrimPrefix(header, prefix))
	}
	return ""
}
func requestText(req providers.UnifiedRequest) string {
	var b strings.Builder
	for _, message := range req.Messages {
		b.WriteString(string(message.Role))
		b.WriteByte(':')
		b.WriteString(message.Content)
		b.WriteByte('\n')
	}
	return b.String()
}
func envInt(key string, fallback int) int {
	value, err := strconv.Atoi(envOr(key, strconv.Itoa(fallback)))
	if err != nil {
		return fallback
	}
	return value
}
func envDuration(key string, fallback time.Duration) time.Duration {
	value, err := time.ParseDuration(envOr(key, fallback.String()))
	if err != nil {
		return fallback
	}
	return value
}
func max(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func writeError(w http.ResponseWriter, status int, message, reason string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"message":        message,
			"gateway_reason": reason,
		},
	})
}

func envOr(key, fallback string) string {
	if v, ok := os.LookupEnv(key); ok {
		return v
	}
	return fallback
}
