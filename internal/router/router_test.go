package router

import (
	"errors"
	"testing"

	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
)

func testConfig() *config.Config {
	return &config.Config{
		Routes: []config.Route{
			{Model: "gpt-4o", Provider: "openai", UpstreamModel: "gpt-4o"},
			{Model: "claude-fast", Provider: "anthropic", UpstreamModel: "claude-sonnet-5", Fallback: []string{"gpt-4o"}},
		},
		Providers: map[string]config.ProviderConfig{
			"openai":    {APIKeyEnv: "OPENAI_API_KEY"},
			"anthropic": {APIKeyEnv: "ANTHROPIC_API_KEY"},
		},
	}
}

func TestRouter_Resolve(t *testing.T) {
	r := New(testConfig())

	route, err := r.Resolve("gpt-4o")
	if err != nil {
		t.Fatalf("Resolve() error = %v", err)
	}
	if route.Provider != "openai" {
		t.Errorf("Resolve().Provider = %q, want %q", route.Provider, "openai")
	}
}

func TestRouter_Resolve_NoRoute(t *testing.T) {
	r := New(testConfig())

	_, err := r.Resolve("does-not-exist")
	var noRoute *ErrNoRoute
	if !errors.As(err, &noRoute) {
		t.Fatalf("Resolve() error = %v, want *ErrNoRoute", err)
	}
}

func TestRouter_FallbackChain(t *testing.T) {
	r := New(testConfig())

	chain, err := r.FallbackChain("claude-fast")
	if err != nil {
		t.Fatalf("FallbackChain() error = %v", err)
	}
	if len(chain) != 2 {
		t.Fatalf("FallbackChain() len = %d, want 2", len(chain))
	}
	if chain[0].Model != "claude-fast" || chain[1].Model != "gpt-4o" {
		t.Errorf("FallbackChain() = %+v, unexpected order", chain)
	}
}
