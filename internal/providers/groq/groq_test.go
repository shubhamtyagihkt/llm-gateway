package groq

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestNewUsesGroqBaseURL(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != BaseURL+"/chat/completions" {
			t.Errorf("URL = %q", req.URL)
		}
		if got := req.Header.Get("Authorization"); got != "Bearer groq-key" {
			t.Errorf("Authorization = %q", got)
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"id":"id","model":"llama","choices":[{"message":{"role":"assistant","content":"ok"}}],"usage":{"prompt_tokens":1,"completion_tokens":1}}`))}, nil
	})}
	resp, err := New("groq-key", client).ChatCompletion(context.Background(), providers.UnifiedRequest{Model: "llama"})
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Content != "ok" {
		t.Fatalf("response = %+v", resp)
	}
}
