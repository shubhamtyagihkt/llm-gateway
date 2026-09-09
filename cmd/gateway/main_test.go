package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shubhamtyagihkt/llm-gateway/internal/auth"
	"github.com/shubhamtyagihkt/llm-gateway/internal/config"
)

func TestChatCompletion_AuthenticatesRoutesAndCaches(t *testing.T) {
	var calls atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"cmpl_1","model":"upstream-model","choices":[{"message":{"role":"assistant","content":"hello"}}],"usage":{"prompt_tokens":3,"completion_tokens":2}}`))
	}))
	defer upstream.Close()
	cfg := &config.Config{Routes: []config.Route{{Model: "chat", Provider: "openai", UpstreamModel: "upstream-model"}}, Providers: map[string]config.ProviderConfig{"openai": {BaseURL: upstream.URL + "/v1"}}}
	gw, err := newGateway(cfg, config.PricingTable{}, map[string]auth.Identity{"key": {TenantID: "tenant"}})
	if err != nil {
		t.Fatal(err)
	}

	body := `{"model":"chat","messages":[{"role":"user","content":"hi"}]}`
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
		req.Header.Set("Authorization", "Bearer key")
		res := httptest.NewRecorder()
		gw.handleChatCompletions(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("status = %d, body = %s", res.Code, res.Body.String())
		}
		if !strings.Contains(res.Body.String(), `"model":"chat"`) {
			t.Fatalf("gateway model not returned: %s", res.Body.String())
		}
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("upstream calls = %d, want 1 after cache hit", got)
	}
}

func TestChatCompletion_RejectsMissingGatewayKey(t *testing.T) {
	gw := &gateway{auth: auth.NewStatic(nil)}
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"chat"}`))
	res := httptest.NewRecorder()
	gw.handleChatCompletions(res, req)
	if res.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusUnauthorized)
	}
}
