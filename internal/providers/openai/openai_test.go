package openai

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

func TestChatCompletionRetriesTransientFailure(t *testing.T) {
	attempts := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts++
		if got := r.Header.Get("Authorization"); got != "Bearer upstream-key" {
			t.Errorf("authorization = %q", got)
		}
		if attempts == 1 {
			http.Error(w, "temporarily unavailable", http.StatusServiceUnavailable)
			return
		}
		_, _ = w.Write([]byte(`{"id":"id","model":"upstream","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":2}}`))
	}))
	defer server.Close()
	p := New(server.URL, "upstream-key", server.Client())
	resp, err := p.ChatCompletion(context.Background(), providers.UnifiedRequest{Model: "upstream", Messages: []providers.Message{{Role: providers.RoleUser, Content: "hi"}}})
	if err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || resp.Message.Content != "ok" {
		t.Fatalf("attempts=%d response=%+v", attempts, resp)
	}
}

func TestStreamChatCompletion(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"choices\":[{\"delta\":{\"content\":\"hello\"}}]}\n\ndata: [DONE]\n\n"))
	}))
	defer server.Close()
	stream, err := New(server.URL, "", server.Client()).StreamChatCompletion(context.Background(), providers.UnifiedRequest{Model: "m"})
	if err != nil {
		t.Fatal(err)
	}
	var values []string
	for chunk := range stream {
		if chunk.Done {
			values = append(values, "done")
		} else {
			values = append(values, chunk.Delta)
		}
	}
	if got := strings.Join(values, ","); got != "hello,done" {
		t.Fatalf("chunks = %q", got)
	}
}
