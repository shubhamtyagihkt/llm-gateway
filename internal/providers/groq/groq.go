// Package groq exposes the Groq Chat Completions provider. Groq's endpoint is
// OpenAI-compatible, so it reuses the shared OpenAI-compatible HTTP adapter.
package groq

import (
	"net/http"

	"github.com/shubhamtyagihkt/llm-gateway/internal/providers"
	"github.com/shubhamtyagihkt/llm-gateway/internal/providers/openai"
)

// BaseURL is Groq's OpenAI-compatible API base URL.
const BaseURL = "https://api.groq.com/openai/v1"

// New creates a Groq provider using Groq's public API endpoint.
func New(apiKey string, client *http.Client) providers.Provider {
	return NewWithBaseURL(BaseURL, apiKey, client)
}

// NewWithBaseURL allows test and private-proxy endpoints while retaining the
// same OpenAI-compatible request and response translation.
func NewWithBaseURL(baseURL, apiKey string, client *http.Client) providers.Provider {
	return openai.New(baseURL, apiKey, client)
}
