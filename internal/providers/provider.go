// Package providers defines the unified request/response schema and the
// Provider interface that every upstream (OpenAI, Anthropic, a local
// OpenAI-compatible server) implements. Nothing upstream of an adapter --
// auth, rate limiting, routing, caching, resilience -- depends on any
// provider-specific type; they all speak this package instead.
package providers

import "context"

// Role identifies the speaker of a Message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one turn of a chat conversation.
type Message struct {
	Role    Role   `json:"role"`
	Content string `json:"content"`
}

// UnifiedRequest is the gateway's provider-agnostic request shape. Adapters
// translate this into the provider's native request.
type UnifiedRequest struct {
	Model    string    `json:"model"`
	Messages []Message `json:"messages"`
	Stream   bool      `json:"stream"`
}

// Usage reports token counts for a completed request.
type Usage struct {
	InputTokens  int `json:"input_tokens"`
	OutputTokens int `json:"output_tokens"`
}

// UnifiedResponse is the gateway's provider-agnostic response shape.
// Adapters translate the provider's native response into this.
type UnifiedResponse struct {
	ID      string  `json:"id"`
	Model   string  `json:"model"`
	Message Message `json:"message"`
	Usage   Usage   `json:"usage"`
}

// StreamChunk is one increment of a streamed response. Done is set on the
// final chunk, at which point Usage is populated.
type StreamChunk struct {
	Delta string `json:"delta"`
	Done  bool   `json:"done"`
	Usage *Usage `json:"usage,omitempty"`
}

// Provider is implemented once per upstream. It is the one interface that
// makes adding a provider additive: everything else in the gateway is
// written against this, never against a concrete provider.
type Provider interface {
	ChatCompletion(ctx context.Context, req UnifiedRequest) (UnifiedResponse, error)
	StreamChatCompletion(ctx context.Context, req UnifiedRequest) (<-chan StreamChunk, error)
}
