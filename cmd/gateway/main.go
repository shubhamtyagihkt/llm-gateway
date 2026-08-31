// Command gateway starts the LLM Gateway HTTP server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
	"github.com/shubhamtyagihkt/llm-gateway/internal/metrics"
	"github.com/shubhamtyagihkt/llm-gateway/internal/router"
)

func main() {
	addr := flag.String("addr", envOr("GATEWAY_ADDR", ":8081"), "address to listen on")
	modelsPath := flag.String("models", envOr("GATEWAY_MODELS_CONFIG", "configs/models.yaml"), "path to routing config")
	flag.Parse()

	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(logger)

	if err := run(*addr, *modelsPath); err != nil {
		logger.Error("gateway exited with error", "error", err)
		os.Exit(1)
	}
}

func run(addr, modelsPath string) error {
	cfg, err := config.Load(modelsPath)
	if err != nil {
		return err
	}

	rt := router.New(cfg)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /readyz", handleReadyz)
	mux.Handle("GET /metrics", metrics.Handler())
	mux.HandleFunc("POST /v1/chat/completions", handleChatCompletions(rt))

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

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

func handleReadyz(w http.ResponseWriter, _ *http.Request) {
	// Config is loaded successfully by the time the server is serving
	// traffic; a Redis reachability check is added alongside the
	// rate-limiter/cache milestones.
	w.WriteHeader(http.StatusOK)
}

// handleChatCompletions is a routing-only placeholder: it resolves the
// request's model to a route and reports what it would have dispatched to.
// The auth, rate-limit, cache, resilience, and adapter stages are added in
// the milestones that follow (docs/DESIGN.md ​§16).
func handleChatCompletions(rt *router.Router) http.HandlerFunc {
	type request struct {
		Model string `json:"model"`
	}

	return func(w http.ResponseWriter, r *http.Request) {
		var req request
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			writeError(w, http.StatusBadRequest, "invalid request body", "bad_request")
			return
		}

		route, err := rt.Resolve(req.Model)
		if err != nil {
			writeError(w, http.StatusNotFound, err.Error(), "no_route_for_model")
			return
		}

		writeError(w, http.StatusNotImplemented,
			"routing resolved to provider "+route.Provider+", but request dispatch is not implemented yet",
			"unimplemented")
	}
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
